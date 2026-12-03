#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Release populi, from a clean tree with the features already committed:
#
#   make release VERSION=x.y.z [SKIP_PUSH=1]
#
# In this order:
#   1. make build, test, vet and e2e must pass; make vuln is run and only warns
#      (it needs the network).  The build must leave the tree clean.
#   2. The version is set where it is written (the program, both ports,
#      the SBOM), and committed: "release: x.y.z".
#   3. The release files are made once, from that commit, while the tree
#      is clean: dist/populi-x.y.z.tar.gz and dist/populi-x.y.z.spdx.json.
#      Their checksums go into the ports' distinfo, committed as
#      "port: the x.y.z distfile checksums".  The tarball cannot carry
#      its own checksum, so they come after it.
#   4. check-dist proves dist/ matches the distinfo files.
#   5. The annotated tag vx.y.z, on the checksum commit.
#   6. main and the tag are pushed to origin, by name, unless SKIP_PUSH.
#
# The packages are built after it from the same dist/ files (make
# pkg-openbsd, pkg-freebsd, pkg-debian); none of them makes the
# tarball again.  Then make check-dist once more, and the tarball and the
# SBOM are published with the tag.
set -eu
cd "$(dirname "$0")/.."
V=${1:-}
echo "$V" | grep -qE '^[0-9]+\.[0-9]+\.[0-9]+$' ||
	{ echo "usage: make release VERSION=x.y.z [SKIP_PUSH=1]" >&2; exit 1; }
clean() { [ -z "$(git status --porcelain)" ]; }
clean || { echo "the tree is not clean: commit the features first" >&2; exit 1; }
[ "$(git symbolic-ref --short HEAD)" = main ] || { echo "release from main" >&2; exit 1; }
if git rev-parse -q --verify "refs/tags/v$V" >/dev/null; then
	echo "v$V exists already; a tag never moves, so release another version" >&2
	exit 1
fi
OLD=$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)
echo "release: populi $OLD -> $V"

echo "--- 1. build and test"
make build test
make vet
make e2e
make vuln || echo "WARNING: make vuln failed, see above; the release goes on"
clean || { echo "the build changed tracked files (git status); commit them first" >&2; exit 1; }

echo "--- 2. the version"
sed -i "s/^var Version = \".*\"\$/var Version = \"$V\"/" internal/version/version.go
sed -i "s/^DISTNAME =	populi-.*/DISTNAME =	populi-$V/; s/^MODGO_VERSION =	.*/MODGO_VERSION =	$V/" \
	packaging/openbsd/Makefile
sed -i "s/^DISTVERSION=	.*/DISTVERSION=	$V/" packaging/freebsd/Makefile
make sbom
go test ./internal/sbom
git add -u
# The first release names the version the tree has already: nothing to
# commit then.
if git diff --cached --quiet; then
	echo "the tree says $V already: no release commit"
else
	git commit -q -m "release: $V"
	echo "committed release: $V"
fi

echo "--- 3. the release files and their checksums"
./scripts/mkdistfile.sh
git add packaging/openbsd/distinfo packaging/freebsd/distinfo
git commit -q -m "port: the $V distfile checksums"
echo "committed port: the $V distfile checksums"

echo "--- 4. check-dist"
./scripts/check-dist.sh "$V"

echo "--- 5. the tag"
git tag -a "v$V" -m "populi $V"
echo "tagged v$V"

echo "--- 6. push"
if [ -n "${SKIP_PUSH:-}" ]; then
	echo "SKIP_PUSH is set: not pushing"
else
	git push origin main "refs/tags/v$V"
fi

cat <<EOF

Released populi $V.  Next:
  make pkg-openbsd pkg-freebsd pkg-debian debian-check
  make check-dist
and publish with v$V:
  dist/populi-$V.tar.gz
  dist/populi-$V.spdx.json
EOF
