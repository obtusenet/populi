#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Check that dist/ holds the release the ports depopuli:
#
#   ./scripts/check-dist.sh [version]       # make check-dist
#
# - dist/populi-<version>.tar.gz matches the checksum
#   and size in both ports' distinfo files;
# - dist/populi-<version>.spdx.json is the sbom.spdx.json inside that
#   tarball, and it names populi <version>.
#
# These are the files published with the release.  A tarball made again
# after the checksums were committed would not match them, and the ports
# would refuse what the release offers, so the release checks this
# before the tag and again at the end.
set -eu
cd "$(dirname "$0")/.."
V=${1:-$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)}
T="populi-$V.tar.gz"
S="populi-$V.spdx.json"
fails=0
ok() { echo "ok   - $1"; }
no() { echo "FAIL - $1" >&2; fails=$((fails + 1)); }

for f in "$T" "$S"; do
	[ -f "dist/$f" ] || { echo "dist/$f is missing: make distfile" >&2; exit 1; }
done

have=$(sha256sum "dist/$T" | cut -d' ' -f1)
size=$(wc -c < "dist/$T" | tr -d ' ')

want=$(sed -n "s/^SHA256 ($T) = //p" packaging/openbsd/distinfo)
wsize=$(sed -n "s/^SIZE ($T) = //p" packaging/openbsd/distinfo)
[ "$want" = "$have" ] && [ "$wsize" = "$size" ] && ok "$T matches packaging/openbsd/distinfo" ||
	no "$T does not match packaging/openbsd/distinfo"

want=$(sed -n "s/^SHA256 ($T) = //p" packaging/freebsd/distinfo)
wsize=$(sed -n "s/^SIZE ($T) = //p" packaging/freebsd/distinfo)
[ "$want" = "$have" ] && [ "$wsize" = "$size" ] && ok "$T matches packaging/freebsd/distinfo" ||
	no "$T does not match packaging/freebsd/distinfo"

if tar -xzOf "dist/$T" "populi-$V/sbom.spdx.json" | cmp -s - "dist/$S"; then
	ok "$S is the tarball's sbom.spdx.json"
else
	no "$S is not the tarball's sbom.spdx.json"
fi
grep -q "\"name\": \"populi-$V\"" "dist/$S" && ok "$S names populi $V" ||
	no "$S does not name populi $V"

[ "$fails" = 0 ] || { echo "check-dist: $fails failures" >&2; exit 1; }
echo "check-dist: dist/$T and dist/$S are the release"
