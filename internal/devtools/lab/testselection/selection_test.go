package testselection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// want is what a change selects: the parallel job partitions, capability
// profiles and images by name, whether the FIPS shards run, and the Go
// jobs.
type want struct {
	partitions, suites, images []string
	fips                       bool
	// goJobs are the Go jobs selected, space separated, in GoJobs' order.
	goJobs string
	// workflows, reference and generated are whether each check runs.
	workflows, reference, generated bool
}

func (w want) check(t *testing.T, p *Selection) {
	t.Helper()
	if p.Everything != nil {
		t.Fatalf("everything: %+v", p.Everything)
	}
	for _, c := range []struct {
		section   string
		got, want []string
	}{
		{"parallel job partitions", partitionNames(p.Features), w.partitions},
		{"capability profiles", names(p.CapabilityProfiles.Entries), w.suites},
		{"images", names(p.Images.Entries), w.images},
	} {
		if c.want == nil {
			c.want = []string{}
		}
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s = %v; want %v", c.section, c.got, c.want)
		}
	}
	if p.FIPS.Selected != w.fips || p.FIPS.Selected != (len(p.FIPS.Reasons) > 0) || p.FIPS.Selected == (p.FIPS.Reason != "") {
		t.Errorf("fips = %+v; want selected %v", p.FIPS, w.fips)
	}
	for _, s := range []Section{p.CapabilityProfiles, p.Images, {Entries: p.Features.ParallelJobPartitions, Reason: p.Features.Reason}} {
		if (len(s.Entries) == 0) != (s.Reason != "") {
			t.Errorf("a section has %d entries and reason %q", len(s.Entries), s.Reason)
		}
		for _, e := range s.Entries {
			if len(e.Reasons) == 0 {
				t.Errorf("%s is selected without a reason", e.Name)
			}
		}
	}
	var jobs []string
	for _, name := range GoJobs {
		v := p.Go.Job(name)
		if v.Selected {
			jobs = append(jobs, name)
		}
		if v.Selected != (len(v.Reasons) > 0) || v.Selected == (v.Reason != "") {
			t.Errorf("go %s = %+v", name, v)
		}
	}
	if got := strings.Join(jobs, " "); got != w.goJobs {
		t.Errorf("go jobs = %q; want %q", got, w.goJobs)
	}
	for name, selected := range map[string]bool{CheckWorkflows: w.workflows, CheckReference: w.reference, CheckGenerated: w.generated} {
		if v := p.Checks.Check(name); v.Selected != selected || v.Selected != (len(v.Reasons) > 0) || v.Selected == (v.Reason != "") {
			t.Errorf("check %s = %+v; want selected %v", name, *v, selected)
		}
	}
}

// gherkinProfiles are the fixture's runner-local capability profiles that
// run gherkin feature scenarios: everything the features run reaches
// selects each of them.
var gherkinProfiles = []string{
	"local-machine/deployed-server-journeys", "local-machine/kubernetes-worker-execution",
	"local-machine/policy-workflows", "local-machine/product-feature-acceptance",
}

// every is what a change to what every gherkin feature scenario runs
// selects: both parallel job partitions and every gherkin capability
// profile.
func every(goJobs string, images ...string) want {
	return want{partitions: []string{"terraform", "core"}, suites: gherkinProfiles, images: images, goJobs: goJobs}
}

// selectionFor selects change against the fixture module and its read map.
func selectionFor(t *testing.T, change func(t *testing.T, dir string)) *Selection {
	t.Helper()
	dir, base := fixtureRepo(t)
	change(t, dir)
	p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t), Format: FormatJSON})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// reasonsOf are the reasons of the parallel job partition named name.
func reasonsOf(t *testing.T, p *Selection, name string) []string {
	t.Helper()
	for _, e := range p.Features.ParallelJobPartitions {
		if e.Name == name {
			return e.Reasons
		}
	}
	t.Fatalf("parallel job partition %s is not selected: %v", name, partitionNames(p.Features))
	return nil
}

// Each change selects the parallel job partitions that place a changed
// feature file, every one when the features' test binary or a shipped
// binary links it or the features' test binary reads it, the runner-local
// capability profiles that run those or apply it, the images it builds,
// and FIPS when it is in a package that imports crypto. No other package's
// recorded reads select anything: Go's test cache reruns those.
func TestUnitSelectionSelectsWhatAChangeAffects(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		want   want
	}{
		"linked by the server binary": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/leaf/leaf.go") },
			every("tests build lint", image.TargetServer, image.TargetWorker),
		},
		"widely imported": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/base/base.go") },
			every("tests build lint", image.TargetServer, image.TargetWorker),
		},
		"test file only": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/mid/mid_test.go") },
			want{goJobs: "tests lint"},
		},
		"test helper": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/fixturetest/fixturetest.go") },
			want{goJobs: "tests build lint"},
		},
		"testdata": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/leaf/testdata/input.txt") },
			want{goJobs: "tests"},
		},
		"mapped non-Go file": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/data.json") },
			want{goJobs: "tests"},
		},
		"unread path": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/guide.md") },
			want{},
		},
		"diagram only": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/diagrams/flow.drawio.svg") },
			want{goJobs: "tests"},
		},
		"added under a directory another package walks": {
			func(t *testing.T, dir string) { write(t, dir, "docs/diagrams/new/sequence.drawio.svg", "<svg/>") },
			want{goJobs: "tests"},
		},
		"read by the features' test binary": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/journeys.json") },
			every("tests"),
		},
		"added under a directory the features' test binary walks": {
			func(t *testing.T, dir string) { write(t, dir, "docs/journeys/new.json", "{}\n") },
			every("tests"),
		},
		"added at the root": {
			func(t *testing.T, dir string) { write(t, dir, "NOTES.md", "notes\n") },
			every("tests"),
		},
		"deleted at the root": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
					t.Fatal(err)
				}
			},
			every("tests"),
		},
		"renamed at the root": {
			func(t *testing.T, dir string) { git(t, dir, "mv", "README.md", "README.txt") },
			every("tests"),
		},
		"moved from the root into a subdirectory": {
			func(t *testing.T, dir string) { git(t, dir, "mv", "README.md", "docs/README.md") },
			every("tests"),
		},
		"edited at the root": {
			func(t *testing.T, dir string) { edit(t, dir, "README.md") },
			want{},
		},
		"added below a subdirectory": {
			func(t *testing.T, dir string) { write(t, dir, "docs/notes.md", "notes\n") },
			want{},
		},
		"OS-suffixed file": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/osfile/osfile_windows.go") },
			want{goJobs: "tests build lint"},
		},
		"build-tagged file": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/osfile/osfile_fips.go") },
			want{goJobs: "tests build lint"},
		},
		"OS-suffixed test": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/osfile/osfile_windows_test.go") },
			want{goJobs: "tests lint"},
		},
		"native TestAcc package a step links": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/store/store.go") },
			every("tests build lint"),
		},
		"package that imports crypto": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/seal/seal.go") },
			want{fips: true, goJobs: "tests build lint"},
		},
		"test of a package that imports crypto": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/seal/seal_test.go") },
			want{fips: true, goJobs: "tests lint"},
		},
		"end-to-end only": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/e2e/e2e.go") },
			want{goJobs: "tests build lint"},
		},
		"linked by no feature run": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/lonely/lonely.go") },
			want{goJobs: "tests build lint"},
		},
		"feature file": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/stacks/create.feature") },
			want{partitions: []string{"terraform", "core"}, suites: []string{"local-machine/product-feature-acceptance"}, goJobs: "tests"},
		},
		"feature file of a capability profile tag group": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/kube/pods.feature") },
			want{suites: []string{"local-machine/kubernetes-worker-execution"}, goJobs: "tests"},
		},
		"feature file outside the runner": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/vcs/hosted_provider.feature") },
			want{goJobs: "tests"},
		},
		"new feature file": {
			func(t *testing.T, dir string) {
				write(t, dir, "test/acceptance/features/new/untagged.feature", "Feature: New\n\n  Scenario: new\n    Given it\n")
			},
			want{partitions: []string{"core"}, suites: []string{"local-machine/product-feature-acceptance"}, goJobs: "tests"},
		},
		"step package": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/steps/stacks/stacks.go") },
			every("tests build lint"),
		},
		"package a step links": {
			func(t *testing.T, dir string) { edit(t, dir, "pkg/sdk/sdk.go") },
			every("tests build lint"),
		},
		"harness": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/harness/harness.go") },
			every("tests build lint"),
		},
		"features' test binary": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/acceptance_test.go") },
			every("tests lint"),
		},
		"embedded file": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/web/static/app.css") },
			every("tests build", image.TargetServer, image.TargetWorker),
		},
		"runner-local root": {
			func(t *testing.T, dir string) { edit(t, dir, "test/terraform/local-docker-services/main.tf") },
			want{suites: []string{"local-machine/deployed-server-journeys", "local-machine/kubernetes-worker-execution", "local-machine/policy-workflows"}, goJobs: "lint"},
		},
		"outside root": {
			func(t *testing.T, dir string) { edit(t, dir, "test/terraform/hosted-vcs-providers/github/main.tf") },
			want{goJobs: "lint"},
		},
		"product deployment module": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/terraform/modules/aws/server-identity/main.tf") },
			want{goJobs: "lint"},
		},
		"runner image": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/runner-terraform/Dockerfile") },
			want{images: []string{image.RunnerPrefix + "terraform"}, generated: true},
		},
		"runner image notes": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/README.md") },
			want{},
		},
		"server image": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/infraweave-image/server.Dockerfile") },
			want{suites: []string{"local-machine/deployed-server-journeys"}, images: []string{image.TargetServer}},
		},
		"bake file": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/docker-bake.hcl") },
			want{suites: []string{"local-machine/deployed-server-journeys"}, images: allImages()},
		},
		"image tool": {
			func(t *testing.T, dir string) { write(t, dir, "internal/devtools/image/bake.go", "package image\n") },
			want{suites: []string{"local-machine/deployed-server-journeys"}, images: allImages(), goJobs: "tests build lint", generated: true},
		},
		"server binary": {
			func(t *testing.T, dir string) { edit(t, dir, "cmd/infraweave/main.go") },
			every("tests build lint", image.TargetServer, image.TargetWorker),
		},
		"deployed server's package": {
			func(t *testing.T, dir string) {
				write(t, dir, "internal/devtools/lab/deployedserver/deployedserver.go", "package deployedserver\n")
			},
			want{suites: []string{"local-machine/deployed-server-journeys"}, goJobs: "tests build lint"},
		},
		"local k3s cluster's package": {
			func(t *testing.T, dir string) {
				edit(t, dir, "internal/devtools/lab/localk3scluster/localk3scluster.go")
			},
			want{suites: []string{"local-machine/kubernetes-worker-execution"}, goJobs: "tests build lint"},
		},
		"local testcontainers' package": {
			func(t *testing.T, dir string) {
				edit(t, dir, "internal/devtools/lab/localtestcontainers/localtestcontainers.go")
			},
			want{partitions: []string{"terraform", "core"}, suites: []string{"local-machine/product-feature-acceptance"}, goJobs: "tests build lint"},
		},
		"deleted package file": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "internal", "osfile", "osfile_fips.go")); err != nil {
					t.Fatal(err)
				}
			},
			want{goJobs: "tests build lint"},
		},
		"nothing": {
			func(*testing.T, string) {},
			want{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, base := fixtureRepo(t)
			c.change(t, dir)
			p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t), Format: FormatJSON})
			if err != nil {
				t.Fatal(err)
			}
			c.want.check(t, p)
			if p.Maps == nil || *p.Maps != "0123456789abcdef0123456789abcdef01234567" || p.Base != base || p.Head != "worktree" {
				t.Errorf("maps %v, base %s, head %s", p.Maps, p.Base, p.Head)
			}
		})
	}
}

// The safe direction: the features run the binaries under cmd as
// subprocesses without linking them, so a package only such a binary
// links selects every parallel job partition. internal/mid is linked by
// cmd/infraweave through internal/top, and by neither the features' test
// binary nor a step package.
func TestUnitSelectionSelectsEveryParallelJobPartitionForAPackageAShippedBinaryLinks(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, "internal/mid/mid.go") })
	if got := partitionNames(p.Features); !slices.Equal(got, []string{"terraform", "core"}) {
		t.Fatalf("parallel job partitions = %v; want terraform and core", got)
	}
	const reason = "the shipped binary example.com/fixture/cmd/infraweave links example.com/fixture/internal/mid"
	for _, name := range []string{"terraform", "core"} {
		if got := reasonsOf(t, p, name); !slices.Equal(got, []string{reason}) {
			t.Errorf("%s reasons = %v; want [%s]", name, got, reason)
		}
	}
}

// The features' test binary links internal/base through steps/policies and
// internal/store: a step package's links count.
func TestUnitSelectionSelectsEveryParallelJobPartitionForAPackageTheFeaturesTestBinaryLinks(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, "internal/base/base.go") })
	if got := partitionNames(p.Features); !slices.Equal(got, []string{"terraform", "core"}) {
		t.Fatalf("parallel job partitions = %v; want terraform and core", got)
	}
	for _, name := range []string{"terraform", "core"} {
		if got := reasonsOf(t, p, name); !slices.Contains(got, "the features' test binary links example.com/fixture/internal/base") {
			t.Errorf("%s reasons = %v", name, got)
		}
	}
}

// docs/journeys.json is in the read map's entry for test/acceptance.
func TestUnitSelectionSelectsEveryParallelJobPartitionForAFileTheFeaturesTestBinaryRead(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, "docs/journeys.json") })
	if got := partitionNames(p.Features); !slices.Equal(got, []string{"terraform", "core"}) {
		t.Fatalf("parallel job partitions = %v; want terraform and core", got)
	}
	const reason = "the features' test binary reads docs/journeys.json (recorded)"
	for _, name := range []string{"terraform", "core"} {
		if got := reasonsOf(t, p, name); !slices.Equal(got, []string{reason}) {
			t.Errorf("%s reasons = %v; want [%s]", name, got, reason)
		}
	}
}

// A changed feature file selects only the parallel job partitions that
// place one of its gherkin feature scenarios: check.feature's one is tagged
// @postgres, create.feature has one in each.
func TestUnitSelectionSelectsTheParallelJobPartitionsOfAChangedFeatureFile(t *testing.T) {
	t.Parallel()
	for file, partitions := range map[string][]string{
		"test/acceptance/features/policies/check.feature": {"core"},
		"test/acceptance/features/stacks/create.feature":  {"terraform", "core"},
	} {
		p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, file) })
		if got := partitionNames(p.Features); !slices.Equal(got, partitions) {
			t.Errorf("%s selects %v; want %v", file, got, partitions)
			continue
		}
		for _, name := range partitions {
			if got := reasonsOf(t, p, name); !slices.Equal(got, []string{"changed " + file + ", which places a gherkin feature scenario here"}) {
				t.Errorf("%s: %s reasons = %v", file, name, got)
			}
		}
	}
}

// internal/lonely is linked by neither the features' test binary nor a
// binary under cmd, so no gherkin feature scenario runs it.
func TestUnitSelectionSelectsNoParallelJobPartitionForAPackageNoFeatureRunLinks(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, "internal/lonely/lonely.go") })
	if len(p.Features.ParallelJobPartitions) != 0 {
		t.Fatalf("parallel job partitions = %v; want none", partitionNames(p.Features))
	}
	const reason = "no changed path is a feature file of a pull-request parallel job partition, " +
		"or in, linked or read by the features' test binary or linked by a binary under cmd"
	if p.Features.Reason != reason {
		t.Errorf("reason = %q; want %q", p.Features.Reason, reason)
	}
}

// The capability profiles that run gherkin feature scenarios against a
// deployment run the same binaries, so a package a shipped binary links
// selects them too.
func TestUnitSelectionSelectsAGherkinCapabilityProfileForAPackageAShippedBinaryLinks(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, "internal/mid/mid.go") })
	const reason = "the shipped binary example.com/fixture/cmd/infraweave links example.com/fixture/internal/mid"
	for _, id := range []string{"local-machine/policy-workflows", "local-machine/kubernetes-worker-execution"} {
		i := slices.IndexFunc(p.CapabilityProfiles.Entries, func(e Entry) bool { return e.Name == id })
		if i < 0 {
			t.Errorf("%s is not selected: %v", id, names(p.CapabilityProfiles.Entries))
			continue
		}
		if r := p.CapabilityProfiles.Entries[i].Reasons; !slices.Contains(r, reason) {
			t.Errorf("%s reasons = %v; want %q among them", id, r, reason)
		}
	}
}

// A read map without an entry for the features' test binary selects
// nothing through reads, and the import graph still selects every
// parallel job partition.
func TestUnitSelectionAbsencesFromTheReadMap(t *testing.T) {
	t.Parallel()
	const commit = "0123456789abcdef0123456789abcdef01234567"
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		want   want
	}{
		"a file the recorded run read":     {func(t *testing.T, dir string) { edit(t, dir, "docs/journeys.json") }, want{}},
		"a package a shipped binary links": {func(t *testing.T, dir string) { edit(t, dir, "internal/mid/mid.go") }, every("tests build lint", image.TargetServer, image.TargetWorker)},
	} {
		t.Run(name, func(t *testing.T) {
			dir, base := fixtureRepo(t)
			c.change(t, dir)
			maps := t.TempDir()
			write(t, maps, "reads.json", `{"schema":4,"commit":"`+commit+`","reads":{}}`)
			p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: maps, Format: FormatJSON})
			if err != nil {
				t.Fatal(err)
			}
			c.want.check(t, p)
		})
	}
}

// Each run-everything rule selects everything, names itself, fills every
// section and selects FIPS; none fails the command.
func TestUnitSelectionEverythingRules(t *testing.T) {
	t.Parallel()
	maps := func(t *testing.T, reads string) string {
		t.Helper()
		dir := t.TempDir()
		if reads != "" {
			write(t, dir, "reads.json", reads)
		}
		return dir
	}
	const commit = "0123456789abcdef0123456789abcdef01234567"
	reads := `{"schema":4,"commit":"` + commit + `","reads":{}}`
	type setup func(t *testing.T, dir, base string) Settings
	// pathCase changes name and leaves the module listable, so every
	// section still fills.
	pathCase := func(name string) setup {
		return func(t *testing.T, dir, base string) Settings {
			if strings.HasPrefix(name, ".github/") {
				edit(t, dir, name)
				return Settings{Base: base, Maps: fixtureMaps(t)}
			}
			content := "changed\n"
			switch {
			case name == "go.mod":
				content = "module example.com/fixture\n\ngo 1.22\n\n// changed\n"
			case name == "go.sum":
				content = ""
			case strings.HasSuffix(name, ".go"):
				content = "package " + filepath.Base(filepath.Dir(name)) + "\n"
			}
			write(t, dir, name, content)
			return Settings{Base: base, Maps: fixtureMaps(t)}
		}
	}
	cases := map[string]struct {
		rule  string
		setup setup
	}{
		"missing read map": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, "")}
		}},
		"read map of the schema without sources": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, strings.Replace(reads, `"schema":4`, `"schema":3`, 1))}
		}},
		"undecodable read map": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, `{"schema":4,`)}
		}},
		"no maps to fetch": {RuleMaps, func(_ *testing.T, _, base string) Settings { return Settings{Base: base} }},
		"unresolvable base": {RuleBase, func(t *testing.T, _, _ string) Settings {
			return Settings{Base: "no-such-revision", Maps: fixtureMaps(t)}
		}},
		"no mainline": {RuleBase, func(t *testing.T, _, _ string) Settings { return Settings{Maps: fixtureMaps(t)} }},
		"head not checked out": {RuleHead, func(t *testing.T, dir, base string) Settings {
			write(t, dir, "docs/guide.md", "next\n")
			git(t, dir, "commit", "-q", "-am", "next")
			git(t, dir, "checkout", "-q", base)
			return Settings{Base: base, Head: "main", Maps: fixtureMaps(t)}
		}},
		"unresolvable head": {RuleHead, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Head: "no-such-head", Maps: fixtureMaps(t)}
		}},
		"package error": {RuleGoList, func(t *testing.T, dir, base string) Settings {
			write(t, dir, "internal/broken/broken.go", "package broken\n\nimport _ \"example.com/fixture/internal/missing\"\n")
			return Settings{Base: base, Maps: fixtureMaps(t)}
		}},
		"unparsable feature": {RuleFeatures, func(t *testing.T, dir, base string) Settings {
			write(t, dir, "test/acceptance/features/bad.feature", "not gherkin\n")
			return Settings{Base: base, Maps: fixtureMaps(t)}
		}},
		"unplaced gherkin feature scenario": {RuleFeatures, func(t *testing.T, dir, base string) Settings {
			write(t, dir, "test/acceptance/features/bad.feature", "@nowhere\nFeature: Bad\n  Scenario: x\n    Given y\n")
			return Settings{Base: base, Maps: fixtureMaps(t)}
		}},
		"path .github/workflows/gate.yml deleted": {RulePath, func(t *testing.T, dir, base string) Settings {
			if err := os.Remove(filepath.Join(dir, ".github", "workflows", "gate.yml")); err != nil {
				t.Fatal(err)
			}
			return Settings{Base: base, Maps: fixtureMaps(t)}
		}},
		"path .github/workflows/other.yml unparsable": {RulePath, func(t *testing.T, dir, base string) Settings {
			write(t, dir, ".github/workflows/other.yml", "jobs: [\n")
			return Settings{Base: base, Maps: fixtureMaps(t)}
		}},
	}
	for _, f := range []string{
		"go.mod", "go.sum", "Makefile", ".testcoverage.yml", "internal/devtools/lab/testselection/selection.go",
		".github/workflows/gate.yml", ".github/actions/used/action.yml", ".github/actions/nested/action.yml",
	} {
		cases["path "+f] = struct {
			rule  string
			setup setup
		}{RulePath, pathCase(f)}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, base := fixtureRepo(t)
			p, err := selector(t, dir).Selection(context.Background(), c.setup(t, dir, base))
			if err != nil {
				t.Fatal(err)
			}
			if p.Everything == nil || p.Everything.Rule != c.rule || p.Everything.Detail == "" {
				t.Fatalf("everything = %+v; want rule %s", p.Everything, c.rule)
			}
			if got := names(
				p.CapabilityProfiles.Entries,
			); !slices.Equal(
				got,
				[]string{
					"local-machine/deployed-server-journeys",
					"local-machine/kubernetes-worker-execution",
					"local-machine/policy-workflows",
					"local-machine/product-feature-acceptance",
				},
			) {
				t.Errorf("capability profiles %v; want every runner-local capability profile", got)
			}
			if got := names(p.Images.Entries); !slices.Equal(got, allImages()) {
				t.Errorf("images %v", got)
			}
			for name, v := range map[string]Verdict{
				"fips": p.FIPS, GoTests: p.Go.Tests.Verdict(), GoBuild: p.Go.Build, GoLint: p.Go.Lint,
				checkPrefix + CheckWorkflows: p.Checks.Workflows, checkPrefix + CheckReference: p.Checks.Reference,
				checkPrefix + CheckGenerated: p.Checks.Generated,
			} {
				if !v.Selected || !slices.Equal(v.Reasons, []string{"everything: " + c.rule}) || v.Reason != "" {
					t.Errorf("%s %+v", name, v)
				}
			}
			if got := partitionNames(p.Features); !slices.Equal(got, []string{"terraform", "core"}) {
				t.Errorf("parallel job partitions %v; want every one", got)
			}
			for _, e := range slices.Concat(p.Features.ParallelJobPartitions, p.CapabilityProfiles.Entries, p.Images.Entries) {
				if !slices.Equal(e.Reasons, []string{"everything: " + c.rule}) {
					t.Errorf("%s reasons %v", e.Name, e.Reasons)
				}
			}
		})
	}
}

// The default base is the merge-base of HEAD and origin/main, and --head
// names the checked-out commit.
func TestUnitSelectionDefaultBaseAndHead(t *testing.T) {
	t.Parallel()
	dir, base := fixtureRepo(t)
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	edit(t, dir, "internal/top/top.go")
	git(t, dir, "commit", "-q", "-am", "top")
	head := git(t, dir, "rev-parse", "HEAD")
	edit(t, dir, "internal/leaf/leaf.go")
	p, err := selector(t, dir).Selection(context.Background(), Settings{Head: head, Maps: fixtureMaps(t)})
	if err != nil {
		t.Fatal(err)
	}
	every("tests build lint", image.TargetServer, image.TargetWorker).check(t, p)
	if p.Base != base || p.Head != head {
		t.Errorf("base %s head %s; want %s %s", p.Base, p.Head, base, head)
	}
}

func TestUnitSelectionOutsideARepository(t *testing.T) {
	t.Parallel()
	if _, err := selector(t, t.TempDir()).Selection(context.Background(), Settings{}); err == nil {
		t.Error("a test selection outside a repository did not fail")
	}
	pl := selector(t, ".")
	pl.Catalog = func() (*suiteCatalog, error) { return nil, os.ErrNotExist }
	if _, err := pl.Selection(context.Background(), Settings{}); err == nil {
		t.Error("unreadable capability profile files did not fail the test selection")
	}
}

func TestUnitSelectionJSONAndText(t *testing.T) {
	t.Parallel()
	dir, base := fixtureRepo(t)
	edit(t, dir, "internal/store/store.go")
	p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t)})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := p.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"schema", "base", "head", "maps", "class", "releasePullRequest", "everything", "features", "capabilityProfiles", "images", "runnerImages", "fips", "go", "checks", "records",
	} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("the JSON test selection lacks %s:\n%s", key, buf.String())
		}
	}
	if decoded["everything"] != nil || decoded["schema"] != float64(Schema) {
		t.Errorf("everything %v schema %v", decoded["everything"], decoded["schema"])
	}
	buf.Reset()
	if err := p.WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"everything: no\n",
		"parallel job partitions:\n  terraform\n    - the features' test binary links example.com/fixture/internal/store\n  core\n",
		"images:\n  nothing selected: no changed path is an image's Dockerfile or in its build context, deploy/docker-bake.hcl, " +
			"a runner image's contract, tests, versions.json beyond or without advancing its revision or another path the runner image recipe hashes, the worker's chart or deploy/images/images.lock.json, " +
			"or a source of cmd/infraweave, tools/infraweave-image or a package they link\n",
		"\nfips: not selected: no changed path is in a package that imports a crypto/... or golang.org/x/crypto/... package\n",
		"everything: no\nclass: none\nrelease pull request: false\n",
		"\ngo:\n  tests: selected\n    - changed internal/store/store.go in package example.com/fixture/internal/store\n    mode all: ./... on linux, darwin, windows; go-acceptance-packages true\n",
		"\nrecords: coverage true, reads true\n",
		"\nchecks:\n  workflows: not selected: no changed path is under .github/workflows or .github/actions\n",
		"  reference: not selected: no changed path is under api, docs/data, docs/research/reference, internal/access/api or the tool tools/specref, or in a package it links\n",
		"  generated: not selected: no changed path is under api, docs/data,",
	} {
		if !strings.Contains(buf.String(), line) {
			t.Errorf("the text test selection lacks %q:\n%s", line, buf.String())
		}
	}
	empty, err := choose(input{
		base: "b", head: "worktree", catalog: mustCatalog(t), root: filepath.Join("testdata", "module"),
		mapsErr: &Everything{Rule: RuleMaps, Detail: "missing"},
	})
	if err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := empty.WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"maps: none\n", "everything: maps (missing)\n", "\nfips: selected\n  - everything: maps\n",
		"  lint: selected\n    - everything: maps\n",
		"\nchecks:\n  workflows: selected\n    - everything: maps\n  reference: selected\n    - everything: maps\n  generated: selected\n    - everything: maps\n",
		"parallel job partitions:\n  terraform\n    - everything: maps\n  core\n    - everything: maps\n",
	} {
		if !strings.Contains(buf.String(), line) {
			t.Errorf("the everything test selection lacks %q:\n%s", line, buf.String())
		}
	}
	if err := p.WriteJSON(failing{}); err == nil {
		t.Error("a failed write passed")
	}
	if err := p.WriteText(failing{}); err == nil {
		t.Error("a failed write passed")
	}
}

func mustCatalog(t *testing.T) *suiteCatalog {
	t.Helper()
	c, err := catalog(t)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, os.ErrClosed }

// Read decodes what WriteJSON wrote, and refuses another schema, a file
// that is no JSON and a missing file.
func TestUnitSelectionRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	p, err := Read(write("ok.json", `{"schema":8,"base":"b","head":"h","capabilityProfiles":{"entries":[{"name":"x","reasons":["r"]}]},"fips":{"selected":true,"reasons":["r"]}}`))
	if err != nil || p.Base != "b" || len(p.CapabilityProfiles.Entries) != 1 || !p.FIPS.Selected {
		t.Errorf("Read = %+v, %v", p, err)
	}
	for _, f := range []string{write("bad.json", "{"), filepath.Join(dir, "missing.json")} {
		if _, err := Read(f); !errors.Is(err, ErrRead) {
			t.Errorf("Read(%s) = %v", f, err)
		}
	}
}

// Read refuses a test selection of another schema rather than read the sections it
// keys otherwise as empty.
func TestUnitReadRefusesAnotherSchema(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"schema 1":  `{"schema":1,"base":"b","head":"h","features":{"partitions":[]},"suites":{"entries":[]}}`,
		"schema 2":  `{"schema":2,"base":"b","head":"h","features":{"parallelJobPartitions":[{"name":"core","entries":[]}]}}`,
		"schema 3":  `{"schema":3,"base":"b","head":"h","maps":"m"}`,
		"schema 4":  `{"schema":4,"base":"b","head":"h","maps":"m","go":{"tests":{"selected":false,"reasons":[]}}}`,
		"schema 5":  `{"schema":5,"base":"b","head":"h","maps":"m","checks":{"workflows":{"selected":false,"reasons":[]}}}`,
		"schema 6":  `{"schema":6,"base":"b","head":"h","maps":"m","go":{"tests":{"selected":true,"reasons":["r"]}}}`,
		"schema 7":  `{"schema":7,"base":"b","head":"h","maps":"m","go":{"workers":{"selected":true,"reasons":["r"]}}}`,
		"no schema": `{"base":"b"}`,
	} {
		f := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(f); !errors.Is(err, ErrRead) || !strings.Contains(fmt.Sprint(err), "want 8") {
			t.Errorf("Read(%s) = %v; want ErrRead naming schema 8", name, err)
		}
	}
}

// A workflow other than the gate workflow selects the workflow lint, and
// the Go tests through internal/docscheck, whose recorded reads walk
// .github/workflows; nothing it changes runs in a parallel job partition,
// a capability profile, an image, a FIPS shard or the Go lint.
func TestUnitSelectionSelectsTheWorkflowLintForAnotherWorkflow(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		file   string
		change func(t *testing.T, dir string)
	}{
		"edited": {".github/workflows/other.yml", func(t *testing.T, dir string) { edit(t, dir, ".github/workflows/other.yml") }},
		"deleted": {".github/workflows/other.yml", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, ".github", "workflows", "other.yml")); err != nil {
				t.Fatal(err)
			}
		}},
		"added": {".github/workflows/new.yml", func(t *testing.T, dir string) {
			write(t, dir, ".github/workflows/new.yml", "on: workflow_dispatch\njobs:\n  new:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo new\n")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			p := selectionFor(t, c.change)
			want{workflows: true, goJobs: "tests"}.check(t, p)
			if got, want := p.Go.Tests.Reasons, []string{"package example.com/fixture/internal/docscheck reads " + c.file + " (recorded)"}; !slices.Equal(got, want) {
				t.Errorf("go tests reasons = %v; want %v", got, want)
			}
			if got, want := p.Checks.Workflows.Reasons, []string{"changed " + c.file}; !slices.Equal(got, want) {
				t.Errorf("workflow lint reasons = %v; want %v", got, want)
			}
			var b bytes.Buffer
			if err := p.Explain(&b, "check:workflows"); err != nil || b.String() != "check workflows\n  changed "+c.file+"\n" {
				t.Errorf("--explain check:workflows (%v):\n%s", err, b.String())
			}
		})
	}
}

// An action no workflow of the gate uses selects the workflow lint alone:
// no recorded read holds .github/actions.
func TestUnitSelectionSelectsTheWorkflowLintForAnUnusedAction(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, ".github/actions/unused/action.yml") })
	want{workflows: true}.check(t, p)
	var b bytes.Buffer
	if err := p.Explain(&b, "check:workflows"); err != nil || !strings.Contains(b.String(), "changed .github/actions/unused/action.yml") {
		t.Errorf("--explain check:workflows (%v):\n%s", err, b.String())
	}
	b.Reset()
	if err := (&Selection{causes: map[string][]cause{}}).Explain(&b, "check:workflows"); err != nil || b.String() != "check:workflows: not selected\n" {
		t.Errorf("--explain of an unselected check (%v):\n%s", err, b.String())
	}
}

// The linter configuration is the Go lint's input alone.
func TestUnitSelectionLintsForTheLinterConfiguration(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, ".golangci.yml") })
	want{goJobs: "lint"}.check(t, p)
	if got, want := p.Go.Lint.Reasons, []string{"changed .golangci.yml"}; !slices.Equal(got, want) {
		t.Errorf("go lint reasons = %v; want %v", got, want)
	}
}

// tools/infraweave-lab is a shim over internal/devtools/lab, and selects
// as any other package does.
func TestUnitSelectionTreatsTheToolShimAsAnyPackage(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) {
		write(t, dir, "tools/infraweave-lab/main.go", "package main\n\nfunc main() {}\n")
	})
	want{goJobs: "tests build lint"}.check(t, p)
}

// A capability profile file selects the runner-local capability profile it
// defines, and every parallel job partition when that capability profile
// runs them; a hosting environment's settings file selects each runner-local
// capability profile of its directory. The catalogue's package embeds the
// files, and its tests and build read them: no package that links it is
// treated as changed.
func TestUnitSelectionSelectsTheCapabilityProfileWhoseFileChanged(t *testing.T) {
	t.Parallel()
	const dir = "test/lab/hosting-environments/"
	for name, c := range map[string]struct {
		change  func(t *testing.T, root string)
		want    want
		reasons map[string][]string
	}{
		"a capability profile file": {
			func(t *testing.T, root string) { edit(t, root, dir+"local-machine/policy-workflows.yaml") },
			want{suites: []string{"local-machine/policy-workflows"}, goJobs: "tests build"},
			map[string][]string{"local-machine/policy-workflows": {"changed " + dir + "local-machine/policy-workflows.yaml"}},
		},
		"the file of the capability profile the parallel job partitions run": {
			func(t *testing.T, root string) { edit(t, root, dir+"local-machine/product-feature-acceptance.yaml") },
			want{partitions: []string{"terraform", "core"}, suites: []string{"local-machine/product-feature-acceptance"}, goJobs: "tests build"},
			map[string][]string{
				"terraform": {"capability profile local-machine/product-feature-acceptance runs it, and changed " + dir + "local-machine/product-feature-acceptance.yaml"},
			},
		},
		"a capability profile file of a cloud hosting environment": {
			func(t *testing.T, root string) { edit(t, root, dir+"aws/cross-cloud-workers.yaml") },
			want{goJobs: "tests build"},
			nil,
		},
		"a capability profile file outside the runner": {
			func(t *testing.T, root string) {
				write(t, root, dir+"local-machine/vcs-provider-integration.yaml", "# fixture\n")
			},
			want{goJobs: "tests build"},
			nil,
		},
		"a hosting environment's settings": {
			func(t *testing.T, root string) { write(t, root, dir+"local-machine/environment.yaml", "# fixture\n") },
			want{partitions: []string{"terraform", "core"}, suites: gherkinProfiles, goJobs: "tests build"},
			map[string][]string{
				"local-machine/policy-workflows": {"changed " + dir + "local-machine/environment.yaml, the settings of its hosting environment"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := selectionFor(t, c.change)
			c.want.check(t, p)
			entries := slices.Concat(p.Features.ParallelJobPartitions, p.CapabilityProfiles.Entries)
			for entry, want := range c.reasons {
				i := slices.IndexFunc(entries, func(e Entry) bool { return e.Name == entry })
				if i < 0 {
					t.Errorf("%s is not selected", entry)
					continue
				}
				if !slices.Equal(entries[i].Reasons, want) {
					t.Errorf("%s reasons = %v; want %v", entry, entries[i].Reasons, want)
				}
			}
		})
	}
}

// The placement file decides which job runs each gherkin feature scenario,
// so it selects every pull-request parallel job partition, and every
// runner-local capability profile that runs gherkin feature scenarios.
func TestUnitSelectionSelectsEveryParallelJobPartitionWhenPlacementChanges(t *testing.T) {
	t.Parallel()
	const file = "test/lab/hosting-environments/gherkin-placement.yaml"
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, file) })
	want{partitions: []string{"terraform", "core"}, suites: gherkinProfiles, goJobs: "tests build"}.check(t, p)
	for _, name := range []string{"terraform", "core"} {
		if got, want := reasonsOf(t, p, name), []string{"changed " + file + ", which places gherkin feature scenarios in jobs"}; !slices.Equal(got, want) {
			t.Errorf("%s reasons = %v; want %v", name, got, want)
		}
	}
	i := slices.IndexFunc(p.CapabilityProfiles.Entries, func(e Entry) bool { return e.Name == "local-machine/kubernetes-worker-execution" })
	if i < 0 || !slices.Equal(p.CapabilityProfiles.Entries[i].Reasons, []string{"changed " + file + ", which places the gherkin feature scenarios it runs"}) {
		t.Errorf("capability profiles = %+v", p.CapabilityProfiles.Entries)
	}
}
