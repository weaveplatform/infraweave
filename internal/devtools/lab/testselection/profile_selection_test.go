package testselection

import (
	"context"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/repo"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// protocolCompliance is a pull-request capability profile on the local
// testcontainers infrastructure whose one feature file a capability
// profile tag group places, so no parallel job partition runs it.
const (
	protocolCompliance        = "local-machine/protocol-compliance"
	protocolComplianceFeature = "test/acceptance/features/auth/compliance.feature"
)

// protocolComplianceCatalog is the fixture catalogue with protocol-compliance
// and the tag group that places its gherkin feature scenarios.
func protocolComplianceCatalog(t *testing.T) *capabilityprofile.Catalog {
	t.Helper()
	src := repofiles.FS(t, "internal/devtools/lab/testselection/testdata/hosting-environments")
	files := fstest.MapFS{}
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		files[p] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(string(raw), "\r\n", "\n"))}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	placement := files[capabilityprofile.PlacementFile]
	if placement == nil || !strings.Contains(string(placement.Data), "capabilityProfileTags:\n") {
		t.Fatalf("the fixture's %s has no capabilityProfileTags", capabilityprofile.PlacementFile)
	}
	placement.Data = []byte(strings.Replace(string(placement.Data), "capabilityProfileTags:\n",
		"capabilityProfileTags:\n  - name: protocol-compliance\n    tags: [\"@protocol-compliance\"]\n", 1))
	files["local-machine/protocol-compliance.yaml"] = &fstest.MapFile{Data: []byte("runTriggerCadence: pull-request\n" +
		"target: process\nprovisionedTestInfrastructure: local-testcontainers\n" +
		"gherkinPlacement: protocol-compliance\ngherkinFeaturePath: features\n")}
	c, err := capabilityprofile.Parse(files)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The unsafe direction of a capability profile no parallel job partition
// runs: its feature file, a package the features' test binary links and a
// package only a shipped binary under cmd links each select it, with that
// reason, and a package neither binary links selects no capability
// profile. internal/base is linked through steps/policies, internal/mid by
// cmd/infraweave alone, and internal/lonely by neither.
func TestUnitSelectionSelectsAPullRequestCapabilityProfileWithoutParallelJobPartitions(t *testing.T) {
	t.Parallel()
	cat := protocolComplianceCatalog(t)
	for name, c := range map[string]struct{ file, reason string }{
		"its feature file": {protocolComplianceFeature, "runs a gherkin feature scenario of changed " + protocolComplianceFeature},
		"a package the features' test binary links": {
			"internal/base/base.go", "the features' test binary links example.com/fixture/internal/base",
		},
		"a package only a shipped binary links": {
			"internal/mid/mid.go", "the shipped binary example.com/fixture/cmd/infraweave links example.com/fixture/internal/mid",
		},
		"a package neither binary links": {"internal/lonely/lonely.go", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, _ := fixtureRepo(t)
			write(t, dir, protocolComplianceFeature,
				"@protocol-compliance\nFeature: Compliance\n\n  Scenario: compliance\n    Given a compliance check\n")
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-q", "-m", "compliance feature")
			base := git(t, dir, "rev-parse", "HEAD")
			edit(t, dir, c.file)
			pl := Selector{
				Git: repo.Command, Go: graph.Go, GH: noGH, Dir: dir,
				Catalog: func() (*capabilityprofile.Catalog, error) { return cat, nil },
			}
			p, err := pl.Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t), Format: FormatJSON})
			if err != nil {
				t.Fatal(err)
			}
			if p.Everything != nil {
				t.Fatalf("everything: %+v", p.Everything)
			}
			if c.reason == "" {
				if len(p.CapabilityProfiles.Entries) != 0 {
					t.Errorf("changed %s selects %v; want no capability profile", c.file, names(p.CapabilityProfiles.Entries))
				}
				return
			}
			i := slices.IndexFunc(p.CapabilityProfiles.Entries, func(e Entry) bool { return e.Name == protocolCompliance })
			if i < 0 {
				t.Fatalf("changed %s does not select %s: %v", c.file, protocolCompliance, names(p.CapabilityProfiles.Entries))
			}
			if r := p.CapabilityProfiles.Entries[i].Reasons; !slices.Contains(r, c.reason) {
				t.Errorf("%s reasons = %v; want %q among them", protocolCompliance, r, c.reason)
			}
		})
	}
}
