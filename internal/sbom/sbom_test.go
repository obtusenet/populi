// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package sbom

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obtusenet/populi/internal/version"
)

var root = filepath.Join("..", "..")

// The licenses scripts/sbom.mjs accepts; keep the two lists the same.
var allowed = map[string]bool{
	"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "ISC": true,
	"Apache-2.0": true, "MIT AND Apache-2.0": true, "(MPL-2.0 OR Apache-2.0)": true,
}

type spdxDoc struct {
	SPDXVersion string `json:"spdxVersion"`
	Packages    []struct {
		Name            string `json:"name"`
		Version         string `json:"versionInfo"`
		LicenseDeclared string `json:"licenseDeclared"`
	} `json:"packages"`
}

func read(t *testing.T, p ...string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{root}, p...)...))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// want is every component the binary carries: the vendored Go modules,
// as name → version.
func want(t *testing.T) map[string]string {
	t.Helper()
	w := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(read(t, "vendor", "modules.txt"))))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 3 && f[0] == "#" {
			w[f[1]] = f[2]
		}
	}
	return w
}

func TestTheBillOfMaterialsIsCurrent(t *testing.T) {
	var doc spdxDoc
	if err := json.Unmarshal(read(t, "sbom.spdx.json"), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.SPDXVersion != "SPDX-2.3" {
		t.Errorf("spdxVersion = %q", doc.SPDXVersion)
	}
	w := want(t)
	got := map[string]string{}
	for _, p := range doc.Packages {
		if p.Name == "populi" {
			if p.Version != version.Version || p.LicenseDeclared != "MIT" {
				t.Errorf("populi is %s, %s in the SBOM; the source is %s, MIT: run make sbom", p.Version, p.LicenseDeclared, version.Version)
			}
			continue
		}
		got[p.Name] = p.Version
		if !allowed[p.LicenseDeclared] {
			t.Errorf("%s %s is licensed %q, which is not on the allowed list", p.Name, p.Version, p.LicenseDeclared)
		}
	}
	for name, v := range w {
		if got[name] != v {
			t.Errorf("%s %s is in the binary, but the SBOM has %q: run make sbom", name, v, got[name])
		}
	}
	for name := range got {
		if _, ok := w[name]; !ok {
			t.Errorf("the SBOM lists %s, which the binary no longer carries: run make sbom", name)
		}
	}
	notices := string(read(t, "THIRD-PARTY-NOTICES"))
	for name, v := range w {
		if !strings.Contains(notices, "\n"+name+" "+v+"\n") {
			t.Errorf("THIRD-PARTY-NOTICES has no section for %s %s: run make sbom", name, v)
		}
	}
}

func TestTheLicense(t *testing.T) {
	l := string(read(t, "LICENSE"))
	if !strings.HasPrefix(l, "MIT License\n") || !strings.Contains(l, "Copyright (c) 2026 Obtuse Networking LLC") {
		t.Errorf("LICENSE is not the MIT license of Obtuse Networking LLC")
	}
}
