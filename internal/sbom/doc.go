// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// Package sbom holds the test that the bill of materials is current:
// sbom.spdx.json and THIRD-PARTY-NOTICES at the root of the source list
// every other project's code the binary carries.
// scripts/sbom.mjs writes them; this package has no code of its own.
package sbom
