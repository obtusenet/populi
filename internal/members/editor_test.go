// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Access boxes' choices: the levels, in order, with what each
// includes and whether it is paid.
func TestEditorLevels(t *testing.T) {
	h := newHarness(t)
	res := h.req("GET", "/membership/api/levels", "", nil, nil)
	var got []choiceOut
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil || res.StatusCode != 200 {
		t.Fatalf("%d %v", res.StatusCode, err)
	}
	want := []choiceOut{{"basic", "Basic", ""}, {"vip", "VIP", "includes Basic; paid"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("levels %+v, want %+v", got, want)
	}
}

// What the i buttons say of a page's access and of its mail.
func TestEditorDescribe(t *testing.T) {
	h := newHarness(t)
	ask := func(field string, fm map[string]any) infoOut {
		t.Helper()
		res := h.req("POST", "/membership/api/describe/"+field, "", map[string]any{"slug": "p", "frontmatter": fm}, nil)
		var out infoOut
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %d %v", field, res.StatusCode, err)
		}
		return out
	}
	if got := ask("access", map[string]any{}); got.Text != "Public: anyone can read this page." {
		t.Errorf("public: %+v", got)
	}
	if got := ask("access", map[string]any{"access": []string{"basic"}}); got.Text != "Readable by the members of: Basic, VIP." {
		t.Errorf("basic: %+v", got)
	}
	if got := ask("access", map[string]any{"access": []string{"gold"}}); !strings.Contains(got.Error, "Not a level of the site: gold") {
		t.Errorf("gold: %+v", got)
	}
	// The harness's site mails nothing.
	if got := ask("tags", map[string]any{"template": "post"}); got.Text != "" || got.Error != "" {
		t.Errorf("no mail: %+v", got)
	}
	settings := filepath.Join(h.content, "addons", AddonName, SettingsFile)
	if err := os.WriteFile(settings, []byte(testSettings+"mail: {types: [post]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		fm   map[string]any
		want string
	}{
		{map[string]any{"template": "post"}, "Mailed to the members, when it is first published."},
		{map[string]any{"template": "post", "access": []string{"vip"}}, "Mailed to the members who can read it"},
		{map[string]any{"template": "post", "flags": []string{"nomail"}}, "it has the flag #nomail"},
		{map[string]any{}, "only pages of the types post are"},
		{map[string]any{"template": "post", "access": []string{"gold"}}, "no member can read it"},
	} {
		if got := ask("tags", c.fm); !strings.Contains(got.Text, c.want) {
			t.Errorf("%v: %+v, want %q", c.fm, got, c.want)
		}
	}
	if res := h.req("POST", "/membership/api/describe/title", "", map[string]any{}, nil); res.StatusCode != 404 {
		t.Errorf("another field: %d", res.StatusCode)
	}
	if res := h.req("POST", "/membership/api/describe/access", "", "not json", map[string]string{"Content-Type": "application/json"}); res.StatusCode != 400 {
		t.Errorf("not JSON: %d", res.StatusCode)
	}
}

// The service serves the pages' script.
func TestServesTheScript(t *testing.T) {
	h := newHarness(t)
	res := h.req("GET", "/membership/members.js", "", nil, nil)
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") || !strings.Contains(string(b), "data-filled") {
		t.Errorf("%d %s %.60s", res.StatusCode, res.Header.Get("Content-Type"), b)
	}
}

// init writes the add-on's directory, which reads as a site's
// membership, and writes nothing over one that is there.
func TestInit(t *testing.T) {
	dir := t.TempDir()
	if _, err := Init(dir); err == nil || !strings.Contains(err.Error(), "no site.yaml") {
		t.Errorf("no site.yaml: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "site.yaml"), []byte(testSite), 0o644)
	wrote, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(wrote, " "), "addons/populi/addon.yaml") || len(wrote) < 9 {
		t.Errorf("wrote %v", wrote)
	}
	site, err := LoadSite(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := site.Membership
	if m == nil || m.Dir != "members" || m.Manage != "account" || m.Service != "/membership" || m.License != "" ||
		len(site.Access) != 1 || site.Access[0].Label != "Basic" {
		t.Errorf("the site: %+v %+v", m, site.Access)
	}
	if _, err := Init(dir); err == nil || !strings.Contains(err.Error(), "is there already") {
		t.Errorf("again: %v", err)
	}
}

// What is wrong in the add-on's files says so, and where.
func TestLoadSiteRefuses(t *testing.T) {
	for name, c := range map[string]struct{ addon, settings, want string }{
		"no restricted":      {"contract: 1\n", testSettings, "restricted: the members' pages need it"},
		"no signin page":     {strings.Replace(testAddon, "  - {role: signin, slug: signin}\n", "", 1), testSettings, "the signin page is missing"},
		"an unknown role":    {strings.Replace(testAddon, "data:", "  - {role: shop, slug: shop}\ndata:", 1), testSettings, `the role "shop"`},
		"no levels":          {testAddon, "service: /membership\n", "levels: there are none"},
		"an unknown key":     {testAddon, testSettings + "colour: red\n", "field colour not found"},
		"a level circle":     {testAddon, "levels:\n  - {name: a, includes: [b]}\n  - {name: b, includes: [a]}\n", "in a circle"},
		"service in members": {testAddon, testSettings + "service: /members/api\n", "the members' directory"},
	} {
		dir := t.TempDir()
		files := map[string]string{
			"site.yaml":                     testSite,
			"addons/populi/addon.yaml":      c.addon,
			"addons/populi/membership.yaml": c.settings,
		}
		for p, b := range files {
			p = filepath.Join(dir, p)
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte(b), 0o644)
		}
		if _, err := LoadSite(dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
