#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Build the Debian package in a debian:trixie container:
#
#   ./scripts/pkg-debian.sh                # the release in version.go
#   ./scripts/pkg-debian.sh 0.20.0beta1    # a test (scripts/predist.sh)
#
# It builds from the distfile in dist/, as the other packages do, with
# packaging/debian/ as the debian/ directory and a changelog made for
# the version.  The build runs as an ordinary user (the host's uid), and
# lintian checks the result.  The .deb lands in dist/debian-13/.
#
# The image with the build tools is made once and kept
# (scribe-debian-build:trixie-go1.26, shared with scribe's build);
# the build itself uses no network.
set -eu
cd "$(dirname "$0")/.."
RELEASE=$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)
V=${1:-$RELEASE}
TARBALL="dist/populi-$V.tar.gz"
[ -f "$TARBALL" ] || { echo "$TARBALL is missing: make distfile, or scripts/predist.sh $V" >&2; exit 1; }
# Debian sorts ~ before anything, so 0.20.0~beta1 comes before 0.20.0.
DV=$(printf '%s' "$V" | sed -E 's/(alpha|beta|rc|pre)/~\1/')
# Go 1.26 from trixie-backports: trixie's own Go is 1.24, which no longer
# gets security fixes.  The tag names the Go, so a change makes a new image.
IMAGE=scribe-debian-build:trixie-go1.26
OUT=dist/debian-13
mkdir -p "$OUT"

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
	docker build -q -t "$IMAGE" - <<'DOCKERFILE'
FROM debian:trixie
RUN echo 'deb http://deb.debian.org/debian trixie-backports main' \
		> /etc/apt/sources.list.d/backports.list && \
	apt-get update && apt-get install -y --no-install-recommends \
	build-essential debhelper git lintian ca-certificates && \
	apt-get install -y --no-install-recommends -t trixie-backports golang-1.26-go && \
	rm -rf /var/lib/apt/lists/*
DOCKERFILE
fi

docker run --rm --network none \
	-v "$PWD/$TARBALL:/in/populi.tar.gz:ro" \
	-v "$PWD/packaging/debian:/in/debian:ro" \
	-v "$PWD/$OUT:/out" \
	-e V="$V" -e DV="$DV" -e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" \
	"$IMAGE" sh -euc '
	groupadd -g "$HOST_GID" builder 2>/dev/null || true
	useradd -m -u "$HOST_UID" -g "$HOST_GID" builder
	su builder -c "
		set -eu
		mkdir -p ~/b && cd ~/b
		tar -xzf /in/populi.tar.gz
		cd populi-$V
		cp -r /in/debian debian
		cat > debian/changelog <<CL
populi ($DV) trixie; urgency=medium

  * populi $V; see https://github.com/obtusenet/populi/releases.

 -- Code <code@obtusenet.com>  $(date -R)
CL
		dpkg-buildpackage -us -uc -b
		cd ..
		lintian --info --display-info --fail-on error,warning populi_${DV}_amd64.deb
		cp populi_${DV}_amd64.deb populi_${DV}_amd64.buildinfo populi_${DV}_amd64.changes /out/
	"'
echo "wrote $OUT/populi_${DV}_amd64.deb"
