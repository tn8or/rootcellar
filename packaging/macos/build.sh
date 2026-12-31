#!/bin/bash
# Makes Rootcellar.app, for both kinds of Mac, from the source in this repository.
# Runs on a Mac.
#
#   packaging/macos/build.sh <version> <identity> <output folder>
#
# <version> is numbers, as in 0.1.42. The program itself knows its commit.
# <identity> is a signing identity in a keychain, or - to sign without a certificate.
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "usage: $0 <version> <identity> <output folder>" >&2
  exit 2
fi
version=$1 identity=$2
if [[ ! $version =~ ^[0-9]+(\.[0-9]+){0,2}$ ]]; then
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
done

app=$out/Rootcellar.app
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
lipo -create -output "$app/Contents/MacOS/rootcellar" "$work/arm64" "$work/amd64"
cp assets/icon/rootcellar.icns "$app/Contents/Resources/"
cp packaging/macos/Info.plist "$app/Contents/"
plutil -replace CFBundleShortVersionString -string "$version" "$app/Contents/Info.plist"
plutil -replace CFBundleVersion -string "$version" "$app/Contents/Info.plist"

# Apple's timestamp is only for a signature with a certificate.
timestamp=--timestamp
if [[ $identity == - ]]; then timestamp=--timestamp=none; fi
codesign --force --options runtime "$timestamp" --sign "$identity" "$app"
