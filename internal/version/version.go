// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// Package version holds the release version of populi.
//
// It is a variable so that a packager can stamp it at build time:
//
//	go build -ldflags "-X github.com/obtusenet/populi/internal/version.Version=0.1.0" ./cmd/populi
package version

// Version is the release version of this build.
var Version = "0.1.0"
