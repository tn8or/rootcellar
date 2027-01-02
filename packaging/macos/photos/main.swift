// SPDX-License-Identifier: MPL-2.0

// rootcellar-photos reads the Photos library for Rootcellar, as only Apple's own languages
// can. It never changes anything in it. For the same reason, it also fetches files that are
// only in the cloud, and frees their space again.
//
// It gets one request in JSON on each line, and answers each with one line, in any order:
//
//   {"id":1,"do":"space","to":"/Users/anna"}
//   {"id":1,"result":{"free":1000,"usable":2000}}
//   {"id":1,"error":{"kind":"space","text":"..."}}
//
// It ends when its input does. internal/photos/helper.go is the other side.

import CryptoKit
import FileProvider
import Foundation
import Photos

struct Request: Decodable {
  let id: Int
  let `do`: String
  var asset: String?
  var ids: [String]?
  var type: String?
  var name: String?
  var to: String?
  var size: Int64?
  var floor: Int64?
}

struct Failure: Error {
  let kind: String
  let text: String
}

let output = NSLock()

func send(_ answer: [String: Any]) {
  guard var line = try? JSONSerialization.data(withJSONObject: answer) else { return }
  line.append(0x0a)
  output.lock()
  defer { output.unlock() }
  do {
    try FileHandle.standardOutput.write(contentsOf: line)
  } catch {
    exit(1)  // Rootcellar is gone
  }
}

func succeed(_ r: Request, _ result: Any) { send(["id": r.id, "result": result]) }
func fail(_ r: Request, _ f: Failure) {
  send(["id": r.id, "error": ["kind": f.kind, "text": f.text]])
}

let typeNames: [PHAssetResourceType: String] = [
  .photo: "photo", .video: "video", .audio: "audio", .pairedVideo: "pairedVideo",
  .alternatePhoto: "alternatePhoto", .fullSizePhoto: "fullSizePhoto",
  .fullSizeVideo: "fullSizeVideo", .fullSizePairedVideo: "fullSizePairedVideo",
  .adjustmentData: "adjustmentData", .adjustmentBasePhoto: "adjustmentBasePhoto",
  .adjustmentBaseVideo: "adjustmentBaseVideo",
  .adjustmentBasePairedVideo: "adjustmentBasePairedVideo",
]

func milliseconds(_ d: Date?) -> Any {
  guard let d else { return NSNull() }
  return Int64((d.timeIntervalSince1970 * 1000).rounded())
}

func options() -> PHFetchOptions {
  let o = PHFetchOptions()
  o.includeHiddenAssets = true
  o.includeAllBurstAssets = true
  o.includeAssetSourceTypes = [.typeUserLibrary]
  return o
}

func assets() -> [[String: Any]] {
  var all: [[String: Any]] = []
  PHAsset.fetchAssets(with: options()).enumerateObjects { a, _, _ in
    autoreleasepool {
      all.append([
        "id": a.localIdentifier, "created": milliseconds(a.creationDate),
        "modified": milliseconds(a.modificationDate), "favorite": a.isFavorite,
      ])
    }
  }
  return all
}

func cloudIDs(_ ids: [String]) -> [String: String] {
  var found: [String: String] = [:]
  for (local, result) in PHPhotoLibrary.shared().cloudIdentifierMappings(forLocalIdentifiers: ids) {
    if case .success(let cloud) = result { found[local] = cloud.stringValue }
  }
  return found
}

func resources(_ id: String) throws -> [PHAssetResource] {
  guard let asset = PHAsset.fetchAssets(withLocalIdentifiers: [id], options: options()).firstObject
  else { throw Failure(kind: "gone", text: "it is no longer in Photos") }
  return PHAssetResource.assetResources(for: asset).filter { typeNames[$0.type] != nil }
}

func albums() -> [[String: Any]] {
  var all: [[String: Any]] = []
  PHAssetCollection.fetchAssetCollections(with: .album, subtype: .any, options: nil)
    .enumerateObjects { album, _, _ in
      guard album.assetCollectionSubtype != .albumCloudShared else { return }
      var ids: [String] = []
      PHAsset.fetchAssets(in: album, options: options()).enumerateObjects { a, _, _ in
        ids.append(a.localIdentifier)
      }
      all.append(["title": album.localizedTitle ?? "", "assets": ids])
    }
  return all
}

/// Free space without what macOS could remove.
func free(_ path: String) -> Int64 {
  var s = statfs()
  guard statfs(path, &s) == 0 else { return -1 }
  return Int64(s.f_bavail) * Int64(s.f_bsize)
}

let usableLock = NSLock()
var usableKnown: (at: Date, bytes: Int64)?

/// macOS takes a while to count this, so it is not asked every time.
func usable(_ path: String) -> Int64 {
  usableLock.lock()
  defer { usableLock.unlock() }
  if let known = usableKnown, abs(known.at.timeIntervalSinceNow) < 10 { return known.bytes }
  let values = try? URL(fileURLWithPath: path)
    .resourceValues(forKeys: [.volumeAvailableCapacityForImportantUsageKey])
  let bytes = values?.volumeAvailableCapacityForImportantUsage ?? 0
  usableKnown = (Date(), bytes)
  return bytes
}

func explain(_ error: Error) -> Failure {
  let e = error as NSError
  let text = "\(e.localizedDescription) (\(e.domain) \(e.code))"
  if e.domain == NSPOSIXErrorDomain && e.code == Int(ENOSPC)
    || e.domain == NSCocoaErrorDomain && e.code == NSFileWriteOutOfSpaceError
    || e.domain == PHPhotosErrorDomain && e.code == PHPhotosError.notEnoughSpace.rawValue
  {
    return Failure(kind: "space", text: text)
  }
  if e.domain == NSURLErrorDomain
    || e.domain == NSPOSIXErrorDomain && busy.contains(Int32(e.code))
    || e.domain == NSFileProviderErrorDomain && busyProvider.contains(e.code)
    || e.domain == NSCocoaErrorDomain && e.code == NSUbiquitousFileUbiquityServerNotAvailable
    || e.domain == PHPhotosErrorDomain
      && [PHPhotosError.networkError.rawValue, PHPhotosError.networkAccessRequired.rawValue]
        .contains(e.code)
  {
    return Failure(kind: "cloud", text: text)
  }
  if e.domain == PHPhotosErrorDomain
    && [PHPhotosError.accessUserDenied.rawValue, PHPhotosError.accessRestricted.rawValue]
      .contains(e.code)
  {
    return Failure(kind: "refused", text: text)
  }
  if e.domain == PHPhotosErrorDomain && e.code == PHPhotosError.invalidResource.rawValue {
    return Failure(kind: "failed", text: "Photos says that its own file is not valid (\(e.code))")
  }
  if let inner = e.userInfo[NSUnderlyingErrorKey] as? Error {
    let why = explain(inner)
    return Failure(kind: why.kind, text: "\(text): \(why.text)")
  }
  return Failure(kind: "failed", text: text)
}

/// Fetches one file. It keeps itself alive until it has answered, which it does once.
final class Fetch {
  let request: Request
  let file: FileHandle
  let to: String
  let floor: Int64
  let queue = DispatchQueue(label: "fetch")
  var hash = SHA256()
  var size: Int64 = 0
  var moved = Date()
  var id: PHAssetResourceDataRequestID?
  var timer: DispatchSourceTimer?
  var done = false

  /// How long nothing may arrive. A long video takes its time, but tells how far it is.
  static let patience: TimeInterval = 300

  init(_ r: Request) throws {
    guard let to = r.to, FileManager.default.createFile(atPath: to, contents: nil),
      let file = FileHandle(forWritingAtPath: to)
    else { throw explain(NSError(domain: NSPOSIXErrorDomain, code: Int(errno))) }
    self.request = r
    self.to = to
    self.file = file
    self.floor = r.floor ?? 0
  }

  func start(_ resource: PHAssetResource) {
    queue.async { [self] in
      let timer = DispatchSource.makeTimerSource(queue: queue)
      timer.schedule(deadline: .now() + 1, repeating: 1)
      timer.setEventHandler { self.look() }
      timer.resume()
      self.timer = timer

      let options = PHAssetResourceRequestOptions()
      options.isNetworkAccessAllowed = true
      options.progressHandler = { _ in self.queue.async { self.moved = Date() } }
      id = PHAssetResourceManager.default().requestData(
        for: resource, options: options,
        dataReceivedHandler: { data in self.queue.sync { self.take(data) } },
        completionHandler: { error in
          self.queue.async { self.finish(error.map(explain)) }
        })
    }
  }

  func look() {
    if free(to) < floor {
      finish(Failure(kind: "space", text: ""))
    } else if Date().timeIntervalSince(moved) > Fetch.patience {
      finish(Failure(kind: "cloud", text: "nothing has arrived for 5 minutes"))
    }
  }

  func take(_ data: Data) {
    guard !done else { return }
    moved = Date()
    do {
      try file.write(contentsOf: data)
      hash.update(data: data)
      size += Int64(data.count)
    } catch {
      finish(explain(error))
    }
  }

  func finish(_ failure: Failure?) {
    guard !done else { return }
    done = true
    timer?.cancel()
    timer = nil
    var failure = failure
    if failure != nil, let id {
      // Not here, as it may wait for a handler that waits for this queue.
      DispatchQueue.global().async { PHAssetResourceManager.default().cancelDataRequest(id) }
    }
    do {
      if failure == nil { try file.synchronize() }
      try file.close()
    } catch {
      failure = failure ?? explain(error)
    }
    if let failure {
      fail(request, failure)
    } else {
      let sum = hash.finalize().map { String(format: "%02x", $0) }.joined()
      succeed(request, ["size": size, "sha256": sum])
    }
  }
}

/// SF_DATALESS, which Swift does not have.
let dataless: UInt32 = 0x4000_0000

func onlyInCloud(_ path: String) throws -> Bool {
  var s = stat()
  guard lstat(path, &s) == 0 else { throw explain(posix(errno)) }
  return s.st_flags & dataless != 0
}

func posix(_ code: Int32) -> NSError { NSError(domain: NSPOSIXErrorDomain, code: Int(code)) }

/// What the system says when the service, or the connection to it, does not work now.
let busy: Set<Int32> = [
  ETIMEDOUT, EAGAIN, EBUSY, ENETDOWN, ENETUNREACH, ECONNABORTED, ECONNRESET, ECONNREFUSED,
  EHOSTDOWN, EHOSTUNREACH,
]

/// The same for NSFileProviderError: notAuthenticated, serverUnreachable, providerNotFound
/// and cannotSynchronize.
let busyProvider: Set<Int> = [-1000, -1004, -2001, -2005]

/// Has a file, or the list of a folder, fetched from the cloud. It waits for that, and so has
/// a thread of its own, which ends with this program.
final class Download {
  let request: Request
  let path: String
  let queue = DispatchQueue(label: "download")
  let coordinator = NSFileCoordinator()
  let deadline: Date
  var timer: DispatchSourceTimer?
  var done = false

  init(_ r: Request) {
    request = r
    path = r.to ?? ""
    // macOS does not tell how far it is. This is for a line with 200 kB a second.
    deadline = Date() + 600 + TimeInterval(r.size ?? 0) / 200_000
  }

  func start() {
    queue.async { [self] in
      let timer = DispatchSource.makeTimerSource(queue: queue)
      timer.schedule(deadline: .now() + 1, repeating: 1)
      timer.setEventHandler { self.look() }
      timer.resume()
      self.timer = timer
    }
    Thread.detachNewThread { [self] in
      let failure = read()
      queue.async { self.finish(failure) }
    }
  }

  func read() -> Failure? {
    var s = stat()
    guard lstat(path, &s) == 0 else { return explain(posix(errno)) }
    if s.st_mode & S_IFMT == S_IFDIR {
      guard let folder = opendir(path) else { return explain(posix(errno)) }
      defer { closedir(folder) }
      errno = 0
      while readdir(folder) != nil {}
      return errno == 0 ? nil : explain(posix(errno))
    }
    // Reading the start of a file can fetch only that part, and the file is then still not
    // here. File coordination fetches all of it.
    var problem: NSError?
    coordinator.coordinate(readingItemAt: URL(fileURLWithPath: path), error: &problem) { _ in }
    if let problem { return explain(problem) }
    do {
      if try onlyInCloud(path) {
        return Failure(kind: "failed", text: "macOS did not fetch it")
      }
    } catch {
      return explain(error)
    }
    return nil
  }

  func look() {
    if free(path) < request.floor ?? 0 {
      finish(Failure(kind: "space", text: ""))
    } else if Date() > deadline {
      finish(Failure(kind: "cloud", text: "it took too long"))
    }
  }

  func finish(_ failure: Failure?) {
    guard !done else { return }
    done = true
    timer?.cancel()
    timer = nil
    coordinator.cancel()
    if let failure { fail(request, failure) } else { succeed(request, true) }
  }
}

/// Frees the space of a file that is also in the cloud. The service refuses it for a file
/// that it has not sent there yet.
func evict(_ path: String) throws {
  if try onlyInCloud(path) { return }
  try FileManager.default.evictUbiquitousItem(at: URL(fileURLWithPath: path))
}

/// Programs that launchd starts, and what they start, may not have files fetched unless they
/// ask. Only this program does, so nothing else has one fetched by accident.
func mayFetch() -> Bool {
  setiopolicy_np(
    IOPOL_TYPE_VFS_MATERIALIZE_DATALESS_FILES, IOPOL_SCOPE_PROCESS,
    IOPOL_MATERIALIZE_DATALESS_FILES_ON) == 0
}

func answer(_ r: Request) throws {
  switch r.do {
  case "authorize":
    PHPhotoLibrary.requestAuthorization(for: .readWrite) { status in
      switch status {
      case .authorized: succeed(r, true)
      case .limited: fail(r, Failure(kind: "refused", text: "it may only see some of the photos"))
      default: fail(r, Failure(kind: "refused", text: ""))
      }
    }
  case "assets": succeed(r, assets())
  case "cloud-ids": succeed(r, cloudIDs(r.ids ?? []))
  case "resources":
    succeed(
      r,
      try resources(r.asset ?? "").map { ["type": typeNames[$0.type]!, "name": $0.originalFilename] }
    )
  case "fetch":
    guard
      let resource = try resources(r.asset ?? "").first(where: {
        typeNames[$0.type] == r.type && $0.originalFilename == r.name
      })
    else { throw Failure(kind: "gone", text: "the file is no longer in Photos") }
    try Fetch(r).start(resource)
  case "albums": succeed(r, albums())
  case "space":
    let path = r.to ?? "/"
    let now = free(path)
    guard now >= 0 else { throw explain(NSError(domain: NSPOSIXErrorDomain, code: Int(errno))) }
    succeed(r, ["free": now, "usable": usable(path)])
  case "download":
    guard mayFetch() else { throw explain(posix(errno)) }
    Download(r).start()
  case "evict":
    try evict(r.to ?? "")
    succeed(r, true)
  default: throw Failure(kind: "failed", text: "unknown request \(r.do)")
  }
}

signal(SIGPIPE, SIG_IGN)
let work = DispatchQueue(label: "work", attributes: .concurrent)
Thread.detachNewThread {
  while let line = readLine() {
    guard let request = try? JSONDecoder().decode(Request.self, from: Data(line.utf8)) else {
      continue
    }
    work.async {
      autoreleasepool {
        do {
          try answer(request)
        } catch let failure as Failure {
          fail(request, failure)
        } catch {
          fail(request, explain(error))
        }
      }
    }
  }
  exit(0)
}
dispatchMain()
