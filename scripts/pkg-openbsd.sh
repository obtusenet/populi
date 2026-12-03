#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Build the OpenBSD package on an OpenBSD box, and bring it back:
#
#   ./scripts/pkg-openbsd.sh code@host            # the release in version.go
#   ./scripts/pkg-openbsd.sh code@host 0.20.0beta1  # a test (scripts/predist.sh)
#
# The package lands in dist/openbsd-<release>/.  The distfile must be in
# dist/ already: make distfile for a release, scripts/predist.sh for a
# test.  The box's port directory, /usr/ports/www/populi, is a copy of
# packaging/openbsd/ that this script keeps the same.  For a test
# version, the copy's DISTNAME and MODGO_VERSION are set and its
# distinfo is made on the box; the repository's port is not changed.
# (They are set in the copy, not on make's command line: a variable
# given there is passed to the make of every dependency too.)
#
# A port's user must be listed in the ports tree's user.list, or
# pkg_create refuses it; the port's own pre-fake target adds _scribe's
# line when it is missing (populi runs as scribe's user).
#
# The port builds and runs the tests; nothing is installed.  The box's
# user needs doas without a password.
set -eu
cd "$(dirname "$0")/.."
BOX=${1:?usage: $0 user@host [version]}
RELEASE=$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)
V=${2:-$RELEASE}
TARBALL="dist/populi-$V.tar.gz"
[ -f "$TARBALL" ] || { echo "$TARBALL is missing: make distfile, or scripts/predist.sh $V" >&2; exit 1; }
STAGE=/tmp/populi-port-$V

ssh -q "$BOX" "rm -rf $STAGE && mkdir -p $STAGE/pkg"
scp -q "$TARBALL" "$BOX:$STAGE/"
scp -q packaging/openbsd/Makefile packaging/openbsd/distinfo packaging/openbsd/modules.inc "$BOX:$STAGE/"
scp -q packaging/openbsd/pkg/DESCR packaging/openbsd/pkg/PLIST packaging/openbsd/pkg/README \
	packaging/openbsd/pkg/populi.rc "$BOX:$STAGE/pkg/"
ssh -q "$BOX" "set -e
	P=/usr/ports/www/populi
	doas install -d \$P/pkg
	doas install -m 0644 $STAGE/populi-$V.tar.gz /usr/ports/distfiles/
	for f in Makefile distinfo modules.inc; do doas install -m 0644 $STAGE/\$f \$P/\$f; done
	for f in DESCR PLIST README populi.rc; do doas install -m 0644 $STAGE/pkg/\$f \$P/pkg/\$f; done
	cd \$P
	if [ '$V' != '$RELEASE' ]; then
		doas sed -i -e 's/^DISTNAME =.*/DISTNAME =	populi-$V/' -e 's/^MODGO_VERSION =.*/MODGO_VERSION =	$V/' Makefile
		doas make makesum
	fi
	doas make clean=all >/dev/null
	doas rm -f /usr/ports/packages/\$(uname -m)/all/populi-$V.tgz
	# make's own status decides: a pipe into grep would report grep's.
	log=/tmp/populi-port-$V.log
	if doas make package >\$log 2>&1; then st=0; else st=\$?; fi
	grep -v checksumming \$log
	if [ \$st -ne 0 ]; then echo \"make package failed (\$st); the log is \$log on the box\" >&2; exit \$st; fi
	doas make port-lib-depends-check
	doas make clean >/dev/null"
REL=$(ssh -q "$BOX" uname -r)
mkdir -p "dist/openbsd-$REL"
scp -q "$BOX:/usr/ports/packages/amd64/all/populi-$V.tgz" "dist/openbsd-$REL/"
echo "wrote dist/openbsd-$REL/populi-$V.tgz"
