#!/bin/bash
# Makes Rootcellar.app, for both kinds of Mac, from the source in this repository.
# Runs on a Mac with the developer tools of Apple. The app has two programs: rootcellar-app
# is the window, and rootcellar is the command that also runs in the background.
#
#   packaging/macos/build.sh <version> <identity> <output folder>
#
# <version> is numbers, as in 0.1.42. The programs themselves know their commit.
# <identity> is a signing identity in a keychain, or - to sign without a certificate.
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "usage: $0 <version> <identity> <output folder>" >&2
  exit 2
fi
version=$1 identity=$2
if [[ ! $version =~ ^[0-9]+(\.[0-9]+){0,3}$ ]]; then
  echo "$0: the version must be numbers, as in 0.1.42" >&2
  exit 2
fi
mkdir -p "$3"
out=$(cd "$3" && pwd)
source=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$source"

for arch in arm64 amd64; do
  GOOS=darwin GOARCH=$arch CGO_ENABLED=0 go build -trimpath -o "$work/$arch" ./cmd/rootcellar
  # The same oldest macOS as in Info.plist, which the linker must be told apart, as Wails
  # asks it for an older one. production: no developer tools in the window.
  (cd desktop && MACOSX_DEPLOYMENT_TARGET=13.0 GOOS=darwin GOARCH=$arch CGO_ENABLED=1 go build -trimpath \
    -tags production -ldflags "-s -w -X main.number=$version -extldflags=-mmacosx-version-min=13.0" -o "$work/app-$arch" .)
done
for arch in arm64 x86_64; do
  xcrun swiftc -O -swift-version 5 -target "$arch-apple-macos13.0" -o "$work/photos-$arch" packaging/macos/photos/main.swift \
    -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __info_plist -Xlinker packaging/macos/photos/Info.plist
done

app=$out/Rootcellar.app
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
lipo -create -output "$app/Contents/MacOS/rootcellar" "$work/arm64" "$work/amd64"
lipo -create -output "$app/Contents/MacOS/rootcellar-app" "$work/app-arm64" "$work/app-amd64"
lipo -create -output "$app/Contents/MacOS/rootcellar-photos" "$work/photos-arm64" "$work/photos-x86_64"
cp assets/icon/rootcellar.icns "$app/Contents/Resources/"
cp desktop/internal/notices/THIRD-PARTY-NOTICES.txt "$app/Contents/Resources/"
cp packaging/macos/Info.plist "$app/Contents/"
plutil -replace CFBundleShortVersionString -string "$version" "$app/Contents/Info.plist"
plutil -replace CFBundleVersion -string "$version" "$app/Contents/Info.plist"

# Apple's timestamp is only for a signature with a certificate.
timestamp=--timestamp
if [[ $identity == - ]]; then timestamp=--timestamp=none; fi
# What is inside comes first, as the signature of the app covers it. All need the
# entitlement, as macOS looks at the program that started rootcellar-photos.
sign=(codesign --force --options runtime "$timestamp" --entitlements packaging/macos/photos/entitlements.plist --sign "$identity")
"${sign[@]}" "$app/Contents/MacOS/rootcellar-photos"
# The program in the background has the identifier of the app, and so the same designated
# requirement. macOS can then take the two for one when it has given Full Disk Access.
"${sign[@]}" --identifier dk.rootcellar.app "$app/Contents/MacOS/rootcellar"
"${sign[@]}" "$app"
