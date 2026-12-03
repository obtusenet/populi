# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT

BIN := bin/populi

-include local.mk

.PHONY: build test vet e2e admin-check all clean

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

all: build vet test e2e

clean:
	rm -rf bin dist
