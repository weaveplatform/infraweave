package spacekinds

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// guarded is a guard's name for its kinds in the product's sources.
var guarded = regexp.MustCompile(`\) SpaceEntities\(\) string \{\s*return "([^"]+)"`)

// A kind whose guard the list lacks is one a scenario can leave in the
// run space unseen, which then refuses the space's deletion at teardown.
func TestUnitTheKindsAreThoseTheProductsSpaceGuardsName(t *testing.T) {
	var product []string
	err := repofiles.Walk(t, "internal", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		raw, err := repofiles.Read(t, path)
		if err != nil {
			return err
		}
		for _, m := range guarded.FindAllStringSubmatch(string(raw), -1) {
			product = append(product, m[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	listed := make([]string, 0, len(All))
	for _, k := range All {
		if len(k.Collections) == 0 || len(k.Lists) == 0 {
			t.Errorf("%s names no collection", k.Guard)
		}
		listed = append(listed, k.Guard)
	}
	slices.Sort(product)
	slices.Sort(listed)
	if !slices.Equal(product, listed) {
		t.Errorf("the product guards a space with\n%q\nand the list names\n%q", product, listed)
	}
}

// The product's API serves every collection the list names.
func TestUnitTheProductsAPIServesEveryCollection(t *testing.T) {
	raw, err := repofiles.Read(t, "api/api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range All {
		for _, c := range append(slices.Clone(k.Collections), k.Lists...) {
			if !strings.Contains(string(raw), "\n  /"+c+":\n") {
				t.Errorf("the API has no collection %s of %s", c, k.Guard)
			}
		}
	}
}
