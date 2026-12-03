#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Build the FreeBSD package on a FreeBSD box, and bring it back:
#
#   ./scripts/pkg-freebsd.sh user@host    # the release in version.go
#   ./scripts/pkg-freebsd.sh user@host 0.20.0beta1  # a test (scripts/predist.sh)
#
# It builds in an overlay, ~/populi-port, as the box's user; /usr/ports
# is read and never changed.  The overlay has its own distfiles, work,
# packages and port options directories, and its own UIDs and GIDs files
# with _scribe (620), which the framework reads beside the tree's.  For a
# test version the overlay's copy of the port gets that DISTVERSION and
# a distinfo made on the box; the repository's port is not changed.
#
# The package lands in dist/freebsd-<release>/.  The port runs the tests
# as part of the build; portlint and stage-qa are run too.
set -eu
cd "$(dirname "$0")/.."
BOX=${1:?usage: $0 user@host [version]}
RELEASE=$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)
V=${2:-$RELEASE}
TARBALL="dist/populi-$V.tar.gz"
[ -f "$TARBALL" ] || { echo "$TARBALL is missing: make distfile, or scripts/predist.sh $V" >&2; exit 1; }

ssh -q "$BOX" 'set -e
	O=$HOME/populi-port
	mkdir -p $O/www $O/distfiles $O/work $O/packages $O/db
	rm -rf $O/www/populi
	printf "_scribe:*:620:\n" > $O/GIDs
	printf "_scribe:*:620:620::0:0:scribe:/nonexistent:/usr/sbin/nologin\n" > $O/UIDs
	cat > $O/env.sh <<ENV
export PORTSDIR=/usr/ports DISTDIR=$O/distfiles WRKDIRPREFIX=$O/work PACKAGES=$O/packages
export PORT_DBDIR=$O/db BATCH=yes
export UID_FILES="/usr/ports/UIDs $O/UIDs" GID_FILES="/usr/ports/GIDs $O/GIDs"
ENV'
scp -q -r packaging/freebsd "$BOX:populi-port/www/populi"
scp -q "$TARBALL" "$BOX:populi-port/distfiles/"
ssh -q "$BOX" "set -e
	. ~/populi-port/env.sh
	cd ~/populi-port/www/populi
	if [ '$V' != '$RELEASE' ] || [ ! -f distinfo ]; then
		sed -i '' 's/^DISTVERSION=.*/DISTVERSION=	$V/' Makefile
		make makesum
	fi
	portlint -AC 2>&1 | grep -v 'not a git repository'
	make clean >/dev/null
	rm -f ~/populi-port/packages/All/populi-*.pkg
	# The whole log is kept, and make's own status decides: a pipe into
	# grep would report grep's.
	log=~/populi-port/package.log
	if DEVELOPER=yes make package >\$log 2>&1; then st=0; else st=\$?; fi
	grep -E '^(ok|FAIL|--- FAIL)|_test.go:|Error|QA|Warning|Creating' \$log || true
	make clean >/dev/null
	if [ \$st -ne 0 ]; then echo \"make package failed (\$st); the log is \$log on the box\" >&2; exit \$st; fi"
REL=$(ssh -q "$BOX" 'freebsd-version -u' | cut -d- -f1)
mkdir -p "dist/freebsd-$REL"
pkg=$(ssh -q "$BOX" 'ls ~/populi-port/packages/All/populi-*.pkg' | head -1)
scp -q "$BOX:$pkg" "dist/freebsd-$REL/"
echo "wrote dist/freebsd-$REL/$(basename "$pkg")"
