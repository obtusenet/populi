#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# A distfile for testing the packages before a release:
#
#   ./scripts/predist.sh 0.20.0beta1     # writes dist/populi-0.20.0beta1.tar.gz
#
# It is made from the working tree as it is, committed or not (new files
# included, ignored ones not), with the version set to the one given.
# Nothing is committed, tagged or changed in the tree: the version is
# changed in the tarball only, and the port's distinfo is left alone.
# A release distfile is made with make distfile, from a tag.
#
# Use a version that sorts before the release (0.20.0beta1 before
# 0.20.0), so the release's package replaces the test one.
set -eu
cd "$(dirname "$0")/.."
V=${1:?usage: $0 version}
OLD=$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)
NAME="populi-$V"
mkdir -p dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The working tree as a commit object that no branch points at.
cp "$(git rev-parse --git-path index)" "$work/index"
GIT_INDEX_FILE="$work/index" git add -A
tree=$(GIT_INDEX_FILE="$work/index" git write-tree)
commit=$(git commit-tree "$tree" -p HEAD -m "predist $V")
git archive --format=tar --prefix="$NAME/" "$commit" | tar -xf - -C "$work"

# The version, where it is written down.
d="$work/$NAME"
sed -i "s/^var Version = \".*\"\$/var Version = \"$V\"/" "$d/internal/version/version.go"
sed -i -e "s/\"name\": \"populi-$OLD\"/\"name\": \"populi-$V\"/" \
	-e "s|/spdx/populi-$OLD\"|/spdx/populi-$V\"|" \
	-e "/\"SPDXID\": \"SPDXRef-populi\"/{n;s/\"versionInfo\": \"$OLD\"/\"versionInfo\": \"$V\"/}" \
	"$d/sbom.spdx.json"
sed -i "1s/populi $OLD\$/populi $V/" "$d/THIRD-PARTY-NOTICES"
grep -q "\"versionInfo\": \"$V\"" "$d/sbom.spdx.json" || { echo "predist: the SBOM's version was not set" >&2; exit 1; }

tar -czf "dist/$NAME.tar.gz" -C "$work" "$NAME"
echo "wrote dist/$NAME.tar.gz ($(sha256sum "dist/$NAME.tar.gz" | cut -d' ' -f1))"
