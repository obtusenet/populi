// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/obtusenet/populi/internal/content"
)

// Moving a site's membership out of site.yaml, where scribe before
// 0.31.0 kept it, into the add-on (populi-setup(7), MOVING A SITE).

// oldLevel is a level as site.yaml's access had it.
type oldLevel struct {
	Name     string   `yaml:"name"`
	Label    string   `yaml:"label"`
	Dir      string   `yaml:"dir"`
	Includes []string `yaml:"includes"`
	Paid     bool     `yaml:"paid"`
}

// oldMembership is site.yaml's membership section.
type oldMembership struct {
	Enabled   *bool           `yaml:"enabled"`
	Service   string          `yaml:"service"`
	Dir       string          `yaml:"dir"`
	Signet    string          `yaml:"signet"`
	Signin    string          `yaml:"signin"`
	Signout   string          `yaml:"signout"`
	Manage    string          `yaml:"manage"`
	Subscribe string          `yaml:"subscribe"`
	Register  *bool           `yaml:"register"`
	License   string          `yaml:"license"`
	Addons    []AccountAddon  `yaml:"addons"`
	Mail      *MembershipMail `yaml:"mail"`
}

// oldSite is what is moved from site.yaml.
type oldSite struct {
	Access     []oldLevel     `yaml:"access"`
	Membership *oldMembership `yaml:"membership"`
	Subscribe  string         `yaml:"subscribe"`
}

// The keys of site.yaml that move.
var movedKeys = []string{"access", "membership", "subscribe"}

// Migration is what Migrate did, or would do with DryRun.
type Migration struct {
	// Files are the files written, relative to the content repository,
	// with their contents.
	Files map[string][]byte
	// SiteYAML is site.yaml without the moved sections.
	SiteYAML []byte
	// Notes are what is left to the administrator.
	Notes []string
}

// Migrate moves the membership of the site at dir into addons/populi:
// the levels and the membership section become membership.yaml, the
// members' directory and the pages' slugs addon.yaml, and site.yaml
// loses them.  With dryRun nothing is written.  It commits nothing.
func Migrate(dir string, dryRun bool) (*Migration, error) {
	sitePath := filepath.Join(dir, "site.yaml")
	raw, err := os.ReadFile(sitePath)
	if err != nil {
		return nil, fmt.Errorf("%s has no site.yaml: give the site's content repository", dir)
	}
	addon := filepath.Join(dir, content.AddonsDir, AddonName)
	if _, err := os.Stat(addon); err == nil {
		return nil, fmt.Errorf("%s is there already: the site has moved", filepath.Join(content.AddonsDir, AddonName))
	}
	var old oldSite
	if err := yaml.Unmarshal(raw, &old); err != nil {
		return nil, fmt.Errorf("site.yaml: %w", err)
	}
	m := old.Membership
	switch {
	case m == nil && len(old.Access) == 0:
		return nil, errors.New("site.yaml has no access or membership: there is nothing to move (populi init sets up a site with no members yet)")
	case m == nil || m.Enabled == nil || !*m.Enabled:
		return nil, errors.New("site.yaml's membership is not enabled: with the add-on, members are on.  Turn it on (membership: enabled: true) and move it, or remove access and membership from site.yaml and the pages, and run populi init")
	case len(old.Access) == 0:
		return nil, errors.New("site.yaml's membership is on and access has no levels: give the levels first")
	}
	if old.Subscribe != "" && m.Subscribe == "" {
		m.Subscribe = old.Subscribe
	}
	def := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	def(&m.Dir, "members")
	def(&m.Service, DefaultService)
	def(&m.Signet, DefaultSignet)
	def(&m.Signin, "signin")
	def(&m.Signout, "signout")
	def(&m.Manage, "account")
	def(&m.Subscribe, "subscribe")

	mig := &Migration{Files: map[string][]byte{}}
	var levels []Level
	for _, l := range old.Access {
		if l.Dir != "" {
			mig.Notes = append(mig.Notes, fmt.Sprintf("the level %s's dir (%s) is gone since scribe 0.28.0: every page for members is in /%s/", l.Name, l.Dir, m.Dir))
		}
		levels = append(levels, Level{Name: l.Name, Label: l.Label, Includes: l.Includes, Paid: l.Paid})
	}

	// The skeleton, with the site's own values.
	err = fs.WalkDir(skeleton, "skeleton", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := skeleton.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel("skeleton", p)
		mig.Files[filepath.Join(content.AddonsDir, AddonName, rel)] = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	addonFile := filepath.Join(content.AddonsDir, AddonName, "addon.yaml")
	a, err := migrateAddon(string(mig.Files[addonFile]), m)
	if err != nil {
		return nil, err
	}
	mig.Files[addonFile] = []byte(a)
	settings, err := migrateSettings(levels, m)
	if err != nil {
		return nil, err
	}
	mig.Files[filepath.Join(content.AddonsDir, AddonName, SettingsFile)] = settings
	// The words of the pages the site publishes itself are the site's:
	// the add-on's are written all the same, and used only when the
	// site's page is unpublished.

	mig.SiteYAML = removeKeys(raw, movedKeys)
	mig.Notes = append(mig.Notes, siteNotes(dir, m)...)

	if dryRun {
		return mig, nil
	}
	// Check what was made before writing anything: LoadSite reads the
	// add-on exactly as the service will.
	tmp, err := os.MkdirTemp("", "populi-migrate")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := writeAll(tmp, mig, raw); err != nil {
		return nil, err
	}
	if _, err := LoadSite(tmp); err != nil {
		return nil, fmt.Errorf("the moved membership does not read back: %w", err)
	}
	if err := writeAll(dir, mig, nil); err != nil {
		return nil, err
	}
	return mig, nil
}

// writeAll writes the migration's files under dir; with site, the
// original site.yaml is written first (for the check in a copy).
func writeAll(dir string, mig *Migration, site []byte) error {
	if site != nil {
		if err := os.WriteFile(filepath.Join(dir, "site.yaml"), site, 0o644); err != nil {
			return err
		}
	}
	for p, b := range mig.Files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, b, 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, "site.yaml"), mig.SiteYAML, 0o644)
}

// migrateAddon fills the skeleton's addon.yaml with the site's
// directory, slugs and service.
func migrateAddon(a string, m *oldMembership) (string, error) {
	rep := func(old, new string) error {
		if !strings.Contains(a, old) {
			return fmt.Errorf("the skeleton's addon.yaml has no %q", old)
		}
		a = strings.Replace(a, old, new, 1)
		return nil
	}
	for _, r := range [][2]string{
		{"  dir: members\n", "  dir: " + m.Dir + "\n"},
		{"{role: signin, slug: signin}", "{role: signin, slug: " + m.Signin + "}"},
		{"{role: signout, slug: signout}", "{role: signout, slug: " + m.Signout + "}"},
		{"{role: manage, slug: account}", "{role: manage, slug: " + m.Manage + "}"},
		{"{role: subscribe, slug: subscribe}", "{role: subscribe, slug: " + m.Subscribe + "}"},
	} {
		if err := rep(r[0], r[1]); err != nil {
			return "", err
		}
	}
	if m.License != "" {
		if err := rep("  - {role: subscribe, slug: "+m.Subscribe+"}\n", "  - {role: subscribe, slug: "+m.Subscribe+"}\n  - {role: license, slug: "+m.License+"}\n"); err != nil {
			return "", err
		}
	}
	if m.Service != DefaultService {
		a = strings.ReplaceAll(a, DefaultService+"/api/", m.Service+"/api/")
	}
	return a, nil
}

// migrateSettings writes membership.yaml from the old sections.
func migrateSettings(levels []Level, m *oldMembership) ([]byte, error) {
	type out struct {
		Levels   []Level         `yaml:"levels"`
		Service  string          `yaml:"service"`
		Signet   string          `yaml:"signet"`
		Register bool            `yaml:"register"`
		Mail     *MembershipMail `yaml:"mail,omitempty"`
		Addons   []AccountAddon  `yaml:"addons,omitempty"`
	}
	o := out{Levels: levels, Service: m.Service, Signet: m.Signet, Register: m.Register == nil || *m.Register, Mail: m.Mail, Addons: m.Addons}
	var b bytes.Buffer
	b.WriteString(`# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# The site's membership (populi-setup(7)), read by the member service and,
# as .Addons.populi, by the templates.  Moved from site.yaml's access
# and membership by populi migrate.  An unknown key is an error.
`)
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(o); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// removeKeys takes top-level keys out of a YAML file as text, so that
// its comments and layout stay: a key's block runs to the next line in
// the first column that is not a comment, and the comment lines right
// above the key go with it.
func removeKeys(raw []byte, keys []string) []byte {
	lines := strings.SplitAfter(string(raw), "\n")
	drop := make([]bool, len(lines))
	for i := 0; i < len(lines); i++ {
		k, _, ok := strings.Cut(lines[i], ":")
		if !ok || !slices.Contains(keys, k) {
			continue
		}
		drop[i] = true
		for j := i - 1; j >= 0 && strings.HasPrefix(lines[j], "#") && !drop[j]; j-- {
			drop[j] = true
		}
		j := i + 1
		for ; j < len(lines); j++ {
			l := lines[j]
			if l == "\n" || l == "" || l[0] == ' ' || l[0] == '\t' || l[0] == '-' {
				drop[j] = true
				continue
			}
			if l[0] == '#' {
				// A comment in the block, or the next key's: the next key's
				// when a key follows it with no indented line between.
				m := j
				for m < len(lines) && strings.HasPrefix(lines[m], "#") {
					m++
				}
				if m < len(lines) && lines[m] != "" && lines[m][0] != ' ' && lines[m][0] != '\t' && lines[m][0] != '-' && lines[m] != "\n" {
					break
				}
				drop[j] = true
				continue
			}
			break
		}
		// Keep a blank line before what follows.
		if j-1 > i && lines[j-1] == "\n" {
			drop[j-1] = false
		}
		i = j - 1
	}
	var b strings.Builder
	for i, l := range lines {
		if !drop[i] {
			b.WriteString(l)
		}
	}
	return []byte(b.String())
}

// The template names a theme of before scribe 0.31.0 used for members.
var oldTemplateRe = regexp.MustCompile(`\.Membership\b|\.Members\b|\.Subscribe\b|\.Level\b|\.Levels\b|\{\{-?\s*(?:with |if |range )?levels\b|site-members\.js`)

// The hooks' variables that scribe 0.31.0 no longer sets.
var oldHookVarRe = regexp.MustCompile(`SCRIBE_(MEMBERS|LEVELS|REACH)\b`)

// siteNotes says what is left to the administrator: a theme of the
// site's own, hooks, and the service's configuration.
func siteNotes(dir string, m *oldMembership) []string {
	var notes []string
	themes := filepath.Join(dir, "themes")
	entries, _ := os.ReadDir(themes)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t := filepath.Join(themes, e.Name())
		var uses []string
		if _, err := os.Stat(filepath.Join(t, "templates", "membership.html")); err == nil {
			uses = append(uses, "templates/membership.html (now templates/addons/populi.html)")
		}
		filepath.WalkDir(t, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(t, p)
			if d.Name() == "site-members.js" {
				uses = append(uses, rel+": the member service serves the pages' script now (<service>/members.js); remove the theme's copy")
				return nil
			}
			if found := oldTemplateRe.FindAll(b, -1); len(found) > 0 {
				seen := map[string]bool{}
				var names []string
				for _, f := range found {
					if s := strings.TrimSpace(strings.TrimLeft(string(f), "{-")); !seen[s] {
						seen[s] = true
						names = append(names, s)
					}
				}
				uses = append(uses, rel+": "+strings.Join(names, ", "))
			}
			return nil
		})
		if len(uses) > 0 {
			notes = append(notes, "the theme "+e.Name()+" uses what scribe 0.31.0 no longer gives, and must change before it builds (populi-setup(7), THE TEMPLATES; scribe-themes(5), ADD-ONS):\n    "+strings.Join(uses, "\n    "))
		}
	}
	hooks := filepath.Join(dir, "hooks")
	filepath.WalkDir(hooks, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		s := string(b)
		rel, _ := filepath.Rel(dir, p)
		if strings.Contains(s, "scribe-members") || strings.Contains(s, "SCRIBE_MEMBERSHIP") || strings.Contains(s, "MEMBERS_COMMAND") {
			notes = append(notes, rel+" mails the members through scribe-members: replace that with populi's populi-mail hook, and add populi-levels (populi-setup(7), HOOKS)")
		}
		if oldHookVarRe.MatchString(s) {
			notes = append(notes, rel+" reads SCRIBE_MEMBERS, SCRIBE_LEVELS or SCRIBE_REACH, which scribe 0.31.0 no longer sets: the members' directory is SCRIBE_RESTRICTED (scribe-hooks(8))")
		}
		return nil
	})
	if m.Mail != nil && len(m.Mail.Types) > 0 {
		notes = append(notes, "the site mails its members (mail: types "+strings.Join(m.Mail.Types, ", ")+"): populi-mail must be among its post-publish hooks")
	}
	notes = append(notes, "the service's configuration: move /etc/scribe/members.yaml to /etc/populi/populi.yaml (FreeBSD: /usr/local/etc/populi), unchanged but for the paths in it, and run populi check; the database stays where it is")
	return notes
}
