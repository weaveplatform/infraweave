package docscheck

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/specref"
)

// servedAPI is the served Deploy API, whose operations carry the tags of
// infraweave's own beside the reference's.
const servedAPI = "api/api.openapi.yaml"

// markerPrefix starts the description of a tag that marks how operations
// are built, such as handwritten, and names no capability.
const markerPrefix = "Marker tag."

// ownTags checks that the capabilities register holds an infraweave record
// for every tag the served API's operations carry that no product's
// reference has, whose ops counts those operations, and that every
// infraweave record names such a tag. The served spec declares only some of
// its tags at the top, so the operations' tags are read. Without the
// register or the served spec there is nothing to check.
func (c *checker) ownTags() error {
	reg := c.reg(capsReg)
	if reg == nil {
		return nil
	}
	b, err := fs.ReadFile(c.repo, servedAPI)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", servedAPI, err)
	}
	var spec struct {
		Tags []struct {
			Name        string `yaml:"name"`
			Description string `yaml:"description"`
		} `yaml:"tags"`
		Paths map[string]map[string]struct {
			Tags []string `yaml:"tags"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(b, &spec); err != nil {
		c.add(servedAPI, 1, "cannot read its tags: %v", err)
		return nil
	}
	reference, err := c.referenceTags()
	if err != nil {
		return err
	}
	for _, t := range spec.Tags {
		if strings.HasPrefix(t.Description, markerPrefix) {
			reference[t.Name] = true
		}
	}
	ops := map[string]int{}
	for _, item := range spec.Paths {
		for _, op := range item {
			for _, t := range op.Tags {
				if !reference[t] {
					ops[t]++
				}
			}
		}
	}
	records := map[string]map[string]any{}
	for _, rec := range reg.records {
		id, _ := rec["id"].(string)
		if name, ok := strings.CutPrefix(id, tagPrefix); ok && rec["product"] == "infraweave" {
			records[name] = rec
		}
	}
	names := make([]string, 0, len(ops))
	for name := range ops {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		rec, ok := records[name]
		if !ok {
			c.add(reg.path, 1, "has no infraweave record %s%s for tag %q of %s",
				tagPrefix, name, name, servedAPI)
			continue
		}
		if n, _ := rec["ops"].(float64); int(n) != ops[name] {
			c.add(reg.path, reg.line(tagPrefix+name), "infraweave record %s%s counts %v ops, and %s tags %d",
				tagPrefix, name, rec["ops"], servedAPI, ops[name])
		}
	}
	for name := range records {
		if ops[name] == 0 {
			c.add(reg.path, reg.line(tagPrefix+name),
				"infraweave record %s%s names a tag no operation of %s carries", tagPrefix, name, servedAPI)
		}
	}
	return nil
}

// referenceTags is every tag a product's reference declares, read as
// productTags reads them; an unreadable spec adds none, since productTags
// reports it.
func (c *checker) referenceTags() (map[string]bool, error) {
	out := map[string]bool{}
	for _, p := range specref.Products() {
		specPath := path.Join(p.Dir, p.Spec)
		b, err := fs.ReadFile(c.repo, specPath)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", specPath, err)
		}
		var spec struct {
			Tags []struct {
				Name string `yaml:"name"`
			} `yaml:"tags"`
		}
		if yaml.Unmarshal(b, &spec) != nil {
			continue
		}
		for _, t := range spec.Tags {
			out[t.Name] = true
		}
	}
	return out, nil
}
