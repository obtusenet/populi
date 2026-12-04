# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT

BIN := bin/populi

# The boxes the package targets build on, as user@host: OBSDBOX and
# FBSDBOX, on the command line or in local.mk, which is not tracked.
-include local.mk
OBSDBOX ?=
FBSDBOX ?=
need = @test -n "$(1)" || { echo "$(2) is not set: give $(2)=user@host or set it in local.mk" >&2; exit 1; }

.PHONY: build test vet e2e admin-check pages-check sandbox-check all clean sbom vuln distfile check-dist release \
	pkg-openbsd pkg-freebsd pkg-debian debian-check web-servers-check \
	web-servers-check-openbsd web-servers-check-freebsd web-servers-check-debian

# populi keeps its members in SQLite through mattn/go-sqlite3, as signet
# does, so it needs cgo and a C compiler.
build:
	CGO_ENABLED=1 go build -o $(BIN) ./cmd/populi

test:
	CGO_ENABLED=1 go test ./...
	sh scripts/hooktest.sh
	sh scripts/signetthemetest.sh
	sh scripts/mailchecktest.sh
	sh scripts/licensecheck.sh

vet:
	go vet ./...

# With a real scribe: SCRIBE=/path/to/scribe, scribe on the PATH, or
# ../scribe/bin/scribe.  Skipped, and said so, without one.
e2e: build
	./scripts/e2e.sh

# The members' administration panel in a headless browser, against the
# real populi and two stub signets.  Needs node and Playwright
# (PLAYWRIGHT=/path/to/playwright/index.mjs).
admin-check: build
	node scripts/admin-check.mjs $(BIN)

# The pages' script, members.js, in a headless browser, the member
# service's answers stubbed.  Needs node and Playwright, as admin-check.
pages-check:
	node scripts/pages-check.mjs internal/members/static/members.js

# Payment against a real Stripe sandbox, members played on Stripe's own
# pages (STRIPE_KEY=file with a sandbox's restricted key; Playwright;
# the network; several minutes).  Not part of test: it needs a key.
sandbox-check: build
	@test -n "$(STRIPE_KEY)" || { echo "STRIPE_KEY is not set: a file with a sandbox's restricted key" >&2; exit 1; }
	STRIPE_KEY="$(STRIPE_KEY)" node scripts/sandbox-check.mjs $(BIN)

# The bill of materials: sbom.spdx.json and THIRD-PARTY-NOTICES, from
# the vendored modules.  Run it after a dependency or the version
# changes; go test fails until it is run.
sbom:
	node scripts/sbom.mjs

# Known vulnerabilities in what the binary reaches (needs the network).
vuln: build
	go version $(BIN)
	govulncheck -mode=binary $(BIN)

# The release files, from the committed tree: dist/populi-<version>.tar.gz
# and its bill of materials, and the ports' distinfo files.
distfile:
	./scripts/mkdistfile.sh

check-dist:
	./scripts/check-dist.sh $(VERSION)

#	make release VERSION=0.1.0 [SKIP_PUSH=1]
release:
	SKIP_PUSH="$(SKIP_PUSH)" ./scripts/release.sh $(VERSION)

# --- packages, from the distfile in dist/ (make distfile), or with
# VERSION=<v> from scripts/predist.sh <v>.  Each lands in dist/<system>/.
pkg-openbsd:
	$(call need,$(or $(BOX),$(OBSDBOX)),OBSDBOX)
	./scripts/pkg-openbsd.sh "$(or $(BOX),$(OBSDBOX))" $(VERSION)

pkg-freebsd:
	$(call need,$(or $(BOX),$(FBSDBOX)),FBSDBOX)
	./scripts/pkg-freebsd.sh "$(or $(BOX),$(FBSDBOX))" $(VERSION)

pkg-debian:
	./scripts/pkg-debian.sh $(VERSION)

debian-check:
	./scripts/debian-systemd-check.sh $(VERSION)

# The members' web server examples, against a real populi, signet and
# scribe (SCRIBE_SRC, ../scribe; SIGNET_SRC, ../signet).
web-servers-check: web-servers-check-openbsd web-servers-check-freebsd web-servers-check-debian

web-servers-check-openbsd:
	$(call need,$(or $(BOX),$(OBSDBOX)),OBSDBOX)
	./scripts/web-servers-box.sh "$(or $(BOX),$(OBSDBOX))"

web-servers-check-freebsd:
	$(call need,$(or $(BOX),$(FBSDBOX)),FBSDBOX)
	./scripts/web-servers-box.sh "$(or $(BOX),$(FBSDBOX))"

web-servers-check-debian:
	./scripts/web-servers-box.sh debian

all: build vet test e2e

clean:
	rm -rf bin dist
