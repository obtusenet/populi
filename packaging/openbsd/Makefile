# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT

COMMENT =	member service for scribe sites

# The source is the tarball each release carries (SITES), made by
# scripts/mkdistfile.sh.  A version not released yet builds from a
# tarball dropped into the distfiles directory instead, which is what
# scripts/pkg-openbsd.sh does.  The Go dependencies, SQLite's C sources
# among them, are vendored, so the port builds without network access.

DISTNAME =	populi-0.2.0
PKGNAME =	${DISTNAME}

CATEGORIES =	www
HOMEPAGE =	https://github.com/obtusenet/populi/

# The person responsible for the port.
MAINTAINER =	Code <code@obtusenet.com>

# MIT (LICENSE); what it contains from other projects is MIT or Apache,
# and SQLite, in the public domain (THIRD-PARTY-NOTICES, sbom.spdx.json).
PERMIT_PACKAGE =	Yes

WANTLIB =	c pthread

MODULES =	lang/go
MODGO_VERSION =	0.2.0
MODNAME =	github.com/obtusenet/populi
MODGO_LDFLAGS =	-X ${MODNAME}/internal/version.Version=${MODGO_VERSION}

ALL_TARGET =	populi
SITES =		https://github.com/obtusenet/populi/releases/download/v${MODGO_VERSION}/
DISTFILES =	${DISTNAME}.tar.gz

# See scribe's port: the trimmed Go toolchain needs GOROOT, and
# GO111MODULE=on keeps the build in module mode, which the framework's
# MAKE_ENV would turn off.
GOROOT_LOCAL !=	go env GOROOT
GOENV =	${SETENV} ${MAKE_ENV} PATH=${PATH} GOROOT=${GOROOT_LOCAL} \
	GO111MODULE=on GOFLAGS=-mod=vendor GOPROXY=off CGO_ENABLED=1

# The tests run as part of the build.  The members are kept in SQLite
# (go-sqlite3), which is C: cgo, and the base system's cc.
do-build:
	cd ${WRKSRC} && ${GOENV} go test ./...
	cd ${WRKSRC} && ${GOENV} go build -o ${WRKBUILD}/populi \
		-ldflags "${MODGO_LDFLAGS}" ./cmd/populi
	# The sample configuration, with this system's paths in it.
	sh ${WRKSRC}/scripts/sample-config.sh \
		${LOCALSTATEDIR}/www/run/scribe/members.sock \
		${LOCALSTATEDIR}/www/scribe/content \
		${LOCALSTATEDIR}/www/scribe/db/members.db \
		${SYSCONFDIR}/populi > ${WRKBUILD}/populi.yaml

do-test:
	cd ${WRKSRC} && ${GOENV} go test ./...

# populi runs as scribe's user, which reads the content repository and
# the built site: the package declares _scribe as scribe's does (620),
# so either may be installed first.  pkg_create refuses the PLIST's
# @newuser unless _scribe is in the ports tree's user.list; its line is
# added here when it is missing, as scribe's port does.
SCRIBE_ID =	620
USER_LIST =	${PORTSDIR}/infrastructure/db/user.list
SCRIBE_SP =	[[:space:]]
USER_OURS =	^${SCRIBE_ID}${SCRIBE_SP}+_scribe${SCRIBE_SP}+_scribe${SCRIBE_SP}
USER_CLASH =	^${SCRIBE_ID}${SCRIBE_SP}|${SCRIBE_SP}_scribe${SCRIBE_SP}

pre-fake:
	@u=${USER_LIST}; \
	if grep -Eq '${USER_OURS}' $$u; then \
		:; \
	elif grep -Eq '${USER_CLASH}' $$u; then \
		echo >&2 "Error: ${SCRIBE_ID} or _scribe is taken in $$u:"; \
		grep -E '${USER_CLASH}' $$u >&2; \
		exit 1; \
	else \
		printf '%s\t_scribe\t\t_scribe\t\t%s\n' \
		    ${SCRIBE_ID} www/scribe >>$$u; \
		echo "===>  Registered _scribe (${SCRIBE_ID}) in $$u"; \
	fi

DOCDIR =	${PREFIX}/share/doc/populi
EXDIR =		${PREFIX}/share/examples/populi

do-install:
	${INSTALL_PROGRAM} ${WRKBUILD}/populi ${PREFIX}/sbin/populi
	${INSTALL_DATA_DIR} ${DOCDIR}
	cd ${WRKSRC} && ${INSTALL_DATA} README.md LICENSE THIRD-PARTY-NOTICES \
	    sbom.spdx.json docs/DESIGN.md ${DOCDIR}/
	# Examples: for the administrator to copy.  None is installed into
	# a site or a configuration.
	cd ${WRKSRC}/examples && \
	    find . -type d -exec ${INSTALL_DATA_DIR} ${EXDIR}/{} \; && \
	    find . -type f -exec ${INSTALL_DATA} {} ${EXDIR}/{} \;
	# The hooks and scripts keep their execute bit.
	cd ${WRKSRC}/examples && ${INSTALL_SCRIPT} hooks/populi-levels \
	    hooks/populi-mail ${EXDIR}/hooks/ && \
	    ${INSTALL_SCRIPT} mail/mail-check ${EXDIR}/mail/ && \
	    ${INSTALL_SCRIPT} signet/signet-theme.sh ${EXDIR}/signet/
	# The sample configuration; @sample copies it to ${SYSCONFDIR}.
	${INSTALL_DATA} ${WRKBUILD}/populi.yaml ${EXDIR}/populi.yaml
	${INSTALL_MAN_DIR} ${PREFIX}/man/man7
	${INSTALL_MAN} ${WRKSRC}/man/populi-setup.7 ${WRKSRC}/man/populi-mailgun.7 \
	    ${WRKSRC}/man/populi-sendmail.7 ${WRKSRC}/man/populi-stripe.7 \
	    ${PREFIX}/man/man7
	${INSTALL_MAN} ${WRKSRC}/man/populi.8 ${PREFIX}/man/man8

.include "modules.inc"
.include <bsd.port.mk>
