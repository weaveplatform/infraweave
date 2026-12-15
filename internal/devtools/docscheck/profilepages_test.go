package docscheck

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// TestUnitEveryCapabilityProfileHasItsPage checks that a capability profile
// file without docs/testing/<capability-profile>.md is a finding on the
// file, that a capability profile on several hosting environments needs one
// page, and that the catalogue's root files and an environment.yaml are no
// capability profile.
func TestUnitEveryCapabilityProfileHasItsPage(t *testing.T) {
	catalogue := func() fstest.MapFS {
		return fstest.MapFS{
			catalogueDir + "/gherkin-placement.yaml":              file("x: 1\n"),
			catalogueDir + "/doc.go":                              file("package x\n"),
			catalogueDir + "/local-machine/policy-workflows.yaml": file("x: 1\n"),
			catalogueDir + "/aws/cross-cloud-workers.yaml":        file("x: 1\n"),
			catalogueDir + "/gcp/cross-cloud-workers.yaml":        file("x: 1\n"),
			catalogueDir + "/gcp/environment.yaml":                file("x: 1\n"),
			catalogueDir + "/gcp/notes/deeper.yaml":               file("x: 1\n"),
			profilePagesDir + "/policy-workflows.md":              file("# Policy workflows\n"),
			profilePagesDir + "/cross-cloud-workers.md":           file("# Cross-cloud workers\n"),
		}
	}
	for _, tc := range []struct {
		name string
		edit func(m fstest.MapFS)
		want []string
	}{
		{"every capability profile has its page", func(fstest.MapFS) {}, nil},
		{"no catalogue", func(m fstest.MapFS) {
			for p := range m {
				if strings.HasPrefix(p, catalogueDir+"/") {
					delete(m, p)
				}
			}
		}, nil},
		{"a page missing", func(m fstest.MapFS) {
			delete(m, profilePagesDir+"/cross-cloud-workers.md")
		}, []string{
			catalogueDir + "/aws/cross-cloud-workers.yaml:1: capability profile has no page docs/testing/cross-cloud-workers.md",
			catalogueDir + "/gcp/cross-cloud-workers.yaml:1: capability profile has no page docs/testing/cross-cloud-workers.md",
		}},
		{"a page under another name", func(m fstest.MapFS) {
			delete(m, profilePagesDir+"/policy-workflows.md")
			m[profilePagesDir+"/policies.md"] = file("# Policies\n")
		}, []string{
			catalogueDir + "/local-machine/policy-workflows.yaml:1: capability profile has no page docs/testing/policy-workflows.md",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := catalogue()
			tc.edit(m)
			c := &checker{repo: m, docs: map[string]*doc{}}
			for p := range m {
				if strings.HasPrefix(p, profilePagesDir+"/") {
					if _, err := c.load(p); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := c.profilePages(); err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(c.found))
			for _, f := range c.found {
				got = append(got, f.String())
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("findings = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestUnitProfilePagesReadErrors checks that a catalogue that cannot be
// read is an error, not a finding.
func TestUnitProfilePagesReadErrors(t *testing.T) {
	m := fstest.MapFS{catalogueDir + "/aws/cross-cloud-workers.yaml": file("x: 1\n")}
	for _, name := range []string{catalogueDir, catalogueDir + "/aws"} {
		c := &checker{repo: failFS{m: m, name: name}, docs: map[string]*doc{}}
		if err := c.profilePages(); !errors.Is(err, errRead) {
			t.Errorf("profilePages with %s unreadable = %v, want %v", name, err, errRead)
		}
	}
}
