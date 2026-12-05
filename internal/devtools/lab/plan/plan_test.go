package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// want is what a change selects: package names below the fixture module,
// features as partition:path.
type want struct {
	unit, acc, features, suites, images []string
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
		{"unit", names(p.Unit.Entries), w.unit},
		{"acc", names(p.Acc.Entries), w.acc},
		{"features", featureNames(p.Features), w.features},
		{"suites", names(p.Suites.Entries), w.suites},
		{"images", names(p.Images.Entries), w.images},
	} {
		if c.want == nil {
			c.want = []string{}
		}
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s = %v; want %v", c.section, c.got, c.want)
		}
	}
	for _, s := range []Section{p.Unit, p.Acc, p.Suites, p.Images} {
		if (len(s.Entries) == 0) != (s.Reason != "") {
			t.Errorf("a section has %d entries and reason %q", len(s.Entries), s.Reason)
		}
	}
	if (len(p.Features.Partitions) == 0) != (p.Features.Reason != "") {
		t.Errorf("features have %d partitions and reason %q", len(p.Features.Partitions), p.Features.Reason)
	}
}

// Each change selects exactly the packages whose test binaries link it or
// whose tests read it, the features that cover or use it, the runner-local
// suites that run those features or apply it, and the images it builds.
func TestUnitPlanSelectsWhatAChangeAffects(t *testing.T) {
	core := func(f string) string { return "core:features/" + f + ".feature" }
	allFeatures := []string{core("policies/check"), core("stacks/create"), "terraform:features/stacks/create.feature"}
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		want   want
	}{
		"leaf": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/leaf/leaf.go") },
			want{unit: []string{"internal/leaf", "internal/mid", "internal/top"}, images: []string{ServerImage}},
		},
		"widely imported": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/base/base.go") },
			want{
				unit: []string{"internal/leaf", "internal/mid", "internal/store", "internal/top"}, acc: []string{"internal/store", "test/acceptance"},
				features: []string{core("policies/check")}, suites: []string{"core", "policies"}, images: []string{ServerImage},
			},
		},
		"test file only": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/mid/mid_test.go") },
			want{unit: []string{"internal/mid"}},
		},
		"test helper": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/fixturetest/fixturetest.go") },
			want{unit: []string{"internal/mid"}},
		},
		"testdata": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/leaf/testdata/input.txt") },
			want{unit: []string{"internal/leaf"}},
		},
		"mapped non-Go file": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/data.json") },
			want{unit: []string{"internal/top"}},
		},
		"unread path": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/guide.md") },
			want{},
		},
		"diagram only": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/diagrams/flow.drawio.svg") },
			want{unit: []string{"internal/docscheck"}},
		},
		"added under a walked directory": {
			func(t *testing.T, dir string) { write(t, dir, "docs/diagrams/new/sequence.drawio.svg", "<svg/>") },
			want{unit: []string{"internal/docscheck"}},
		},
		"added at the root": {
			func(t *testing.T, dir string) { write(t, dir, "NOTES.md", "notes\n") },
			want{unit: []string{"internal/docscheck"}},
		},
		"deleted at the root": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
					t.Fatal(err)
				}
			},
			want{unit: []string{"internal/docscheck"}},
		},
		"renamed at the root": {
			func(t *testing.T, dir string) { git(t, dir, "mv", "README.md", "README.txt") },
			want{unit: []string{"internal/docscheck"}},
		},
		"moved from the root into a subdirectory": {
			func(t *testing.T, dir string) { git(t, dir, "mv", "README.md", "docs/README.md") },
			want{unit: []string{"internal/docscheck"}},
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
			want{unit: []string{"internal/osfile"}},
		},
		"build-tagged file": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/osfile/osfile_fips.go") },
			want{unit: []string{"internal/osfile"}},
		},
		"OS-suffixed test": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/osfile/osfile_windows_test.go") },
			want{unit: []string{"internal/osfile"}},
		},
		"native TestAcc package": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/store/store.go") },
			want{
				unit: []string{"internal/store"}, acc: []string{"internal/store", "test/acceptance"},
				features: []string{core("policies/check")}, suites: []string{"core", "policies"},
			},
		},
		"end-to-end only": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/e2e/e2e.go") },
			want{},
		},
		"covered by a lab feature only": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/lonely/lonely.go") },
			want{},
		},
		"feature file": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/stacks/create.feature") },
			want{
				acc:      []string{"test/acceptance"},
				features: []string{"terraform:features/stacks/create.feature", core("stacks/create")}, suites: []string{"core", "terraform"},
			},
		},
		"lab feature": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/kube/pods.feature") },
			want{acc: []string{"test/acceptance"}, suites: []string{"kubernetes"}},
		},
		"outside feature": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/features/vcs/lab.feature") },
			want{acc: []string{"test/acceptance"}},
		},
		"unmapped feature": {
			func(t *testing.T, dir string) {
				write(t, dir, "test/acceptance/features/new/unmapped.feature", "Feature: New\n\n  Scenario: new\n    Given it\n")
			},
			want{acc: []string{"test/acceptance"}, features: []string{core("new/unmapped")}, suites: []string{"core"}},
		},
		"step package": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/steps/stacks/stacks.go") },
			want{
				acc:      []string{"test/acceptance"},
				features: []string{"terraform:features/stacks/create.feature", core("stacks/create")}, suites: []string{"core", "kubernetes", "terraform"},
			},
		},
		"package a step links": {
			func(t *testing.T, dir string) { edit(t, dir, "pkg/sdk/sdk.go") },
			want{
				acc:      []string{"test/acceptance"},
				features: []string{"terraform:features/stacks/create.feature", core("stacks/create")}, suites: []string{"core", "kubernetes", "terraform"},
			},
		},
		"harness": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/harness/harness.go") },
			want{
				acc:      []string{"test/acceptance"},
				features: append([]string{"terraform:features/stacks/create.feature"}, allFeatures[:2]...),
				suites:   []string{"core", "kubernetes", "policies", "terraform"},
			},
		},
		"features' test binary": {
			func(t *testing.T, dir string) { edit(t, dir, "test/acceptance/acceptance_test.go") },
			want{
				acc:      []string{"test/acceptance"},
				features: append([]string{"terraform:features/stacks/create.feature"}, allFeatures[:2]...),
				suites:   []string{"core", "kubernetes", "policies", "terraform"},
			},
		},
		"embedded file": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/web/static/app.css") },
			want{unit: []string{"internal/web"}, suites: []string{"kubernetes"}, images: []string{ServerImage}},
		},
		"runner-local root": {
			func(t *testing.T, dir string) { edit(t, dir, "test/terraform/dockerservices/main.tf") },
			want{suites: []string{"kubernetes", "policies"}},
		},
		"outside root": {
			func(t *testing.T, dir string) { edit(t, dir, "test/terraform/vcs/github/main.tf") },
			want{},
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
			want{images: []string{ServerImage}},
		},
		"server binary": {
			func(t *testing.T, dir string) { edit(t, dir, "cmd/infraweave/main.go") },
			want{images: []string{ServerImage}},
		},
		"deleted package file": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "internal", "osfile", "osfile_fips.go")); err != nil {
					t.Fatal(err)
				}
			},
			want{unit: []string{"internal/osfile"}},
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

// Each run-everything rule selects everything, names itself, and fills
// every section; none fails the command.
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
	features := `{"schema":1,"commit":"` + commit + `","features":{}}`
	reads := `{"schema":1,"commit":"` + commit + `","reads":{}}`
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
			return Settings{Base: base, Maps: maps(t, strings.Replace(reads, `"schema":1`, `"schema":2`, 1), features)}
		}},
		"undecodable maps": {RuleMaps, func(t *testing.T, _, base string) Settings {
			return Settings{Base: base, Maps: maps(t, reads, `{"schema":1,`)}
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
		"test/lab/suites/core.yaml", "internal/devtools/lab/plan/plan.go", "tools/infraweave-lab/main.go",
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
			if got := names(p.Suites.Entries); !slices.Equal(got, []string{"core", "kubernetes", "policies", "terraform"}) {
				t.Errorf("suites %v; want every runner-local suite", got)
			}
			if got := names(p.Images.Entries); !slices.Equal(got, []string{RunnerImages, ServerImage}) {
				t.Errorf("images %v", got)
			}
			wantUnit := []string{"internal/docscheck", "internal/leaf", "internal/mid", "internal/osfile", "internal/store", "internal/top", "internal/web"}
			if c.rule == RuleGoList {
				wantUnit = []string{}
			}
			if got := names(p.Unit.Entries); !slices.Equal(got, wantUnit) {
				t.Errorf("unit %v", got)
			}
			if c.rule != RuleFeatures && len(featureNames(p.Features)) != 3 {
				t.Errorf("features %v", featureNames(p.Features))
			}
			for _, e := range append(p.Unit.Entries, p.Suites.Entries...) {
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
		unit: []string{"internal/top"}, features: []string{"terraform:features/stacks/create.feature", "core:features/stacks/create.feature"},
		suites: []string{"core", "terraform"}, images: []string{ServerImage},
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
	for _, key := range []string{"schema", "base", "head", "maps", "everything", "unit", "acc", "features", "suites", "images"} {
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
		"everything: no\n", "unit:\n  example.com/fixture/internal/store\n    - changed internal/store/store.go\n",
		"features:\n  core:\n    features/policies/check.feature\n      - covers example.com/fixture/internal/store (recorded)\n",
		"images:\n  nothing selected: no changed path is under deploy/images or deploy/infraweave-image",
	} {
		if !strings.Contains(buf.String(), line) {
			t.Errorf("the text plan lacks %q:\n%s", line, buf.String())
		}
	}
	empty := choose(input{base: "b", head: "worktree", catalog: mustCatalog(t), revision: nil, mapsErr: &Everything{Rule: RuleMaps, Detail: "missing"}})
	buf.Reset()
	if err := empty.WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"maps: none\n", "everything: maps (missing)\n", "unit:\n  nothing selected: go list failed",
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
	p, err := Read(write("ok.json", `{"schema":1,"base":"b","head":"h","acc":{"entries":[{"name":"x","reasons":["r"]}]}}`))
	if err != nil || p.Base != "b" || len(p.Acc.Entries) != 1 {
		t.Errorf("Read = %+v, %v", p, err)
	}
	for _, f := range []string{write("v2.json", `{"schema":2}`), write("bad.json", "{"), filepath.Join(dir, "missing.json")} {
		if _, err := Read(f); !errors.Is(err, ErrRead) {
			t.Errorf("Read(%s) = %v", f, err)
		}
	}
}
