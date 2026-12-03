#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Run the web server check (scripts/web-servers-check.sh) with populi
# built from this tree:
#
#   ./scripts/web-servers-box.sh user@host [server ...]   # an OpenBSD or FreeBSD box
#   ./scripts/web-servers-box.sh debian [server ...]      # a Debian 13 container
#
# It needs a scribe checkout (SCRIBE_SRC, ../scribe by default), for
# scribe and its own web server examples, and a signet checkout
# (SIGNET_SRC, ../signet, at 0.16.0 or later).  scribe is cross-built
# here.  populi and signet need cgo (SQLite), so they are not: for the
# container they are built here, which must be Linux on amd64; for a
# box, their sources are sent and built there, which needs Go on the
# box.  A box needs the web servers installed (caddy and nginx; httpd
# is OpenBSD's own), curl and git, and doas for the box's user.  The
# container installs them from Debian's packages each time, so it needs
# the network.  Nothing is left behind on either.
set -eu
cd "$(dirname "$0")/.."
TARGET=${1:?usage: web-servers-box.sh user@host|debian [server ...]}
shift
SCRIBE_SRC=${SCRIBE_SRC:-../scribe}
SIGNET_SRC=${SIGNET_SRC:-../signet}
[ -d "$SCRIBE_SRC/cmd/scribe" ] || { echo "web-servers-box: no scribe checkout at $SCRIBE_SRC (SCRIBE_SRC)" >&2; exit 1; }
[ -d "$SIGNET_SRC/cmd/signet" ] || { echo "web-servers-box: no signet checkout at $SIGNET_SRC (SIGNET_SRC)" >&2; exit 1; }
echo "scribe: $(git -C "$SCRIBE_SRC" describe --tags --always 2>/dev/null), signet: $(git -C "$SIGNET_SRC" describe --tags --always 2>/dev/null)"

stage=$(mktemp -d)
trap 'rm -r "$stage"' EXIT
cp "$SCRIBE_SRC/examples/web-servers/Caddyfile" "$SCRIBE_SRC/examples/web-servers/nginx.conf" \
	"$SCRIBE_SRC/examples/web-servers/httpd.conf" examples/web-servers/Caddyfile-levels \
	examples/web-servers/nginx-levels.conf examples/web-servers/httpd-levels.conf \
	examples/hooks/populi-mail scripts/web-servers-check.sh "$stage/"

scribe_for() {
	(cd "$SCRIBE_SRC" && CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -o "$stage/scribe" ./cmd/scribe)
}

if [ "$TARGET" = debian ]; then
	scribe_for linux amd64
	(cd "$SIGNET_SRC" && CGO_ENABLED=1 go build -trimpath -o "$stage/signet" ./cmd/signet)
	cp -R "$SIGNET_SRC/web" "$stage/signet-web"
	CGO_ENABLED=1 go build -trimpath -o "$stage/populi" ./cmd/populi
	# Debian 13 packages Caddy 2.6, older than the example's basic_auth
	# (Caddy 2.8), so Caddy comes from Caddy's own Debian repository.
	docker run --rm -v "$stage:/check:ro" debian:13 sh -c '
		set -e
		export DEBIAN_FRONTEND=noninteractive
		apt-get update -qq >/dev/null
		apt-get install -y -qq --no-install-recommends \
			nginx git curl openssl ca-certificates gnupg >/dev/null
		curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/gpg.key |
			gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
		curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt \
			> /etc/apt/sources.list.d/caddy-stable.list
		apt-get update -qq >/dev/null
		apt-get install -y -qq --no-install-recommends caddy >/dev/null
		echo "caddy $(caddy version), $(nginx -v 2>&1)"
		sh /check/web-servers-check.sh /check '"$*"
	exit
fi

os=$(ssh -q "$TARGET" uname -s)
arch=$(ssh -q "$TARGET" uname -m)
case $os in OpenBSD) goos=openbsd ;; FreeBSD) goos=freebsd ;; *) echo "$os is not supported" >&2; exit 1 ;; esac
case $arch in amd64|x86_64) goarch=amd64 ;; arm64|aarch64) goarch=arm64 ;; *) echo "$arch is not supported" >&2; exit 1 ;; esac
# FreeBSD's packages name Go by its version (go127), with no plain go.
GO=$(ssh -q "$TARGET" 'for g in go go127 go126 go125 go124; do command -v $g && break; done' | head -1)
[ -n "$GO" ] || { echo "web-servers-box: no Go on $TARGET to build signet and populi" >&2; exit 1; }
scribe_for "$goos" "$goarch"
remote=/tmp/populi-web-servers.$$
ssh -q "$TARGET" "mkdir -m 0755 $remote"
scp -qr "$stage"/* "$TARGET:$remote/"
git -C "$SIGNET_SRC" archive --prefix=signet-src/ HEAD | ssh -q "$TARGET" "cd $remote && tar -xf - &&
	cd signet-src && $GO build -trimpath -mod=vendor -o ../signet ./cmd/signet && mv web ../signet-web"
# populi from this tree as it is, its Go sources only.
tar -cf - go.mod go.sum cmd internal vendor | ssh -q "$TARGET" "mkdir $remote/populi-src &&
	cd $remote/populi-src && tar -xf - && $GO build -trimpath -mod=vendor -o ../populi ./cmd/populi"
status=0
ssh -q "$TARGET" "echo \"caddy \$(caddy version 2>/dev/null), \$(nginx -v 2>&1)\"; doas sh $remote/web-servers-check.sh $remote $*" || status=$?
ssh -q "$TARGET" "rm -r $remote"
exit $status
