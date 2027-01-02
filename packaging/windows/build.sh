#!/bin/bash
# Makes rootcellar-windows-amd64.exe, which is both the window and the command, with its icon and
# version, and puts the licences beside it, from the source in this repository.
# Runs on any system with Go.
#
#   packaging/windows/build.sh <version> <output folder>
#
# <version> is numbers, as in 0.1.42. The program itself knows its commit.
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 <version> <output folder>" >&2
  exit 2
fi
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/../../desktop"

resources=rsrc_windows_amd64.syso
trap 'rm -f "$resources"' EXIT
GOOS='' GOARCH='' go run ./internal/syso "$version" ../assets/icon/rootcellar.ico "$resources"
# production: no developer tools, and no server for them. It is a program for the console, as shells
# only wait for those, and its manifest says that it needs none.
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -tags production \
  -ldflags "-s -w -X main.number=$version" -o "$out/rootcellar-windows-amd64.exe" .
cp internal/notices/THIRD-PARTY-NOTICES.txt "$out/"
