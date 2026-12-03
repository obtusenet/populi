// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// Package content reads what populi needs of a site's content
// repository, as files: site.yaml's title, address and output
// directory, the add-on's addon.yaml, and a page's front matter.
//
// populi imports nothing of scribe's.  The files are the contract
// (scribe-addons(5)): scribe checks site.yaml and the pages, so what is
// read here is read leniently, but for addon.yaml, which is populi's
// own and is read strictly, as scribe reads it.
package content

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// AddonsDir is the content repository's directory of add-ons.
const AddonsDir = "addons"

// Contract is the version of scribe-addons(5) populi writes and reads.
const Contract = 1

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidSlug says whether s is a slug, or a level's name: lowercase
// letters, digits and dashes, as scribe's.
func ValidSlug(s string) bool { return slugRe.MatchString(s) }

// Site is what populi reads of site.yaml.
type Site struct {
	Title     string `yaml:"title"`
	BaseURL   string `yaml:"base_url"`
	OutputDir string `yaml:"output_dir"`
}

// LoadSite reads <dir>/site.yaml.  Only its title, base_url and
// output_dir are read; the rest is scribe's.
func LoadSite(dir string) (Site, error) {
	var s Site
	raw, err := os.ReadFile(filepath.Join(dir, "site.yaml"))
	if err != nil {
		return s, fmt.Errorf("site.yaml: %w", err)
	}
	if err := yaml.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("site.yaml: %w", err)
	}
	return s, nil
}

// OutputPath is the built site's directory: output_dir, from the
// content repository when it is relative; "" when site.yaml has none.
func (s Site) OutputPath(dir string) string {
	if s.OutputDir == "" {
		return ""
	}
	if filepath.IsAbs(s.OutputDir) {
		return s.OutputDir
	}
	return filepath.Join(dir, s.OutputDir)
}

// Addon is an add-on's addon.yaml (scribe-addons(5)).
type Addon struct {
	Contract    int         `yaml:"contract"`
	FrontMatter []string    `yaml:"frontmatter,omitempty"`
	Restricted  *Restricted `yaml:"restricted,omitempty"`
	Pages       []Page      `yaml:"pages,omitempty"`
	Fields      []yaml.Node `yaml:"fields,omitempty"`
	Data        string      `yaml:"data,omitempty"`
}

// Restricted is where the restricted pages are written.
type Restricted struct {
	Dir string `yaml:"dir"`
}

// Page is a page the add-on supplies, by its role.
type Page struct {
	Role string `yaml:"role"`
	Slug string `yaml:"slug"`
}

// LoadAddon reads addons/<name>/addon.yaml; nil, and no error, when
// the site has no such add-on.
func LoadAddon(dir, name string) (*Addon, error) {
	file := filepath.Join(AddonsDir, name, "addon.yaml")
	raw, err := os.ReadFile(filepath.Join(dir, file))
	if errors.Is(err, os.ErrNotExist) {
		if _, serr := os.Stat(filepath.Join(dir, AddonsDir, name)); serr == nil {
			return nil, fmt.Errorf("%s: there is none: every directory of addons/ is an add-on", file)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a Addon
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&a); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if a.Contract != Contract {
		return nil, fmt.Errorf("%s: contract %d: populi reads version %d of scribe-addons(5)", file, a.Contract, Contract)
	}
	if r := a.Restricted; r != nil && !ValidSlug(r.Dir) {
		return nil, fmt.Errorf("%s: restricted.dir %q is not a directory name", file, r.Dir)
	}
	for _, p := range a.Pages {
		if !ValidSlug(p.Slug) {
			return nil, fmt.Errorf("%s: pages: slug %q is not a slug", file, p.Slug)
		}
	}
	return &a, nil
}

// FrontMatter is what populi reads of a page's front matter; scribe
// checks the rest.
type FrontMatter struct {
	Title       string    `yaml:"title"`
	Description string    `yaml:"description"`
	Template    string    `yaml:"template"`
	Access      []string  `yaml:"access"`
	Flags       []string  `yaml:"flags"`
	Date        time.Time `yaml:"date"`
	Updated     time.Time `yaml:"updated"`
}

// ParsePage reads a page's front matter: the lines between the first
// two "---".
func ParsePage(raw []byte) (FrontMatter, error) {
	var fm FrontMatter
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")
	rest, ok := strings.CutPrefix(s, "---\n")
	if !ok {
		return fm, errors.New("page: no front matter")
	}
	lines := strings.Split(rest, "\n")
	end := slices.Index(lines, "---")
	if end < 0 {
		return fm, errors.New("page: the front matter does not end")
	}
	if err := yaml.Unmarshal([]byte(strings.Join(lines[:end], "\n")), &fm); err != nil {
		return fm, fmt.Errorf("page: front matter: %w", err)
	}
	return fm, CheckAccess(fm.Access)
}

// CheckAccess checks a page's access: nil (public), or one level name
// or more, each once.
func CheckAccess(names []string) error {
	if names == nil {
		return nil
	}
	if len(names) == 0 {
		return errors.New("access is empty: leave it out for a public page, or name a level")
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if !ValidSlug(n) {
			return fmt.Errorf("access names %q, which cannot be a level: lowercase letters, digits and dashes", n)
		}
		if seen[n] {
			return fmt.Errorf("access names %q twice", n)
		}
		seen[n] = true
	}
	return nil
}

// ReadKeyFile reads an API key from its file, which others may not
// read; setting is the setting that names it, for the errors.
func ReadKeyFile(setting, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", setting, err)
	}
	if st.Mode().Perm()&0o004 != 0 {
		return "", fmt.Errorf("%s %s can be read by anybody (mode %04o); chmod o-r it", setting, path, st.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", setting, err)
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("%s %s is empty", setting, path)
	}
	return key, nil
}

// YesNo is a setting written yes or no (on/off, true/false too).
type YesNo bool

// UnmarshalYAML reads the word.
func (y *YesNo) UnmarshalYAML(value *yaml.Node) error {
	var word string
	if err := value.Decode(&word); err == nil {
		switch strings.ToLower(word) {
		case "yes", "on", "true":
			*y = true
			return nil
		case "no", "off", "false":
			*y = false
			return nil
		}
		return fmt.Errorf("%q is neither yes nor no", word)
	}
	var b bool
	if err := value.Decode(&b); err != nil {
		return errors.New("expected yes or no")
	}
	*y = YesNo(b)
	return nil
}
