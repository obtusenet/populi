# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# The FreeBSD port of populi.  It builds from the tarball make distfile
# writes, which each release carries; scripts/pkg-freebsd.sh puts it in
# DISTDIR, so an unpublished version builds too.  The Go modules,
# SQLite's C sources among them, are vendored, so the build needs no
# network.  The tests run before the build.

PORTNAME=	populi
DISTVERSION=	0.2.0
CATEGORIES=	www
MASTER_SITES=	https://github.com/obtusenet/populi/releases/download/v${DISTVERSION}/

MAINTAINER=	code@obtusenet.com
COMMENT=	Member service for scribe sites
WWW=		https://github.com/obtusenet/populi/

LICENSE=	MIT
LICENSE_FILE=	${WRKSRC}/LICENSE

# The tests run the hooks' sh and git (the e2e is not part of them).
USES=		go:1.24+,modules
USE_RC_SUBR=	populi

# go-sqlite3 is C: built with cgo, which the go framework has on.
GO_TARGET=	./cmd/populi:${PREFIX}/sbin/populi
GO_BUILDFLAGS=	-mod=vendor \
		-ldflags "-X github.com/obtusenet/populi/internal/version.Version=${DISTVERSION}"
GO_TESTFLAGS=	-mod=vendor

# populi runs as scribe's user, which reads the content repository and
# the built site; the package declares it as scribe's does.
USERS=		_scribe
GROUPS=		_scribe

SUB_FILES=	pkg-message
SUB_LIST=	SCRIBE_USER=${USERS}

PORTDOCS=	DESIGN.md LICENSE README.md THIRD-PARTY-NOTICES sbom.spdx.json
PORTEXAMPLES=	*

OPTIONS_DEFINE=	DOCS EXAMPLES

MAKE_ENV+=	GOPROXY=off GOTOOLCHAIN=local GOFLAGS=-mod=vendor

pre-build:
	cd ${WRKSRC} && ${SETENV} ${MAKE_ENV} ${GO_ENV} ${GO_CMD} test ${GO_TESTFLAGS} ./...

post-build:
	${SH} ${WRKSRC}/scripts/sample-config.sh 127.0.0.1:9095 \
		${PREFIX}/www/scribe/content ${PREFIX}/www/scribe/db/members.db \
		${PREFIX}/etc/populi > ${WRKDIR}/populi.yaml

post-install:
	${MKDIR} ${STAGEDIR}${PREFIX}/etc/populi
	${INSTALL_DATA} ${WRKDIR}/populi.yaml ${STAGEDIR}${PREFIX}/etc/populi/populi.yaml.sample
	${INSTALL_MAN} ${WRKSRC}/man/populi-setup.7 ${WRKSRC}/man/populi-mailgun.7 \
	    ${WRKSRC}/man/populi-sendmail.7 ${WRKSRC}/man/populi-stripe.7 \
	    ${STAGEDIR}${PREFIX}/share/man/man7
	${INSTALL_MAN} ${WRKSRC}/man/populi.8 ${STAGEDIR}${PREFIX}/share/man/man8

post-install-DOCS-on:
	${MKDIR} ${STAGEDIR}${DOCSDIR}
	cd ${WRKSRC} && ${INSTALL_DATA} README.md LICENSE THIRD-PARTY-NOTICES \
		sbom.spdx.json docs/DESIGN.md ${STAGEDIR}${DOCSDIR}

post-install-EXAMPLES-on:
	cd ${WRKSRC}/examples && ${COPYTREE_SHARE} . ${STAGEDIR}${EXAMPLESDIR}
	${INSTALL_DATA} ${WRKDIR}/populi.yaml ${STAGEDIR}${EXAMPLESDIR}
	cd ${WRKSRC}/examples && ${INSTALL_SCRIPT} hooks/populi-levels \
		hooks/populi-mail ${STAGEDIR}${EXAMPLESDIR}/hooks && \
		${INSTALL_SCRIPT} mail/mail-check ${STAGEDIR}${EXAMPLESDIR}/mail && \
		${INSTALL_SCRIPT} signet/signet-theme.sh ${STAGEDIR}${EXAMPLESDIR}/signet

.include <bsd.port.mk>
