// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package content

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// site.yaml: the three keys populi needs, and the rest left to scribe.
func TestLoadSite(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "site.yaml", "title: Harbour\nbase_url: https://h.test\noutput_dir: ../out\ntheme: news\nnav: [a]\n", 0o644)
	s, err := LoadSite(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "Harbour" || s.BaseURL != "https://h.test" || s.OutputPath(dir) != filepath.Join(dir, "../out") {
		t.Errorf("%+v %s", s, s.OutputPath(dir))
	}
	if _, err := LoadSite(t.TempDir()); err == nil {
		t.Error("no site.yaml was not an error")
	}
}

func TestLoadAddon(t *testing.T) {
	dir := t.TempDir()
	if a, err := LoadAddon(dir, "populi"); a != nil || err != nil {
		t.Errorf("no add-on: %v %v", a, err)
	}
	os.MkdirAll(filepath.Join(dir, "addons", "populi"), 0o755)
	if _, err := LoadAddon(dir, "populi"); err == nil || !strings.Contains(err.Error(), "there is none") {
		t.Errorf("a directory without addon.yaml: %v", err)
	}
	for body, want := range map[string]string{
		"contract: 2\n":                                       "contract 2",
		"contract: 1\ncolour: red\n":                          "field colour not found",
		"contract: 1\nrestricted: {dir: Mem}\n":               "restricted.dir",
		"contract: 1\npages: [{role: signin, slug: 'a b'}]\n": "not a slug",
	} {
		write(t, dir, "addons/populi/addon.yaml", body, 0o644)
		if _, err := LoadAddon(dir, "populi"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", body, err, want)
		}
	}
	write(t, dir, "addons/populi/addon.yaml", "contract: 1\nrestricted: {dir: members}\npages: [{role: signin, slug: signin}]\nfields: [{key: access, choices: /m/api/levels}]\ndata: membership.yaml\n", 0o644)
	a, err := LoadAddon(dir, "populi")
	if err != nil || a.Restricted.Dir != "members" || a.Pages[0].Slug != "signin" || a.Data != "membership.yaml" {
		t.Errorf("%+v %v", a, err)
	}
}

func TestParsePage(t *testing.T) {
	fm, err := ParsePage([]byte("---\r\ntitle: A\r\ntemplate: post\r\naccess: [basic]\r\nflags: [nomail]\r\ndate: 2026-01-02\r\nid: x\r\nfeatured: true\r\n---\r\n\r\nBody.\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if fm.Title != "A" || fm.Template != "post" || len(fm.Access) != 1 || fm.Flags[0] != "nomail" || fm.Date.Year() != 2026 {
		t.Errorf("%+v", fm)
	}
	for raw, want := range map[string]string{
		"title: A\n":                         "no front matter",
		"---\ntitle: A\n":                    "does not end",
		"---\naccess: []\n---\n":             "access is empty",
		"---\naccess: [Gold]\n---\n":         "cannot be a level",
		"---\naccess: [basic, basic]\n---\n": "twice",
	} {
		if _, err := ParsePage([]byte(raw)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", raw, err, want)
		}
	}
	if fm, err := ParsePage([]byte("---\n---\n")); err != nil || fm.Access != nil {
		t.Errorf("empty front matter: %+v %v", fm, err)
	}
}

func TestReadKeyFile(t *testing.T) {
	dir := t.TempDir()
	good := write(t, dir, "good", " sk_1\n", 0o600)
	if k, err := ReadKeyFile("x.api_key_file", good); err != nil || k != "sk_1" {
		t.Errorf("%q %v", k, err)
	}
	open := write(t, dir, "open", "sk_1\n", 0o644)
	os.Chmod(open, 0o644)
	if _, err := ReadKeyFile("x.api_key_file", open); err == nil || !strings.Contains(err.Error(), "x.api_key_file") {
		t.Errorf("a key others can read: %v", err)
	}
	empty := write(t, dir, "empty", "\n", 0o600)
	if _, err := ReadKeyFile("x", empty); err == nil {
		t.Error("an empty key was taken")
	}
}
