// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const oldSiteYAML = `# The site.
title: T
base_url: https://t.test
nav:
  - a
# The levels.
access:
  - name: basic
    label: Basic
  - name: vip
    dir: vip
    includes: [basic]
    paid: true
# Membership: the pages.
membership:
  enabled: true
  # a comment inside
  dir: club
  service: /m
  signin: login
  license: terms
  register: false
  mail:
    types: [post]

# Videos.
video: [youtube]
`

// A site of before scribe 0.31.0 moves into the add-on: the levels and
// settings into membership.yaml, the directory and slugs into
// addon.yaml, and site.yaml keeps the rest, comments and all.
func TestMigrate(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "site.yaml"), []byte(oldSiteYAML), 0o644)
	os.MkdirAll(filepath.Join(dir, "themes", "own", "templates"), 0o755)
	os.WriteFile(filepath.Join(dir, "themes", "own", "templates", "membership.html"), []byte(`{{define "x"}}{{.Membership.Service}}{{end}}`), 0o644)
	os.MkdirAll(filepath.Join(dir, "hooks"), 0o755)
	os.WriteFile(filepath.Join(dir, "hooks", "post-publish"), []byte("exec scribe-members mail-publish\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "hooks", "post-build"), []byte("dir=${SCRIBE_MEMBERS:-}\n"), 0o755)

	dry, err := Migrate(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "addons")); err == nil {
		t.Error("a dry run wrote the add-on")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "site.yaml")); string(b) != oldSiteYAML {
		t.Error("a dry run changed site.yaml")
	}
	if _, err := Migrate(dir, false); err != nil {
		t.Fatal(err)
	}
	site, err := LoadSite(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := site.Membership
	if m.Dir != "club" || m.Signin != "login" || m.Signout != "signout" || m.License != "terms" || m.Service != "/m" ||
		m.RegisterOn() || !site.MailsType("post") || len(site.Access) != 2 || !site.Access[1].Paid || site.Access[1].Includes[0] != "basic" {
		t.Errorf("moved: %+v %+v", m, site.Access)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "addons", "populi", "addon.yaml"))
	if !strings.Contains(string(b), "choices: /m/api/levels") {
		t.Errorf("the fields keep the default service:\n%s", b)
	}
	want := "# The site.\ntitle: T\nbase_url: https://t.test\nnav:\n  - a\n\n# Videos.\nvideo: [youtube]\n"
	if b, _ := os.ReadFile(filepath.Join(dir, "site.yaml")); string(b) != want {
		t.Errorf("site.yaml:\n%s\nwant:\n%s", b, want)
	}
	notes := strings.Join(dry.Notes, "\n")
	for _, w := range []string{"vip's dir", "membership.html", ".Membership", "hooks/post-publish", "hooks/post-build reads SCRIBE_MEMBERS", "/etc/populi/populi.yaml"} {
		if !strings.Contains(notes, w) {
			t.Errorf("the notes do not say %q:\n%s", w, notes)
		}
	}
	if _, err := Migrate(dir, false); err == nil || !strings.Contains(err.Error(), "there already") {
		t.Errorf("again: %v", err)
	}
}

func TestMigrateRefuses(t *testing.T) {
	for name, c := range map[string]struct{ site, want string }{
		"nothing":  {"title: T\n", "nothing to move"},
		"off":      {"access: [{name: a}]\nmembership: {enabled: false}\n", "not enabled"},
		"no level": {"membership: {enabled: true}\n", "no levels"},
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "site.yaml"), []byte(c.site), 0o644)
		if _, err := Migrate(dir, false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
