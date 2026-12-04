// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/obtusenet/populi/internal/content"
)

// The site's membership, as the add-on's directory in the content
// repository says it (populi-setup(7), scribe-addons(5)):
//
//	addons/populi/addon.yaml   what scribe reads: the members' directory
//	                           (restricted: dir), the pages and their
//	                           slugs (pages), the editor's fields
//	addons/populi/membership.yaml  the levels, and the rest of what the
//	                           service needs; the templates' data too
//
// The add-on's directory is the switch: a site without it has no
// members, and every request is refused.

// AddonName is the add-on's name: its directory under addons/, its
// block in front matter, .Addons.populi in the templates.
const AddonName = "populi"

// SettingsFile is the add-on's file of the site's membership, in its
// directory.
const SettingsFile = "membership.yaml"

// Site is what the service knows of the site: site.yaml's title, base
// address and output directory, and the membership.
type Site struct {
	content.Site
	// Access are the levels.
	Access []Level
	// Membership is nil for a site without the add-on.
	Membership *Membership
	// Warnings are said when the service starts.
	Warnings []string
}

// Level is a membership level.  A page names levels in its access; the
// service decides, page by page, who may open it.
type Level struct {
	// Name is what a page's access names: lowercase letters, digits
	// and dashes.
	Name string `yaml:"name" json:"name"`
	// Label is what the pages and the editor show.  The name when not
	// given.
	Label string `yaml:"label,omitempty" json:"label"`
	// Includes names the levels whose pages this level gets as well:
	// vip includes advanced, so a page for advanced is also vip's.
	Includes []string `yaml:"includes,omitempty" json:"includes,omitempty"`
	// Paid says a member of this level pays for it: its monthly price
	// is the payment provider's, found by the level's name (payment.go).
	Paid bool `yaml:"paid,omitempty" json:"paid,omitempty"`
}

// Membership is the site's membership: membership.yaml, with the
// directory and the pages from addon.yaml.
type Membership struct {
	// Service is the address, a path on the site's host, where the
	// pages' script finds the service.
	Service string `yaml:"service,omitempty"`
	// Signet is where the members' signet is on the site's host (its
	// base_path).
	Signet string `yaml:"signet,omitempty"`
	// Register says whether readers may create their own account in
	// the members' signet: true when not given.
	Register *bool `yaml:"register,omitempty"`
	// Free is the level of a member without a current paid level: one
	// who has not paid, or whose subscription ended.  An unpaid level;
	// not given, such a member reads no members' pages.
	Free string `yaml:"free,omitempty"`
	// Mail is which pages are mailed to the members when first
	// published.
	Mail *MembershipMail `yaml:"mail,omitempty"`
	// Addons are the add-ons whose settings the account page shows, a
	// section each, in this order.
	Addons []AccountAddon `yaml:"addons,omitempty"`

	// From addon.yaml.

	// Dir is the members' directory: restricted: dir.
	Dir string `yaml:"-"`
	// The pages' slugs, by their role in addon.yaml's pages.
	Signin, Signout, Manage, Subscribe string `yaml:"-"`
	// License is the agreement's slug; "" when there is none.
	License string `yaml:"-"`
}

// settings is membership.yaml.
type settings struct {
	Levels     []Level `yaml:"levels"`
	Membership `yaml:",inline"`
}

// MembershipMail says which pages the members are mailed about.
type MembershipMail struct {
	// Types are the theme's page type names whose first publish is
	// mailed; a page with the flag nomail is not.
	Types []string `yaml:"types,omitempty"`
}

// AccountAddon is an add-on whose settings a member manages on the
// account page.
type AccountAddon struct {
	// Name is the add-on's: its tables in the member database are named
	// <name>_...
	Name string `yaml:"name" json:"name"`
	// Label is the section's heading; the name when not given.
	Label string `yaml:"label,omitempty" json:"label"`
	// Settings is where the add-on answers the member's settings, a
	// path on the site's host (GET to read, POST to change).
	Settings string `yaml:"settings" json:"settings"`
}

// NoMailFlag is the flag that keeps a page of a mailed type from being
// mailed.
const NoMailFlag = "nomail"

// What membership.yaml need not say.
const (
	DefaultService = "/membership"
	DefaultSignet  = "/account"
)

// The pages' roles in addon.yaml (pages:).  Every one is needed but the
// license.
var roles = []string{"signin", "signout", "manage", "subscribe", "license"}

// LoadSite reads site.yaml and the add-on's files.  A site without
// addons/populi has no membership (MembershipOn is false); one whose
// files are wrong is an error.
func LoadSite(dir string) (Site, error) {
	cs, err := content.LoadSite(dir)
	if err != nil {
		return Site{}, err
	}
	s := Site{Site: cs}
	a, err := content.LoadAddon(dir, AddonName)
	if err != nil {
		return s, err
	}
	if a == nil {
		return s, nil
	}
	file := filepath.Join(content.AddonsDir, AddonName, SettingsFile)
	raw, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return s, fmt.Errorf("%s: %w (populi init writes it)", file, err)
	}
	var st settings
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&st); err != nil && !errors.Is(err, io.EOF) {
		return s, fmt.Errorf("%s: %w", file, err)
	}
	m := st.Membership
	s.Access = st.Levels
	if a.Restricted == nil {
		return s, fmt.Errorf("addons/%s/addon.yaml: restricted: the members' pages need it: restricted: {dir: members}", AddonName)
	}
	m.Dir = a.Restricted.Dir
	slugs := map[string]*string{"signin": &m.Signin, "signout": &m.Signout, "manage": &m.Manage, "subscribe": &m.Subscribe, "license": &m.License}
	for _, p := range a.Pages {
		v, ok := slugs[p.Role]
		if !ok {
			return s, fmt.Errorf("addons/%s/addon.yaml: pages: the role %q is not one of the service's (%s)", AddonName, p.Role, strings.Join(roles, ", "))
		}
		*v = p.Slug
	}
	for _, r := range roles[:4] {
		if *slugs[r] == "" {
			return s, fmt.Errorf("addons/%s/addon.yaml: pages: the %s page is missing: - {role: %s, slug: ...}", AddonName, r, r)
		}
	}
	s.Membership = &m
	if err := s.check(); err != nil {
		return s, fmt.Errorf("%s: %w", file, err)
	}
	return s, nil
}

// check validates the levels and the rest, and fills the defaults.
func (s *Site) check() error {
	if err := s.checkLevels(); err != nil {
		return err
	}
	m := s.Membership
	if m.Service == "" {
		m.Service = DefaultService
	}
	if err := s.checkService(m.Service); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if m.Signet == "" {
		m.Signet = DefaultSignet
	}
	if err := s.checkService(m.Signet); err != nil {
		return fmt.Errorf("signet: %w", err)
	}
	if strings.Trim(m.Signet, "/") == strings.Trim(m.Service, "/") {
		return fmt.Errorf("signet and service are both %s", m.Service)
	}
	if mm := m.Mail; mm != nil {
		named := map[string]bool{}
		for _, t := range mm.Types {
			switch {
			case !content.ValidSlug(t):
				return fmt.Errorf("mail: types: %q is not a page type name: lowercase letters, digits and dashes", t)
			case named[t]:
				return fmt.Errorf("mail: types: %q is named twice", t)
			}
			named[t] = true
		}
	}
	seen := map[string]bool{}
	for i := range m.Addons {
		a := &m.Addons[i]
		switch {
		case !content.ValidSlug(a.Name):
			return fmt.Errorf("addons: %q is not a name: lowercase letters, digits and dashes", a.Name)
		case seen[a.Name]:
			return fmt.Errorf("addons: %q is named twice", a.Name)
		}
		seen[a.Name] = true
		if a.Label == "" {
			a.Label = a.Name
		}
		if err := s.checkService(a.Settings); err != nil {
			return fmt.Errorf("addons: %s: settings: %w", a.Name, err)
		}
	}
	if len(s.Access) == 0 {
		return errors.New("levels: there are none: a member has one")
	}
	if m.Free != "" {
		l, ok := s.Level(m.Free)
		switch {
		case !ok:
			return fmt.Errorf("free: %q is not a level", m.Free)
		case l.Paid:
			return fmt.Errorf("free: %q is a paid level", m.Free)
		}
	}
	return nil
}

// checkLevels validates the levels and fills their labels.
func (s *Site) checkLevels() error {
	byName := make(map[string]bool, len(s.Access))
	for i := range s.Access {
		l := &s.Access[i]
		switch {
		case l.Name == "":
			return fmt.Errorf("levels: level %d has no name", i+1)
		case !content.ValidSlug(l.Name):
			return fmt.Errorf("levels: level name %q: lowercase letters, digits and dashes only", l.Name)
		case byName[l.Name]:
			return fmt.Errorf("levels: level %q is declared twice", l.Name)
		}
		byName[l.Name] = true
		if l.Label == "" {
			l.Label = l.Name
		}
	}
	for _, l := range s.Access {
		seen := make(map[string]bool, len(l.Includes))
		for _, inc := range l.Includes {
			switch {
			case inc == l.Name:
				return fmt.Errorf("levels: level %q includes itself", l.Name)
			case !byName[inc]:
				return fmt.Errorf("levels: level %q includes %q, which is not a level", l.Name, inc)
			case seen[inc]:
				return fmt.Errorf("levels: level %q includes %q twice", l.Name, inc)
			}
			seen[inc] = true
		}
	}
	if cycle := s.includeCycle(); cycle != nil {
		return fmt.Errorf("levels: levels include each other in a circle: %s", strings.Join(cycle, " → "))
	}
	return nil
}

// includeCycle answers a circle of includes, as the names along it
// with the first repeated at the end, or nil when there is none.
func (s *Site) includeCycle() []string {
	const (
		unvisited = iota
		visiting
		done
	)
	state := make(map[string]int, len(s.Access))
	var path []string
	var visit func(name string) []string
	visit = func(name string) []string {
		switch state[name] {
		case visiting:
			for i, n := range path {
				if n == name {
					return append(append([]string{}, path[i:]...), name)
				}
			}
		case done:
			return nil
		}
		state[name] = visiting
		path = append(path, name)
		if l, ok := s.Level(name); ok {
			for _, inc := range l.Includes {
				if c := visit(inc); c != nil {
					return c
				}
			}
		}
		path = path[:len(path)-1]
		state[name] = done
		return nil
	}
	for _, l := range s.Access {
		if c := visit(l.Name); c != nil {
			return c
		}
	}
	return nil
}

// checkService checks the address of the service or of signet: a path
// on the site's own host, so the member's cookie goes with the script's
// requests, not under a directory the builder writes.
func (s Site) checkService(p string) error {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return fmt.Errorf("%q must be a path on the site's host, starting with /", p)
	}
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if !content.ValidSlug(seg) {
			return fmt.Errorf("%q: each part of the path is lowercase letters, digits and dashes", p)
		}
	}
	first, _, _ := strings.Cut(strings.Trim(p, "/"), "/")
	switch {
	case first == "tags" || first == "assets":
		return fmt.Errorf("%q is under /%s/, which the builder writes", p, first)
	case s.Membership != nil && s.Membership.Dir == first:
		return fmt.Errorf("%q is under /%s/, the members' directory (restricted: dir)", p, first)
	}
	return nil
}

// MembershipOn reports whether the site has members: the add-on's
// directory.
func (s Site) MembershipOn() bool { return s.Membership != nil }

// RegisterOn reports whether readers may create their own account in
// the members' signet (register, true when not given).
func (m *Membership) RegisterOn() bool {
	return m == nil || m.Register == nil || *m.Register
}

// MailsType reports whether the first publish of a page of type typ
// ("" is page) is mailed to the members.
func (s Site) MailsType(typ string) bool {
	if !s.MembershipOn() || s.Membership.Mail == nil {
		return false
	}
	if typ == "" {
		typ = "page"
	}
	for _, t := range s.Membership.Mail.Types {
		if t == typ {
			return true
		}
	}
	return false
}

// Level answers the level of that name.
func (s Site) Level(name string) (Level, bool) {
	for _, l := range s.Access {
		if l.Name == name {
			return l, true
		}
	}
	return Level{}, false
}

// covers reports whether level l gets the pages of level name: it is
// that level, or includes it, directly or through another level.
func (s Site) covers(l Level, name string) bool {
	seen := map[string]bool{}
	stack := []string{l.Name}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == name {
			return true
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		if lv, ok := s.Level(n); ok {
			stack = append(stack, lv.Includes...)
		}
	}
	return false
}

// Reach answers the levels whose members may read a page with this
// access, in the order the levels are declared: every level that is
// one of names, or includes one of them.  Empty for a public page.
func (s Site) Reach(names []string) []Level {
	var out []Level
	for _, l := range s.Access {
		for _, n := range names {
			if s.covers(l, n) {
				out = append(out, l)
				break
			}
		}
	}
	return out
}

// CheckAccess checks a page's access against the levels: a name that is
// no level makes a page nobody can read, so the pre-publish hook
// refuses it.
func (s Site) CheckAccess(names []string) error {
	if err := content.CheckAccess(names); err != nil {
		return err
	}
	for _, n := range names {
		if _, ok := s.Level(n); !ok {
			return fmt.Errorf("access names %q, which is not a level of the site (%s)", n, strings.Join(LevelNames(s.Access), ", "))
		}
	}
	return nil
}

// LevelNames answers the names of levels, in their order.
func LevelNames(levels []Level) []string {
	out := make([]string, len(levels))
	for i, l := range levels {
		out[i] = l.Name
	}
	return out
}

// settingsFiles are the files the site's membership is read from, so
// the service reads them again when one changes.
func settingsFiles(dir string) []string {
	return []string{
		filepath.Join(dir, "site.yaml"),
		filepath.Join(dir, content.AddonsDir, AddonName, "addon.yaml"),
		filepath.Join(dir, content.AddonsDir, AddonName, SettingsFile),
	}
}
