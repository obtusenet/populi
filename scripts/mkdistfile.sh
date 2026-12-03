#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
# Make the release files, from the committed tree:
#
#	make distfile
#
#	dist/populi-<version>.tar.gz     the source; the ports build from it
#	dist/populi-<version>.spdx.json  its bill of materials
#
# and write the ports' checksums of the tarball (packaging/openbsd/distinfo
# and packaging/freebsd/distinfo), so the two cannot disagree.  The
# release publishes both files on GitHub, which is where the ports fetch
# the tarball from, so they have to be these files, byte for byte:
# scripts/check-dist.sh checks it.
#
# The tarball holds the tracked files: the vendored dependencies,
# SQLite's sources among them, are in it, so the ports build with no
# network.
# The SBOM is the sbom.spdx.json inside it, named like the tarball.
#
# A tarball already in dist/ is never replaced by a different one: a
# release whose tarball changed after its checksums were taken cannot
# be installed from.  Remove it first if that is really meant.

set -eu
cd "$(dirname "$0")/.."

REF=${1:-HEAD}
VERSION=$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)
if [ -z "$VERSION" ]; then
	echo "cannot determine the version" >&2
	exit 1
fi

DISTNAME="populi-$VERSION"
OUT="dist/$DISTNAME.tar.gz"
DISTINFO="packaging/openbsd/distinfo"
FREEBSD_DISTINFO="packaging/freebsd/distinfo"

# The ports name the version too; a release whose ports name another
# would build the wrong tarball, or none.  (The Debian changelog and the
# Docker image take the version from the tarball.)
for want in "packaging/openbsd/Makefile:DISTNAME =	populi-$VERSION" \
	"packaging/openbsd/Makefile:MODGO_VERSION =	$VERSION" \
	"packaging/freebsd/Makefile:DISTVERSION=	$VERSION"; do
	if ! grep -qxF "${want#*:}" "${want%%:*}"; then
		echo "${want%%:*} does not say \"${want#*:}\"; set it to $VERSION" >&2
		exit 1
	fi
done

mkdir -p dist

# git archive makes the tarball from a commit, not from the files in
# the working tree.  A tarball made with changes that were never
# committed would carry the wrong code under the right version, so the
# tree has to be clean.
if [ -n "$(git status --porcelain)" ]; then
	echo "the tree has uncommitted changes; commit them first" >&2
	exit 1
fi

# git archive gives exactly the tracked files, which is what a release
# tarball should contain, and the same bytes each time from one commit.
tmp=$(mktemp "dist/.$DISTNAME.XXXXXX")
trap 'rm -f "$tmp"' EXIT
git archive --format=tar.gz --prefix="$DISTNAME/" -o "$tmp" "$REF"
if [ -f "$OUT" ] && ! cmp -s "$tmp" "$OUT"; then
	echo "$OUT exists and is not the tarball of $REF; remove it first if it is to be replaced" >&2
	exit 1
fi
chmod 0644 "$tmp"
mv "$tmp" "$OUT"
SBOM="dist/$DISTNAME.spdx.json"
git show "$REF:sbom.spdx.json" > "$SBOM"

# The ports' distinfo files hold the checksum and the size of the
# distfile, so they are written here as well.  OpenBSD's ports refuse a
# distfile whose size is not recorded.
if [ -d "$(dirname "$DISTINFO")" ]; then
	printf 'SHA256 (%s) = %s\nSIZE (%s) = %s\n' \
		"$DISTNAME.tar.gz" "$(sha256sum "$OUT" | cut -d' ' -f1)" \
		"$DISTNAME.tar.gz" "$(wc -c < "$OUT" | tr -d ' ')" > "$DISTINFO"
	echo "wrote $DISTINFO"
fi
printf 'TIMESTAMP = %s\nSHA256 (%s) = %s\nSIZE (%s) = %s\n' "$(date +%s)" \
	"$DISTNAME.tar.gz" "$(sha256sum "$OUT" | cut -d' ' -f1)" \
	"$DISTNAME.tar.gz" "$(wc -c < "$OUT" | tr -d ' ')" > "$FREEBSD_DISTINFO"
echo "wrote $FREEBSD_DISTINFO"

echo "wrote $OUT"
echo "wrote $SBOM"
