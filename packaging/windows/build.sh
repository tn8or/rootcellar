#!/bin/bash
# Makes rootcellar-app-windows-amd64.exe, with its icon and version, and puts the licences beside it, from the source in this repository.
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
# windowsgui: no console window. production: no developer tools, and no server for them.
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -tags production \
  -ldflags "-H windowsgui -s -w -X main.number=$version" -o "$out/rootcellar-app-windows-amd64.exe" .
cp internal/notices/THIRD-PARTY-NOTICES.txt "$out/"
