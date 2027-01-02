package catalogue_test

import (
	"maps"
	"net/url"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/features/core/catalogue"
)

// TestUnitFeatureCatalogue checks the compiled-in catalogue's rules: names
// sorted and unique, every requirement a gated feature, every preview
// marker one the feature preview read can show, and the installation's own
// names of the kinds it treats them as.
//
// ref: decision 0021
func TestUnitFeatureCatalogue(t *testing.T) {
	c := catalogue.Catalogue()
	if len(c) == 0 {
		t.Fatal("an empty catalogue")
	}
	c[0].Name = "changed"
	if catalogue.Catalogue()[0].Name == "changed" {
		t.Error("Catalogue returns the catalogue itself")
	}
	c = catalogue.Catalogue()
	for i, f := range c {
		if i > 0 && c[i-1].Name >= f.Name {
			t.Errorf("%s after %s: not sorted and unique", f.Name, c[i-1].Name)
		}
		if got, ok := catalogue.Lookup(f.Name); !ok || got.Name != f.Name {
			t.Errorf("Lookup(%s) = %+v, %t", f.Name, got, ok)
		}
		if f.Gated() != (f.LowestTier != "") {
			t.Errorf("%s: gated %t with lowest tier %q", f.Name, f.Gated(), f.LowestTier)
		}
		if f.Gated() && !slices.Contains(catalogue.SeededTiers, f.LowestTier) {
			t.Errorf("%s has unknown lowest tier %q", f.Name, f.LowestTier)
		}
		for name := range f.Values {
			if !slices.Contains(catalogue.SeededTiers, name) {
				t.Errorf("%s has unknown limit tier %q", f.Name, name)
			}
		}
		for _, r := range f.Requires {
			if req, ok := catalogue.Lookup(r); !ok || !req.Gated() {
				t.Errorf("%s requires %s, which is not a gated feature", f.Name, r)
			}
		}
		if fault := previewFault(f); fault != "" {
			t.Errorf("%s: %s", f.Name, fault)
		}
	}
	marker := func(edit func(*catalogue.Preview)) *catalogue.Preview {
		p := &catalogue.Preview{Name: "X", Description: "Does x.", DocsURL: "https://docs.example.com/x"}
		edit(p)
		return p
	}
	same := func(*catalogue.Preview) {}
	for name, f := range map[string]catalogue.Feature{
		"a preview on a limit":    {Name: "seats", Kind: catalogue.Limit, Preview: marker(same)},
		"a preview on the switch": {Name: catalogue.Billing, Kind: catalogue.Switch, Preview: marker(same)},
		"no name":                 {Name: "x", Kind: catalogue.Capability, Preview: marker(func(p *catalogue.Preview) { p.Name = "" })},
		"no description": {
			Name: "x", Kind: catalogue.Option, Preview: marker(func(p *catalogue.Preview) { p.Description = "" }),
		},
		"no docsUrl": {Name: "x", Kind: catalogue.Capability, Preview: marker(func(p *catalogue.Preview) { p.DocsURL = "" })},
		"an http docsUrl": {
			Name: "x", Kind: catalogue.Capability,
			Preview: marker(func(p *catalogue.Preview) { p.DocsURL = "http://docs.example.com/x" }),
		},
		"an http imageUrl": {
			Name: "x", Kind: catalogue.Option,
			Preview: marker(func(p *catalogue.Preview) { p.ImageURL = "http://docs.example.com/x.png" }),
		},
	} {
		if previewFault(f) == "" {
			t.Errorf("%s: the check accepts %+v", name, *f.Preview)
		}
	}
	for _, f := range []catalogue.Feature{
		{Name: "x", Kind: catalogue.Capability, Preview: marker(same)},
		{Name: "x", Kind: catalogue.Option, Preview: marker(func(p *catalogue.Preview) {
			p.ImageURL = "https://docs.example.com/x.png"
		})},
		{Name: "seats", Kind: catalogue.Limit},
	} {
		if fault := previewFault(f); fault != "" {
			t.Errorf("%s: %s", f.Name, fault)
		}
	}
	if _, ok := catalogue.Lookup("SCANS"); ok {
		t.Error("Lookup found a Spacelift spelling")
	}
	if f, _ := catalogue.Lookup(catalogue.Billing); f.Kind != catalogue.Switch {
		t.Errorf("billing is a %s", f.Kind)
	}
	if f, _ := catalogue.Lookup(
		catalogue.Operator,
	); f.Kind != catalogue.Capability ||
		f.LowestTier != catalogue.Free {
		t.Errorf("operator is a %s from %s", f.Kind, f.LowestTier)
	}
}

// previewFault is what is wrong with f's preview marker, or "" when it has
// none or the feature preview read can show it: only a capability or an
// option is a preview, and its marker has a name, a description, an https
// documentation URL and, when it has one, an https image URL.
func previewFault(f catalogue.Feature) string {
	p := f.Preview
	switch {
	case p == nil:
		return ""
	case !f.Gated():
		return "a preview marker on a " + string(f.Kind)
	case p.Name == "" || p.Description == "" || p.DocsURL == "":
		return "a preview marker without its name, description or docsUrl"
	case !isHTTPS(p.DocsURL) || p.ImageURL != "" && !isHTTPS(p.ImageURL):
		return "a preview marker with a URL that is not https"
	}
	return ""
}

func isHTTPS(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// TestUnitPreviews checks that the preview list holds every marked
// capability and option, with its marker, in catalogue order.
func TestUnitPreviews(t *testing.T) {
	drift := &catalogue.Preview{
		Name: "Drift detection", Description: "Finds resources that changed outside a run.",
		DocsURL: "https://docs.example.com/drift",
	}
	checks := &catalogue.Preview{
		Name: "Aggregated checks", Description: "One `check` per commit.",
		DocsURL: "https://docs.example.com/checks", ImageURL: "https://docs.example.com/checks.png",
	}
	catalogue.WithCatalogue(t, []catalogue.Feature{
		{Name: "aggregated", Kind: catalogue.Option, LowestTier: catalogue.Business, Preview: checks},
		{Name: catalogue.Billing, Kind: catalogue.Switch},
		{Name: "drift", Kind: catalogue.Capability, LowestTier: catalogue.Business, Preview: drift},
		{Name: "stacks", Kind: catalogue.Capability, LowestTier: catalogue.Free},
	})
	got := catalogue.Previews()
	if len(got) != 2 || got[0].Name != "aggregated" || got[1].Name != "drift" {
		t.Fatalf("previews %+v, want aggregated and drift", got)
	}
	if *got[0].Preview != *checks || *got[1].Preview != *drift {
		t.Errorf("markers %+v and %+v", *got[0].Preview, *got[1].Preview)
	}
	if f, _ := catalogue.Lookup("stacks"); f.Preview != nil {
		t.Errorf("stacks is a preview: %+v", *f.Preview)
	}
	catalogue.WithCatalogue(t, []catalogue.Feature{{Name: "stacks", Kind: catalogue.Capability, LowestTier: catalogue.Free}})
	if got := catalogue.Previews(); len(got) != 0 {
		t.Errorf("previews of a catalogue without one: %+v", got)
	}
}

// TestUnitSeededTiers checks that each seeded tier holds every smaller
// one's features, that every tier holds operator, and that Enterprise
// holds every gated feature and no limit.
func TestUnitSeededTiers(t *testing.T) {
	if !slices.Equal(catalogue.SeededTiers, []string{"Free", "Starter", "Business", "Enterprise"}) {
		t.Fatalf("seeded tiers: %v", catalogue.SeededTiers)
	}
	for name, limits := range map[string]map[string]int64{
		"Free":       {"ai-budget": 10, "seats": 2, "private-workers": 0, "public-worker-slots": 1},
		"Starter":    {"seats": 10, "private-workers": 0, "public-worker-slots": 2},
		"Business":   {"private-workers": 3, "public-worker-slots": 2},
		"Enterprise": {},
	} {
		tier, _ := catalogue.Seed(name)
		if !maps.Equal(tier.Limits, limits) {
			t.Errorf("%s limits: %v, want %v", name, tier.Limits, limits)
		}
	}
	for name, lowest := range map[string]string{
		"drift-detection":      "Business",
		"private-worker-pools": "Business",
		"sessions":             "Business",
		"ignored-runs":         "Starter",
		"repos":                "Enterprise",
	} {
		f, _ := catalogue.Lookup(name)
		if f.LowestTier != lowest {
			t.Errorf("%s starts at %s, want %s", name, f.LowestTier, lowest)
		}
	}
	var prev catalogue.Tier
	for _, name := range catalogue.SeededTiers {
		tier, ok := catalogue.Seed(name)
		if !ok || tier.Name != name {
			t.Fatalf("Seed(%s) = %+v, %t", name, tier, ok)
		}
		if !slices.IsSorted(tier.Features) || !slices.Contains(tier.Features, catalogue.Operator) {
			t.Errorf("%s: features %v", name, tier.Features)
		}
		for _, f := range prev.Features {
			if !slices.Contains(tier.Features, f) {
				t.Errorf("%s lacks %s, which %s holds", name, f, prev.Name)
			}
		}
		for l := range tier.Limits {
			if f, _ := catalogue.Lookup(l); f.Kind != catalogue.Limit {
				t.Errorf("%s limits %s, a %s", name, l, f.Kind)
			}
		}
		prev = tier
	}
	enterprise, _ := catalogue.Seed(catalogue.Enterprise)
	if !slices.Equal(enterprise.Features, catalogue.Gated()) || len(enterprise.Limits) != 0 {
		t.Errorf("Enterprise = %+v", enterprise)
	}
	free, _ := catalogue.Seed(catalogue.Free)
	if _, ok := free.Limits["seats"]; !ok {
		t.Errorf("Free has no seats limit: %v", free.Limits)
	}
	if _, ok := catalogue.Seed("Gold"); ok {
		t.Error("Seed found an unseeded tier")
	}
}

// TestUnitClosed checks that a feature whose requirement is missing leaves
// the set.
func TestUnitClosed(t *testing.T) {
	var dependent catalogue.Feature
	for _, f := range catalogue.Catalogue() {
		if len(f.Requires) > 0 {
			dependent = f
			break
		}
	}
	held := append([]string{"stacks", dependent.Name}, dependent.Requires...)
	if got := catalogue.Closed(
		held,
	); !slices.Contains(got, dependent.Name) ||
		!slices.IsSorted(got) {
		t.Errorf("with its requirements: %v", got)
	}
	if got := catalogue.Closed(
		[]string{"stacks", dependent.Name},
	); !slices.Equal(
		got,
		[]string{"stacks"},
	) {
		t.Errorf("without its requirements: %v", got)
	}
	if got := catalogue.Closed(nil); len(got) != 0 {
		t.Errorf("nothing held: %v", got)
	}
}
