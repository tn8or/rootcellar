# How restic behaves

Tested on 2026-12-27 with restic 0.19.1 on Linux against a local OpenSSH 9.6 SFTP server. What was tested on real computers and a Storage Box is under [Real computers](#real-computers).

## Exit codes and errors

With `--json`, the last line on a failure is `{"message_type":"exit_error","code":N,"message":"..."}`. It is written to **stderr**, as are the per-file `"message_type":"error"` lines; stdout does not carry them.

The final message can quote a path, so only the reason at its end says what went wrong: `path Connection lost: not found`. A full disk during a restore gives `Fatal: There were N errors`, with `no space left on device` only in the per-file lines, or `cannot create target directory: mkdir <path>: no space left on device`. `dump` writes its final message as a plain `Fatal:` line, also with `--json`.

| Situation | Exit code | How to tell it apart |
| --- | --- | --- |
| Success | 0 | |
| Some files unreadable, snapshot saved | 3 | One `"message_type":"error"` line per file, with the path in `item` |
| Repository does not exist | 10 | |
| Repository locked | 11 | |
| Wrong password | 12 | |
| Interrupted with SIGINT | 130 | The lock is removed |
| SSH key rejected | 1 | stderr: `Permission denied (publickey` |
| Server host key changed | 1 | stderr: `Host key verification failed.`, or `no matching host key type found` if the server no longer has a key of the pinned type |
| Server unreachable | 1 | stderr: `Connection refused` (other network errors have their own ssh text) |
| Connection dropped mid-backup | 1 | `ssh command exited: exit status 255`, with `closed by remote host` or `Broken pipe` from `ssh` |
| Target full | 1 | `no space left on device` (on a tmpfs; a Storage Box quota may word it differently) |
| Every source folder missing | 1 | `all source directories/files do not exist` |

**All SSH failures share exit code 1 and the same final message.** Only the lines from `ssh` on stderr separate a rejected key from a missing network, so the engine must read stderr. restic may exit before it has relayed those lines: under CPU load the reason was often lost. So `sftp-link`, which restic starts in place of `ssh`, writes the reason to the file given with `--log`, and the engine reads it after restic has exited. `Connection closed by remote host` is then not always written. A connection that dropped during a backup ended with `Fatal: unable to save snapshot: error flushing repository: ssh command exited: exit status 255`, not with `connection lost`. The engine takes both as a lost connection, but only when nothing from `ssh` shows a more precise cause, as a rejected key gives status 255 too.

**An unreadable source folder still produces a snapshot.** When restic could not open the chosen folder itself, it saved an empty snapshot and exited with code 3, the same as for a single unreadable file. The engine must treat an error on the folder's own path as a failed backup. Each unreadable path is reported twice, with `"during":"scan"` and `"during":"archival"`.

## Behaviour the engine relies on

- **Passing the SSH command:** `-o sftp.command=...` is parsed as CSV before it is split into arguments like a shell does. A plain double quote is refused, so a path with a space needs care. Every argument in double quotes, and the whole option CSV-encoded, worked with a space, a comma and an apostrophe in the path.
- **Connections:** one restic process opens one `ssh` process, whatever `sftp.connections` is. Rootcellar no longer uses `ssh`, but the program that restic starts in its place behaves the same towards restic: exit status 255 and a log file with the reason.
- **Speed of SSH, measured 2026-12-30** with a server on the same machine, and a delay added in between. MB/s:

  | | 1 connection, 0 ms | 1 connection, 20 ms | 4 connections, 20 ms |
  | --- | --- | --- | --- |
  | `ssh` of Windows, on a GitHub Windows machine | 11 | 12 | 30 |
  | Go's SSH client, same machine | 632 | 95 | 356 |
  | `ssh` on Linux | | 90 | 330 |

  So the program sets the limit on Windows, not the delay. With another client, the 2 MB that SSH allows under way on a connection do, and more connections help. A Windows machine with a gigabit line and 17 ms to a Storage Box sent about 5 MB/s with `ssh`, and about 75 MB/s with ours over 4 connections.
- **Many connections, tried 2027-01-01** on Linux with a backup of 600 MB to a server that took 4 MB/s on each connection and had no delay:

  | `connections` | Used | Time | Memory of restic | Memory of `sftp-link` |
  | --- | --- | --- | --- | --- |
  | 4 | 4 | 47 s | 200 MB | 45 MB |
  | 23 | 15 | 19 s | 218 MB | 200 MB |
  | 100 | 17 | 15 s | 209 MB | 315 MB |
  | 50, but the server allowed 6 | 6 | 31 s | 212 MB | 331 MB |

  A new connection is only made when all others have a file open, so a high number is not used up. While the server was at its limit, `sftp-link` asked it once for one more, and another computer could not open its repository until the backup had ended.
- **More than 10 connections to a real Storage Box, seen 2027-01-01** on a Mac. Hetzner says that an account has up to 10, but 39 were made, logged in and used from one sub-account. The server then closed two of them, 12 seconds apart, and the other 37 were still there a minute later. More than 10 gave next to nothing: about 102 MB/s with 10, 107 with 23 and 96 with 37, each a single reading and close to what a gigabit line can carry.
- **A connection that is lost in the middle of a file** leaves no half file that counts as done. restic writes to a name with `-restic-temp-`, compares the size, and renames the file only when it is closed without an error. Otherwise it removes it and sends the file again. Tried 2027-01-01 with a backup of 1.2 GB where 3 of 5 connections were cut in the middle of their data: the backup succeeded, no unfinished file was left, and `check --read-data` found nothing wrong. If the last connection is lost too, an unfinished file can stay, but restic does not take it for a pack.
- **Many threads, tried 2027-01-01** on Linux with 4 processor cores, with 1500 files of 1 MB and a target on the same disk. Every backup succeeded. restic's memory was 220 MB with 4 threads, 662 MB with 64, 1.3 GB with 200 and 5.8 GB with 1000.
- **Locks:** `forget` and `prune` are refused while a backup runs. Two backups can run at once. A killed backup leaves a lock, which does not stop later backups but does stop `prune`. `restic unlock` removed it, as the process was gone. It only asks the system whether a process with that ID exists, so it keeps the lock if another process has got the ID, even `restic unlock` itself, or, on Windows, if any program still has the dead one open. Such a lock goes when it is 30 minutes old, and the engine's later attempts get through.
- **Retention:** `--keep-within 90d` counts from the newest snapshot in the group, not from today, so nothing expires while a machine is off.
- **Monthly snapshots:** `--keep-monthly 12` includes the months already covered by the 90 days, which gives 12 months in total. It counts only months with snapshots, and keeps the oldest snapshot too while the count is not used up. `--keep-within-monthly 12m90d` counts from the newest snapshot instead, so one backup after years away removed all the old ones. The engine uses `--keep-within 90d --keep-monthly 17`: the 90 days touch up to 5 calendar months (31 January to 1 May), which leaves at least 12.
- **`forget` alone removes no data:** without `--prune` it only removes snapshot files. With the options that the engine uses, and as `forget <ID>`, the repository kept its 92 MB.
- **Progress of a backup that was cut off:** its data belongs to no snapshot, so `prune` removes it. The next backup uses it only if restic had saved an index, which it does about every 10 minutes. A backup of 943 MB was cut off after 690 seconds with 478 MB stored, and the next one added 480 MB. One that was cut off after seconds started again from the beginning.
- **`repair index` finds that data:** a backup of 600 MB over a local SFTP server was killed after 12 seconds, before any index was saved. The next one sent 414 MB after `repair index`, and all 600 MB without it. The repair took 1 second. It lists all pack files, but reads only the headers of those that are not in an index. Files that were being sent at that moment are lost: they stay on the server as `<id>-restic-temp-<random>`, 4 of them in this test, and `prune` does not remove them.
- **`repair index` needs an exclusive lock.** The lock of a backup that was cut off is in the way until `unlock` removes it, as described under Locks. That needs the same host name, so on a computer whose name follows the network, the lock can stay for 30 minutes.
- **`repair index` hides damage:** it takes pack files that are gone or have the wrong size out of the index and exits with code 0. It only says so in plain lines on stderr, also with `--json`: `removing not found pack file <id>` and `reindexing pack file <id> with unexpected size ...`. `check` still finds the damage afterwards. The next backup sends the content again if the files are still on the computer, and the repository is then whole.
- **Placeholders:** a file whose data is in the parent snapshot can be replaced with an empty file of the same name, size and time. With `--ignore-ctime --ignore-inode`, restic does not open it and points to the data that it has. Three files of 20 MB then took 8 KB, `check --read-data` found nothing after a prune, and the restored files were identical. On a Mac, 17 files restored from behind placeholders were identical too.
- **A placeholder must be unreadable:** without a parent that has it, as in another repository or with `--force`, restic would save its zeros. If it cannot be read, restic says `permission denied`, ends with exit code 3 and leaves it out of the snapshot. On a Mac, mode 0 also keeps restic from the extended attributes, so every backup ends with code 3. The access rule `everyone deny read` does not.
- **Long sleep:** restic stops itself with exit code 130 when it has not been able to renew its lock for about 22 minutes. It happened on Windows within seconds of waking after 44 minutes. A sleep of 3 minutes did no harm.
- **Keys:** a second password can be added, used and removed. restic refuses to remove the key in use.
- **Check:** plain `check` did not notice a pack file with overwritten bytes. `check --read-data-subset 100%` did. Plain `check` did notice a missing pack file.
- **Restore:** a damaged file gives an `error` line and exit code 1, and the remaining files are restored.
- **Restore, exit text:** the final message only counts the errors. A damaged file (`ciphertext verification failed`) and a full disk show only in the per-file lines.
- **Restore of one item:** `<snapshot>:<parent>` with `--include=/<name>` puts the item directly in the target. The parent is taken literally, the name is a pattern, so `*`, `?`, `[` and `\` must be escaped. A name that matches nothing gives exit code 0 and an empty target; `total_files` is then missing from the summary.
- **List of one folder:** `ls --json <snapshot> <folder>` gives the folder itself and what is directly in it. A path that is not there gives exit code 0 and no nodes. A folder with 100,000 files took 3.5 seconds. Bytes in a name that are no UTF-8 come as U+FFFD, so such a file cannot be restored by its name alone, only with its folder.
- **Size of a restore:** `restore --dry-run --json` gives `total_bytes` and reads only the folders. 100,000 items took 2.5 seconds. It cannot be used with `--verify`. `total_files` counts folders too.
- **Restore that is stopped:** restic ends with 130 and removes its lock. The files that it began stay, and already have their full size, so their content can be wrong. It first reads the data files that it has begun to the end, which can take long on a slow line.
- **Restore with errors:** restic goes on with the rest, writes a summary, and ends with exit code 1 and `There were N errors`. It then skips `--verify`. If the data with the list of a folder is lost, the only `error` line is for the folder, which is made and is empty.
- **Full target:** nothing can be read from it in the usual way, as the lock cannot be written: `unable to create lock in backend: ... no space left on device`. With `--no-lock` it can. SFTP has no code for a full disk, and the server of OpenSSH then answers only `sftp: "Failure" (SSH_FX_FAILURE)`, as its source says; this was not tried.
- **Missing or cut off data file:** a restore says so only in the per-file lines: `ReadFull(<data/...>): open ...: no such file or directory` (`file does not exist` over SFTP) or `file is too short`. After `repair index` it ends with `Unknown blob ...` or `id ... not found in repository`. An unplugged disk gives the first text too, so the engine then checks that the repository can still be opened.
- **Dropped connection during `check`:** every file restic could not fetch counts as damage, so it ends with `repository contains errors`. Only `ssh command exited` in the error lines tells the two apart.
- **What a lost connection does to `check`**, tested with an SFTP server that dies at a chosen point: while restic reads a pack, it gives `download error: ...`. While restic lists the packs, it gives `List(data) failed: ...`, and then `pack <id>: does not exist` for every healthy pack that it had not seen. From the source, a pack may also give `contains 1 errors: [partial download error: ...]`. `unexpected file size` and other `contains N errors` are real damage.
- **Damaged key, index or snapshot file:** the text is `invalid data returned`. `snapshots` and `forget` skip a snapshot file that they cannot read: they write `Ignoring "<id>": ...` to stderr, go on and exit with code 0.
- **No room for the cache or temporary files:** the error names a path in the cache or `restic-temp-pack-...`. When the cache is full, restic tries again for minutes, and `check` then ends with `repository contains errors` for a healthy repository.
- **Excludes:** `--exclude=` takes the pattern literally, also with a leading `-`, a comma, `$` or `#`. `--exclude-file` expands `$VAR`, trims spaces and skips lines starting with `#`.
- **Invalid excludes:** restic cleans the pattern, splits it at the slashes and tries each part with Go's `filepath.Match`. An unclosed `[` is refused. The engine does the same when it reads the config.
- **Negated excludes:** a pattern that starts with `!` is an exception to earlier ones.
- **Removing one snapshot:** `forget <ID>` exits with code 0 for an unknown ID, so the engine looks for the snapshot afterwards.
- **Excludes also match the folders above the source:** `--exclude tmp` with the source `/tmp/x/src` saved the folder with nothing in it and exited with code 0.
- **Symbolic link as source:** only the link is saved, with exit code 0, also when the path ends in `/`. A link higher up in the path is followed.
- **Password files:** `key add --new-password-file` trims white space around the password.
- **Snapshot age without the key:** each snapshot is one file in `snapshots/`, and its modification time is when the snapshot was saved.

## Storage with buckets (S3)

Tried on 2027-01-02 with restic 0.19.1 against [versitygw](https://github.com/versity/versitygw) and the small server in `internal/s3test`, which has the rules against deletion that Cloudflare describes. The same day, a Mac used a real bucket at Cloudflare R2, with a key for that bucket only. Setup, backup and restore worked, and the restored files were identical.

- **R2 and a wrong name for the bucket:** with a key for one bucket only, the answer is `AccessDenied` and not `NoSuchBucket`. So what we say about a rejected key also asks for a look at the name.
- **R2 and its bucket locks:** with locks on `config`, `data/`, `keys/` and `snapshots/`, backups went on, also after a refused deletion. `new-code` could not remove the old key: `The object is locked by the bucket policy.` A cleanup with the locks was not tried there.
- **It tries for 15 minutes** with each file when the key is wrong, the bucket is missing or nobody answers, and no option changes that. Only "Access Denied" ends it at once. So Rootcellar asks for a list of one object itself before each run (`internal/bucket`), and again after one that failed.
- **No repository** gives exit code 10 at once, as elsewhere.
- **The text and not the code:** restic shows the message of the storage, such as `The specified bucket does not exist.`, but not its code, such as `NoSuchBucket`. The storages have their own words for it.
- **A connection that is lost during `check`** ends, after 15 minutes, with `Load(<data/...>, ...) failed: ...` and "The repository is damaged and must be repaired". It is not damaged.
- **A rule against deletion** on files that restic wants to remove: it tries each for 15 minutes too. So Rootcellar reads what it writes, and stops it at the first refusal. restic then removes its lock, unless the rule covers that too. A cleanup that is stopped like this breaks nothing, and the next one goes on.
- **A file that is sent twice:** when the answer to an upload is lost, restic sends the file again. With a rule, the storage refuses that, as the file is there. Rootcellar takes it for a lost connection, and the next backup goes on.
- **What restic deletes in normal use** is in `locks/` all the time, and in `index/`, `data/` and `snapshots/` only in a cleanup. `index/` can be made again from `data/`.

## Real computers

Tested from 2026-12-28 to 2026-12-30 with a Mac, a Windows computer and a sub-account of a Hetzner Storage Box, on port 23 with a relative path.

- **Setup:** login with our key, approval of the host key and a new repository worked on the Mac. A setup exported there was imported on Windows and could open the backups.
- **Restore:** on the Mac, a restored file was identical to the original. On Windows, a folder of 160 files was restored from the first full backup, and compared with the originals without differences.
- **Network lost, on the Mac:** a 2.1 GB backup was cut off. `run` tried again by itself and was done about 6 minutes after the failure.
- **Sleep, on Windows, with the `ssh` of Windows:** 3 minutes did not interrupt a backup. After 44 minutes, restic stopped itself 6 seconds after the computer woke, with exit code 130, because it could not refresh its lock. The next attempt went on with what was sent.
- **Whole home folder, on Windows:** 95.9 GB and 87,856 files. The attempt that finished took 21 minutes, after others had sent part of it.
- **Files that cannot be read:** 613 in that backup, as other programs had them open. Those looked at were caches and lock files of a browser. Reading them takes VSS.
- **Small files, on Windows:** at most 65 files a second, and about 160 after restic was excluded from scanning by Windows Defender. The files may have differed too, so this is no proof.
- **Files that macOS keeps closed while the screen is locked:** on 2027-01-02 about 100 files in the home folder of a Mac could not be read, which the backup of the evening before could. Most were the search index of Spotlight, in folders named after Apple's classes `NSFileProtectionComplete` and `NSFileProtectionCompleteUnlessOpen`. A backup that was made an hour later, while somebody used the Mac, could read all but 8, and those fail every time. So the locked screen is very likely the cause. Users of other backup programs [report it](https://forums.macrumors.com/threads/does-this-file-exist-for-you-milod-service.2430197), but [Apple](https://support.apple.com/guide/security/secb010e978a/web) describes the limit on a Mac as logging out. A program can choose these classes for its own files too. Such a file is then missing from that one backup, and is in the next one that can read it. The usual class of other programs stays readable.

Not tested: a full quota on a Storage Box.

## In the background

Tried on 2026-12-30 with small programs, before the background service was built, except where another date is given. Windows was a machine at GitHub, and macOS 27.3 was a real Mac with System Integrity Protection.

- **Windows service with VSS:** as SYSTEM, restic could not read a file that another program held open, or `NTUSER.DAT` of the user who was logged in. With `--use-fs-snapshot`, both were in the backup, and the content of the open file was right. Paths in the snapshot stay the same, the backup took 12 seconds, and no shadow copy was left behind.
- **When no shadow copy can be made,** restic reports an error with the disk as the item, `failed to create snapshot for [c:\]: ` and the reason, reads the files as they are and ends with success. Without the rights, or where VSS does not work at all, it does not begin, and ends with exit code 1 and `VSS error: ` or a message about `VssApi.dll`. A shadow copy that it cannot delete is an error too, but after the snapshot is saved. This is from the source of 0.19.1 (`fs_local_vss.go` and `vss_windows.go`), not a trial. Only restic on Windows knows `--use-fs-snapshot`.
- **A shadow copy stays when restic is killed.** On 2026-12-31, a backup by the Windows service was stopped by killing restic, and its shadow copy was still there a minute later, when the trial ended. Its lock at the target stays too. When restic gets Ctrl-Break instead, which Go programs take for an interrupt, it removes both. Windows sends Ctrl-Break to a process group, so restic must have its own. It also needs the console that restic uses. A service has none, so it attaches to that of restic for a moment. A program that is only a few milliseconds old can miss the signal, also when it is sent again, and it is not known why. So restic is killed in its first half second, when it has nothing to remove yet. restic starts the program in place of `ssh` in yet another group, so that can still reach the server while restic cleans up.
- **What else SYSTEM can do:** it read a file that only the user had access to, opened the data folder that a user had made with `setup`, and sent a backup with our SSH client. Its home folder is not that of the user, so `~` must be the folder of the user who ran `setup`.
- **Files that are only in the cloud, on Windows,** tried on 2027-01-01 with a cloud service made for the test. An ordinary person who runs restic without a shadow copy gets them fetched. From a shadow copy, restic reports `The cloud operation is not supported on a read-only volume` for each file, and as SYSTEM without one `Access to the cloud file is denied`. It saves the rest and ends with exit code 3. Files that were fetched before are saved with the right content in every case, also from a shadow copy as SYSTEM.
- **Files that are only in the cloud, on a Mac:** on 2027-01-02, a real Mac with `cloud_files` on could not read any of them, in iCloud or OneDrive. restic reported `resource deadlock avoided` for each. macOS gives that error when a process may not have files fetched, [says Apple](https://developer.apple.com/documentation/technotes/tn3150-getting-ready-for-data-less-files), and a launchd job may not unless it asks. Child processes inherit what their parent may (`getiopolicy_np(3)`), so Rootcellar sets it for itself while restic backs up (`fetch_darwin.go`). To try it with a real file, put one in a new folder in iCloud Drive, choose "Remove Download" in Finder, and run `go test -count=1 -v -run TestCloudFileOnThisMac ./internal/restic` with its full path in `ROOTCELLAR_CLOUD_FILE` and a restic in `RESTIC_BIN`.
- **Freeing the space again, on a Mac,** tried on 2027-01-02 (macOS 27.3.1) with files made for it in iCloud, Dropbox and OneDrive, also from a launchd job. `FileManager.evictUbiquitousItem` freed a file in about 0.1 seconds in Dropbox and OneDrive, and 0.65 in iCloud. 175 files in iCloud took 8 seconds with 50 at a time. iCloud refused with `NSFileProviderErrorDomain -2008` before the file was uploaded, and so did OneDrive while its app was not running. To fetch a file or free it changes the change time, and not the size or the inode. The modification time moved by less than 100 nanoseconds the first time that a file was fetched after it was freed, and not after that.
- **restic takes a freed file over from the backup before,** if it was backed up after that first fetch. That needs `--ignore-ctime`. Without it, restic wants to read the file, and fails.
- **The whole flow with the app that CI built** did what it should on the same day and Mac, with files of 1 to 3 MB in iCloud and OneDrive, from Terminal and from a launchd job. They got into the backup, were only in the cloud again, were not fetched by the next backup, and were the same when restored. With too little free space they were not fetched, and the rest was backed up. The launchd job had macOS ask about iCloud Drive and OneDrive, and waited for the answers. Not tried there: more than one portion, a crash while files are fetched, and the installed app.
- **Reading the start of a file does not always fetch all of it.** On the same Mac, Dropbox fetched only the first 4 MiB when one byte was read. A larger file then stayed one that is only in the cloud, and restic failed in it after 4 MiB. iCloud and OneDrive fetched all of it, also 100 MB. A read of the whole file, and `NSFileCoordinator`, fetched all of it in all three. So `rootcellar-photos` uses the coordinator.
- **Full Disk Access:** launchd started a program that started another one to look in `~/Library/Safari`, `Mail` and `Messages`. All were refused without Full Disk Access. When the first program had it, the other one could read them too, so restic needs no access of its own. Some files stay closed also then, such as `FileProvider/*/wharf/tombstone` and `group.com.apple.secure-control-center-preferences` in `~/Library`.
- **An update takes Full Disk Access away** when the program is not signed. After it was replaced with a new version, all were refused again, although it was still at the same path. A version signed with a Developer ID kept the access when `install` replaced it (macOS 27.3.1).
