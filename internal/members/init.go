// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/obtusenet/populi/internal/content"
)

// The add-on's directory as init writes it (skeleton/): addon.yaml,
// membership.yaml, the pages' words and the add-on's templates.
//
//go:embed skeleton
var skeleton embed.FS

// Init writes the add-on's directory, addons/populi, into the content
// repository at dir, for the administrator to change and commit.
// It writes nothing over a directory that is there, and commits nothing.
// It answers the files it wrote, relative to dir.
func Init(dir string) ([]string, error) {
	if st, err := os.Stat(filepath.Join(dir, "site.yaml")); err != nil || st.IsDir() {
		return nil, fmt.Errorf("%s has no site.yaml: give the site's content repository", dir)
	}
	add := filepath.Join(dir, content.AddonsDir, AddonName)
	if _, err := os.Stat(add); err == nil {
		return nil, fmt.Errorf("%s is there already: init writes nothing over it", add)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var wrote []string
	err := fs.WalkDir(skeleton, "skeleton", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel("skeleton", p)
		b, err := skeleton.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(add, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
		wrote = append(wrote, filepath.Join(content.AddonsDir, AddonName, rel))
		return nil
	})
	return wrote, err
}
