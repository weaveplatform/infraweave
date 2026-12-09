package plan

import (
	"archive/zip"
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

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// want is what a change selects: features as partition:path, and whether
// the FIPS shards run.
type want struct {
	features, suites, images []string
	fips                     bool
	// goJobs are the Go jobs selected, space separated, in GoJobs' order.
	goJobs string
}

func (w want) check(t *testing.T, p *Plan) {
	t.Helper()
	if p.Everything != nil {
		t.Fatalf("everything: %+v", p.Everything)
	}
	for _, c := range []struct {
		section   string
		got, want []string
	}{
		{"features", featureNames(p.Features), w.features},
		{"suites", names(p.CapabilityProfiles.Entries), w.suites},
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
	for _, s := range []Section{p.CapabilityProfiles, p.Images} {
		if (len(s.Entries) == 0) != (s.Reason != "") {
			t.Errorf("a section has %d entries and reason %q", len(s.Entries), s.Reason)
		}
	}
	if (len(p.Features.ParallelJobPartitions) == 0) != (p.Features.Reason != "") {
		t.Errorf("features have %d partitions and reason %q", len(p.Features.ParallelJobPartitions), p.Features.Reason)
	}
	var jobs []string
	for _, name := range GoJobs {
		v := p.Go.Job(name)
		if v.Selected {
			jobs = append(jobs, name)
		}
		if v.Selected != (len(v.Reasons) > 0) || v.Selected == (v.Reason != "") {
			t.Errorf("go %s = %+v", name, *v)
		}
	}
	if got := strings.Join(jobs, " "); got != w.goJobs {
		t.Errorf("go jobs = %q; want %q", got, w.goJobs)
	}
}

// Each change selects exactly the features that cover or use it, every
// feature when the features' test binary links or reads it, the
// runner-local suites that run those features or apply it, the images it
// builds, and FIPS when it is in a package that imports crypto. No other
// package's recorded reads select anything: Go's test cache reruns those.
func TestUnitPlanSelectsWhatAChangeAffects(t *testing.T) {
	core := func(f string) string { return "core:features/" + f + ".feature" }
	every := func(goJobs string) want {
		return want{
			features: []string{"terraform:features/stacks/create.feature", core("policies/check"), core("stacks/create")},
			suites:   []string{"local-machine/kubernetes-worker-execution", "local-machine/policy-workflows", "local-machine/product-feature-acceptance"},
			goJobs:   goJobs,
		}
	}
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		want   want
	}{
		"leaf": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/leaf/leaf.go") },
			want{suites: []string{"local-machine/deployed-server-journeys"}, images: []string{ServerImage}, goJobs: "tests build lint workers"},
		},
		"widely imported": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/base/base.go") },
			want{features: []string{core("policies/check")}, suites: []string{"local-machine/deployed-server-journeys", "local-machine/policy-workflows", "local-machine/product-feature-acceptance"}, images: []string{ServerImage}, goJobs: "tests build lint workers"},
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
		"below a path a confirmed miss joined": {
			func(t *testing.T, dir string) { write(t, dir, "docs/runbooks/restore.md", "steps\n") },
			want{features: []string{"terraform:features/stacks/create.feature", core("stacks/create")}, suites: []string{"local-machine/product-feature-acceptance"}},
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
			func(t *testing.T, dir string) { edit(t, dir, "docs/scenarios.json") },
			every("tests"),
		},
		"added under a directory the features' test binary walks": {
			func(t *testing.T, dir string) { write(t, dir, "docs/scenarios/new.json", "{}\n") },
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
		"native TestAcc package": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/store/store.go") },
			want{features: []string{core("policies/check")}, suites: []string{"local-machine/policy-workflows", "local-machine/product-feature-acceptance"}, goJobs: "tests build lint"},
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
		"covered by a lab feature only": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/lonely/lonely.go") },
			want{goJobs: "tests build lint"},
		},
		"feature file": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/stacks/create.feature") },
			want{features: []string{"terraform:features/stacks/create.feature", core("stacks/create")}, suites: []string{"local-machine/product-feature-acceptance"}, goJobs: "tests"},
		},
		"lab feature": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/kube/pods.feature") },
			want{suites: []string{"local-machine/kubernetes-worker-execution"}, goJobs: "tests"},
		},
		"outside feature": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/vcs/lab.feature") },
			want{goJobs: "tests"},
		},
		"unmapped feature": {
			func(t *testing.T, dir string) {
				write(t, dir, "test/acceptance/features/new/unmapped.feature", "Feature: New\n\n  Scenario: new\n    Given it\n")
			},
			want{features: []string{core("new/unmapped")}, suites: []string{"local-machine/product-feature-acceptance"}, goJobs: "tests"},
		},
		"step package": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/steps/stacks/stacks.go") },
			want{features: []string{"terraform:features/stacks/create.feature", core("stacks/create")}, suites: []string{"local-machine/kubernetes-worker-execution", "local-machine/product-feature-acceptance"}, goJobs: "tests build lint"},
		},
		"package a step links": {
			func(t *testing.T, dir string) { edit(t, dir, "pkg/sdk/sdk.go") },
			want{features: []string{"terraform:features/stacks/create.feature", core("stacks/create")}, suites: []string{"local-machine/kubernetes-worker-execution", "local-machine/product-feature-acceptance"}, goJobs: "tests build lint"},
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
			want{suites: []string{"local-machine/deployed-server-journeys", "local-machine/kubernetes-worker-execution"}, images: []string{ServerImage}, goJobs: "tests build workers"},
		},
		"runner-local root": {
			func(t *testing.T, dir string) { edit(t, dir, "test/terraform/local-docker-services/main.tf") },
			want{suites: []string{"local-machine/deployed-server-journeys", "local-machine/kubernetes-worker-execution", "local-machine/policy-workflows"}, goJobs: "lint"},
		},
		"outside root": {
			func(t *testing.T, dir string) { edit(t, dir, "test/terraform/hosted-vcs-providers/github/main.tf") },
			want{goJobs: "lint"},
		},
		"runner image": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/runner-terraform/Dockerfile") },
			want{images: []string{RunnerImages}},
		},
		"runner image notes": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/README.md") },
			want{},
		},
		"server image": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/infraweave-image/server.Dockerfile") },
			want{suites: []string{"local-machine/deployed-server-journeys"}, images: []string{ServerImage}, goJobs: "workers"},
		},
		"bake file": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/docker-bake.hcl", "target \"server\" {}\n") },
			want{suites: []string{"local-machine/deployed-server-journeys"}, images: []string{ServerImage}, goJobs: "workers"},
		},
		"image tool": {
			func(t *testing.T, dir string) { write(t, dir, "internal/devtools/image/bake.go", "package image\n") },
			want{suites: []string{"local-machine/deployed-server-journeys"}, images: []string{ServerImage}, goJobs: "tests build lint workers"},
		},
		"server binary": {
			func(t *testing.T, dir string) { edit(t, dir, "cmd/infraweave/main.go") },
			want{suites: []string{"local-machine/deployed-server-journeys", "local-machine/kubernetes-worker-execution"}, images: []string{ServerImage}, goJobs: "tests build lint workers"},
		},
		"deployed server's package": {
			func(t *testing.T, dir string) {
				write(t, dir, "internal/devtools/lab/deployedserver/deployedserver.go", "package deployedserver\n")
			},
			want{suites: []string{"local-machine/deployed-server-journeys"}, goJobs: "tests build lint"},
		},
		"deployed suite's platform package": {
			func(t *testing.T, dir string) {
				edit(t, dir, "internal/devtools/lab/localk3scluster/localk3scluster.go")
			},
			want{suites: []string{"local-machine/kubernetes-worker-execution"}, goJobs: "tests build lint"},
		},
		"containers platform package": {
			func(t *testing.T, dir string) {
				edit(t, dir, "internal/devtools/lab/localtestcontainers/localtestcontainers.go")
			},
			want{
				features: []string{"terraform:features/stacks/create.feature", core("policies/check"), core("stacks/create")},
				suites:   []string{"local-machine/policy-workflows", "local-machine/product-feature-acceptance"},
				goJobs:   "tests build lint",
			},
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
			p, err := planner(t, dir).Plan(context.Background(), Settings{Base: base, Maps: fixtureMaps(t), Format: FormatJSON})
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

// A suite that records its own entry is selected while the map has none,
// and a feature whose scenarios all run in labs is not: no pull request
// partition's run records it, so its absence says nothing.
func TestUnitPlanAbsencesFromTheMap(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	for name, c := range map[string]struct {
		features string
		suites   []string
	}{
		"no suite entries": {
			`"features/stacks/create.feature":{"packages":["example.com/fixture/internal/top"],"steps":[]},` +
				`"features/policies/check.feature":{"packages":["example.com/fixture/internal/store"],"steps":[]}}}`,
			[]string{"local-machine/deployed-server-journeys", "local-machine/kubernetes-worker-execution", "local-machine/policy-workflows"},
		},
		"no lab feature entries": {
			`"features/stacks/create.feature":{"packages":["example.com/fixture/internal/top"],"steps":[]},` +
				`"features/policies/check.feature":{"packages":["example.com/fixture/internal/store"],"steps":[]}},` +
				`"capabilityProfiles":{"local-machine/deployed-server-journeys":{"packages":["example.com/fixture/cmd/infraweave"]},"local-machine/kubernetes-worker-execution":{"packages":["example.com/fixture/internal/web"]},"local-machine/policy-workflows":{"packages":["example.com/fixture/internal/store"]}}}`,
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, base := fixtureRepo(t)
			maps := t.TempDir()
			write(t, maps, "reads.json", `{"schema":2,"commit":"`+commit+`","reads":{}}`)
			write(t, maps, "features.json", `{"schema":2,"commit":"`+commit+`","features":{`+c.features)
			p, err := planner(t, dir).Plan(context.Background(), Settings{Base: base, Maps: maps, Format: FormatJSON})
			if err != nil {
				t.Fatal(err)
			}
			want{suites: c.suites}.check(t, p)
			for _, e := range p.CapabilityProfiles.Entries {
				if !slices.Equal(e.Reasons, []string{"absent from the suite map recorded at " + commit}) {
					t.Errorf("suite %s reasons %v", e.Name, e.Reasons)
				}
			}
		})
	}
}

// Mapped names the features a pull request partition's run records and
// the suites that record their own entry: not the lab features, nor the
// suites on containers or outside the runner.
func TestUnitMappedNamesWhatTheMapMustHold(t *testing.T) {
	dir, _ := fixtureRepo(t)
	c, err := catalog(t)
	if err != nil {
		t.Fatal(err)
	}
	features, suites, err := Mapped(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(features)
	if !slices.Equal(features, []string{"features/policies/check.feature", "features/stacks/create.feature"}) ||
		!slices.Equal(suites, []string{"local-machine/deployed-server-journeys", "local-machine/kubernetes-worker-execution", "local-machine/policy-workflows"}) {
		t.Errorf("Mapped = %v, %v", features, suites)
	}
	write(t, dir, "test/acceptance/features/broken.feature", "not gherkin\n")
	if _, _, err := Mapped(dir, c); err == nil {
		t.Error("Mapped read an unparsable feature")
	}
}

// Each run-everything rule selects everything, names itself, fills every
// section and selects FIPS; none fails the command.
func TestUnitPlanEverythingRules(t *testing.T) {
	maps := func(t *testing.T, reads, features string) string {
		t.Helper()
		dir := t.TempDir()
		for name, content := range map[string]string{"reads.json": reads, "features.json": features} {
			if content != "" {
				write(t, dir, name, content)
			}
		}
		return dir
	}
	const commit = "0123456789abcdef0123456789abcdef01234567"
	features := `{"schema":2,"commit":"` + commit + `","features":{}}`
	reads := `{"schema":2,"commit":"` + commit + `","reads":{}}`
	type setup func(t *testing.T, dir, base string) Settings
	// pathCase changes name and leaves the module listable, so every
	// section still fills.
	pathCase := func(name string) setup {
		return func(t *testing.T, dir, base string) Settings {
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
		"missing maps": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, reads, "")}
		}},
		"foreign schema": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, strings.Replace(reads, `"schema":2`, `"schema":1`, 1), features)}
		}},
		"maps of the schema before capability profiles": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, `{"schema":1,"commit":"`+commit+`","reads":{}}`,
				`{"schema":1,"commit":"`+commit+`","features":{},"suites":{"local-machine/policy-workflows":{"packages":["p"]}}}`)}
		}},
		"undecodable maps": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, reads, `{"schema":2,`)}
		}},
		"maps of two commits": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, reads, strings.Replace(features, commit, strings.Repeat("f", 40), 1))}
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
		"unplaced scenario": {RuleFeatures, func(t *testing.T, dir, base string) Settings {
			write(t, dir, "test/acceptance/features/bad.feature", "@nowhere\nFeature: Bad\n  Scenario: x\n    Given y\n")
			return Settings{Base: base, Maps: fixtureMaps(t)}
		}},
	}
	for _, f := range []string{
		"go.mod", "go.sum", "Makefile", ".github/workflows/gate.yml", ".golangci.yml", ".testcoverage.yml",
		"test/lab/hosting-environments/local-machine/product-feature-acceptance.yaml", "internal/devtools/lab/plan/plan.go", "tools/infraweave-lab/main.go",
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
			p, err := planner(t, dir).Plan(context.Background(), c.setup(t, dir, base))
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
				t.Errorf("suites %v; want every runner-local suite", got)
			}
			if got := names(p.Images.Entries); !slices.Equal(got, []string{RunnerImages, ServerImage}) {
				t.Errorf("images %v", got)
			}
			for name, v := range map[string]Verdict{"fips": p.FIPS, GoTests: p.Go.Tests, GoBuild: p.Go.Build, GoLint: p.Go.Lint, GoWorkers: p.Go.Workers} {
				if !v.Selected || !slices.Equal(v.Reasons, []string{"everything: " + c.rule}) || v.Reason != "" {
					t.Errorf("%s %+v", name, v)
				}
			}
			if c.rule != RuleFeatures && len(featureNames(p.Features)) != 3 {
				t.Errorf("features %v", featureNames(p.Features))
			}
			for _, e := range append(p.CapabilityProfiles.Entries, p.Images.Entries...) {
				if !slices.Equal(e.Reasons, []string{"everything: " + c.rule}) {
					t.Errorf("%s reasons %v", e.Name, e.Reasons)
				}
			}
		})
	}
}

// The default base is the merge-base of HEAD and origin/main, and --head
// names the checked-out commit.
func TestUnitPlanDefaultBaseAndHead(t *testing.T) {
	dir, base := fixtureRepo(t)
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	edit(t, dir, "internal/top/top.go")
	git(t, dir, "commit", "-q", "-am", "top")
	head := git(t, dir, "rev-parse", "HEAD")
	edit(t, dir, "internal/leaf/leaf.go")
	p, err := planner(t, dir).Plan(context.Background(), Settings{Head: head, Maps: fixtureMaps(t)})
	if err != nil {
		t.Fatal(err)
	}
	want{
		features: []string{"terraform:features/stacks/create.feature", "core:features/stacks/create.feature"},
		suites:   []string{"local-machine/deployed-server-journeys", "local-machine/product-feature-acceptance"}, images: []string{ServerImage}, goJobs: "tests build lint workers",
	}.check(t, p)
	if p.Base != base || p.Head != head {
		t.Errorf("base %s head %s; want %s %s", p.Base, p.Head, base, head)
	}
}

func TestUnitPlanOutsideARepository(t *testing.T) {
	if _, err := planner(t, t.TempDir()).Plan(context.Background(), Settings{}); err == nil {
		t.Error("a plan outside a repository did not fail")
	}
	pl := planner(t, ".")
	pl.Catalog = func() (*suiteCatalog, error) { return nil, os.ErrNotExist }
	if _, err := pl.Plan(context.Background(), Settings{}); err == nil {
		t.Error("unreadable suite files did not fail the plan")
	}
}

func TestUnitPlanJSONAndText(t *testing.T) {
	dir, base := fixtureRepo(t)
	edit(t, dir, "internal/store/store.go")
	p, err := planner(t, dir).Plan(context.Background(), Settings{Base: base, Maps: fixtureMaps(t)})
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
	for _, key := range []string{"schema", "base", "head", "maps", "everything", "features", "capabilityProfiles", "images", "fips", "go"} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("the JSON plan lacks %s:\n%s", key, buf.String())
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
		"features:\n  core:\n    features/policies/check.feature\n      - covers example.com/fixture/internal/store (recorded)\n",
		"images:\n  nothing selected: no changed path is under deploy/images, deploy/infraweave-image or tools/infraweave-image or internal/devtools/image, is deploy/docker-bake.hcl, or is linked by the server binary",
		"\nfips: not selected: no changed path is in a package that imports a crypto/... or golang.org/x/crypto/... package\n",
		"\ngo:\n  tests: selected\n    - changed internal/store/store.go in package example.com/fixture/internal/store\n",
		"  workers: not selected: no changed path is under deploy/infraweave-image or deploy/helm or tools/infraweave-image or internal/devtools/image, is deploy/docker-bake.hcl or deploy/images/images.lock.json or deploy/images/imagectl.py, or is linked by the server binary",
	} {
		if !strings.Contains(buf.String(), line) {
			t.Errorf("the text plan lacks %q:\n%s", line, buf.String())
		}
	}
	empty, _ := choose(input{base: "b", head: "worktree", catalog: mustCatalog(t), revision: nil, mapsErr: &Everything{Rule: RuleMaps, Detail: "missing"}})
	buf.Reset()
	if err := empty.WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"maps: none\n", "everything: maps (missing)\n", "\nfips: selected\n  - everything: maps\n",
		"  lint: selected\n    - everything: maps\n",
		"features:\n  nothing selected: the features could not be read",
	} {
		if !strings.Contains(buf.String(), line) {
			t.Errorf("the everything plan lacks %q:\n%s", line, buf.String())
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
func TestUnitPlanRead(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	p, err := Read(write("ok.json", `{"schema":2,"base":"b","head":"h","capabilityProfiles":{"entries":[{"name":"x","reasons":["r"]}]},"fips":{"selected":true,"reasons":["r"]}}`))
	if err != nil || p.Base != "b" || len(p.CapabilityProfiles.Entries) != 1 || !p.FIPS.Selected {
		t.Errorf("Read = %+v, %v", p, err)
	}
	for _, f := range []string{write("bad.json", "{"), filepath.Join(dir, "missing.json")} {
		if _, err := Read(f); !errors.Is(err, ErrRead) {
			t.Errorf("Read(%s) = %v", f, err)
		}
	}
}

// Read refuses a plan of another schema rather than read the sections it
// keys otherwise as empty.
func TestUnitReadRefusesAnotherSchema(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"schema 1":  `{"schema":1,"base":"b","head":"h","features":{"partitions":[]},"suites":{"entries":[]}}`,
		"schema 3":  `{"schema":3}`,
		"no schema": `{"base":"b"}`,
	} {
		f := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(f); !errors.Is(err, ErrRead) || !strings.Contains(fmt.Sprint(err), "want 2") {
			t.Errorf("Read(%s) = %v; want ErrRead naming schema 2", name, err)
		}
	}
}

// publishedGH serves the fixture maps, rekeyed to commit, as the
// selection-maps and coverage-baseline artifacts main published there.
func publishedGH(t *testing.T, commit string) selection.GH {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{selection.ReadsFile, selection.FeaturesFile} {
		raw, err := repofiles.Read(t, filepath.Join(fixtureMaps(t), name))
		if err != nil {
			t.Fatal(err)
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.ReplaceAll(raw, []byte("0123456789abcdef0123456789abcdef01234567"), []byte(commit))); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return func(_ context.Context, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(joined, "/artifacts/7/zip"):
			return buf.Bytes(), nil
		case strings.Contains(joined, "name="+selection.ArtifactPrefix+commit), strings.Contains(joined, "name="+selection.BaselinePrefix+commit):
			return []byte(`{"artifacts":[{"id":7,"expired":false}]}`), nil
		}
		return []byte(`{"artifacts":[]}`), nil
	}
}

func TestUnitPlanDiffsFromMapsOlderThanTheBase(t *testing.T) {
	dir, published := fixtureRepo(t)
	edit(t, dir, "internal/top/top.go")
	git(t, dir, "commit", "-q", "-am", "lands without publishing")
	edit(t, dir, "README.md")
	git(t, dir, "commit", "-q", "-am", "the base")
	pl := planner(t, dir)
	pl.GH = func(string) selection.GH { return publishedGH(t, published) }
	p, err := pl.Plan(t.Context(), Settings{Base: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Everything != nil || p.Maps == nil || *p.Maps != published || p.Base != published {
		t.Fatalf("plan = everything %v, maps %v, base %s; want the maps at %s and the diff from there", p.Everything, p.Maps, p.Base, published)
	}
	if got := featureNames(p.Features); !slices.Contains(got, "core:features/stacks/create.feature") {
		t.Errorf("features %v; the commit that landed without publishing changed internal/top, which stacks/create covers", got)
	}
}
