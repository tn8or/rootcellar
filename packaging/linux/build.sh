#!/bin/bash
# Makes the package rootcellar-linux-<arch>.deb from the source in this repository.
# Needs Go and dpkg-deb.
#
#   packaging/linux/build.sh <version> <arch> <output folder>
#
# <version> is numbers, as in 0.1.42. The program itself knows its commit.
# <arch> is amd64 or arm64.
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "usage: $0 <version> <arch> <output folder>" >&2
  exit 2
fi
version=$1 arch=$2
if [[ ! $version =~ ^[0-9]+(\.[0-9]+){0,2}$ ]]; then
  echo "$0: the version must be numbers, as in 0.1.42" >&2
  exit 2
fi
if [[ $arch != amd64 && $arch != arm64 ]]; then
  echo "$0: the arch must be amd64 or arm64" >&2
  exit 2
fi
mkdir -p "$3"
out=$(cd "$3" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$here/../.."

package=$work/package
install -d -m 755 "$package" "$package/DEBIAN" "$package/usr/bin" "$package/usr/share/doc/rootcellar"
GOOS=linux GOARCH=$arch CGO_ENABLED=0 go build -trimpath -o "$work/rootcellar" ./cmd/rootcellar
install -m 755 "$work/rootcellar" "$package/usr/bin/rootcellar"
install -m 644 "$here/copyright" "$package/usr/share/doc/rootcellar/copyright"
install -m 755 "$here/postinst" "$here/prerm" "$package/DEBIAN/"
sed -e "s/@VERSION@/$version/" -e "s/@ARCH@/$arch/" -e "s/@SIZE@/$(du -sk "$package/usr" | cut -f1)/" "$here/control" > "$package/DEBIAN/control"
chmod 644 "$package/DEBIAN/control"
# xz, as Debian 11 cannot read the newer zstd.
dpkg-deb -Zxz --root-owner-group --build "$package" "$out/rootcellar-linux-$arch.deb"
