package docscheck

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

const (
	// catalogueDir holds one directory per platform hosting environment,
	// each with one YAML file per platform capability profile.
	catalogueDir = "test/lab/hosting-environments"
	// profilePagesDir holds one page per platform capability profile name.
	profilePagesDir = "docs/testing"
	// environmentFile is a cloud hosting environment's own file, beside
	// its capability profile files.
	environmentFile = "environment.yaml"
)

// profilePages checks that every capability profile file,
// <hosting-environment>/<capability-profile>.yaml under the catalogue, has
// its page, docs/testing/<capability-profile>.md. A capability profile that
// runs on several hosting environments shares one page. YAML files at the
// catalogue's root, such as the gherkin placement, and a hosting
// environment's own environment.yaml are no capability profile. Without the
// catalogue there is nothing to check.
func (c *checker) profilePages() error {
	err := fs.WalkDir(c.repo, catalogueDir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist) && p == catalogueDir:
			return fs.SkipDir
		case err != nil:
			return err
		case d.IsDir() || path.Ext(p) != ".yaml" || path.Base(p) == environmentFile ||
			strings.Count(strings.TrimPrefix(p, catalogueDir+"/"), "/") != 1:
			return nil
		}
		page := path.Join(profilePagesDir, strings.TrimSuffix(path.Base(p), ".yaml")+".md")
		if _, ok := c.docs[page]; !ok {
			c.add(p, 1, "capability profile has no page %s", page)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("walk %s: %w", catalogueDir, err)
	}
	return nil
}
