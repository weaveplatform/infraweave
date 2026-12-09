package misses_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
)

const (
	base     = "0123456789abcdef0123456789abcdef01234567"
	recorded = "89abcdef0123456789abcdef0123456789abcdef"
)

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// cucumber is a report in which each feature named with a true value
// passed and each with false has a failed step.
func cucumber(features map[string]bool) string {
	type step struct {
		Result struct {
			Status string `json:"status"`
		} `json:"result"`
	}
	type element struct {
		Steps []step `json:"steps"`
	}
	type feature struct {
		URI      string    `json:"uri"`
		Elements []element `json:"elements"`
	}
	report := make([]feature, 0, len(features))
	for name, passed := range features {
		s := step{}
		s.Result.Status = "passed"
		if !passed {
			s.Result.Status = "failed"
		}
		report = append(report, feature{URI: "test/acceptance/" + name, Elements: []element{{Steps: []step{s}}}})
	}
	raw, _ := json.Marshal(report)
	return string(raw)
}

// fixture writes a pull request's results, where three features failed in
// the core partition of product-feature-acceptance and one in FIPS policy-workflows, and the base's
// reruns: x fails again, y passes, z did not run, and p fails.
func fixture(t *testing.T) (results, reruns, maps string) {
	t.Helper()
	dir := t.TempDir()
	results, reruns, maps = filepath.Join(dir, "results"), filepath.Join(dir, "base"), filepath.Join(dir, "maps")
	write(t, filepath.Join(results, "results-local-machine-product-feature-acceptance-core", "cover", "accept", misses.CucumberFile),
		cucumber(map[string]bool{"features/x.feature": false, "features/y.feature": false, "features/z.feature": false, "features/ok.feature": true}))
	write(
		t,
		filepath.Join(results, "results-local-machine-product-feature-acceptance-core", "lab", misses.ResultFile),
		`{"capabilityProfile": "local-machine/product-feature-acceptance", "parallelJobPartition": "core", "fips": false}`,
	)
	write(t, filepath.Join(results, "evidence-local-machine-policy-workflows", "evidence", misses.CucumberFile),
		cucumber(map[string]bool{"features/p.feature": false}))
	write(
		t,
		filepath.Join(results, "evidence-local-machine-policy-workflows", misses.ResultFile),
		`{"capabilityProfile": "local-machine/policy-workflows", "parallelJobPartition": "", "fips": true}`,
	)
	write(t, filepath.Join(results, "evidence-local-machine-policy-workflows", "controls.json"), `{}`)
	write(t, filepath.Join(results, "results-orphan", misses.CucumberFile), cucumber(map[string]bool{"features/o.feature": false}))
	write(t, filepath.Join(reruns, "product-feature-acceptance-core", misses.CucumberFile), cucumber(map[string]bool{"features/x.feature": false, "features/y.feature": true}))
	write(t, filepath.Join(reruns, "policy-workflows-fips", misses.CucumberFile), cucumber(map[string]bool{"features/p.feature": false}))
	write(t, filepath.Join(maps, "features.json"), `{"schema": 2, "commit": "`+base+`", "features": {
		"features/x.feature": {"packages": ["p/x"], "steps": [], "commit": "`+recorded+`"}}}`)
	return results, reruns, maps
}

// fakeGit answers the diff of x's recorded commit and the base.
func fakeGit(out string, err error) misses.Git {
	return func(_ context.Context, args ...string) (string, error) {
		if !slices.Equal(args, []string{"diff", "--no-renames", "--name-only", "-z", recorded, base}) {
			return "", errors.New("unexpected git " + strings.Join(args, " "))
		}
		return out, err
	}
}

func TestUnitFailedListsEachFailedFeatureWithTheCapabilityProfileItRanIn(t *testing.T) {
	results, _, _ := fixture(t)
	failures, err := misses.Failed(results)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(failures))
	for _, f := range failures {
		got = append(got, f.Feature+"@"+f.CapabilityProfile+"@"+f.ParallelJobPartition+"@"+strings.Join(f.Sources, ","))
	}
	want := []string{
		"features/o.feature@@@results-orphan", "features/p.feature@local-machine/policy-workflows@@evidence-local-machine-policy-workflows",
		"features/x.feature@local-machine/product-feature-acceptance@core@results-local-machine-product-feature-acceptance-core",
		"features/y.feature@local-machine/product-feature-acceptance@core@results-local-machine-product-feature-acceptance-core",
		"features/z.feature@local-machine/product-feature-acceptance@core@results-local-machine-product-feature-acceptance-core",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Failed = %v, want %v", got, want)
	}
	runs := misses.Reruns(failures)
	if len(runs) != 2 ||
		runs[1].CapabilityProfile != "local-machine/product-feature-acceptance" || runs[1].ParallelJobPartition != "core" ||
		runs[1].FIPS || len(runs[1].Features) != 3 ||
		runs[0].CapabilityProfile != "local-machine/policy-workflows" || runs[0].ParallelJobPartition != "" ||
		!runs[0].FIPS || !slices.Equal(runs[0].Features, []string{"features/p.feature"}) {
		t.Errorf("Reruns = %+v; the orphan names no capability profile and cannot run", runs)
	}
}

func TestUnitBuildConfirmsWhatFailsOnTheBaseToo(t *testing.T) {
	results, reruns, maps := fixture(t)
	r, err := misses.Build(t.Context(), fakeGit("docs/b.md\x00docs/a.md\x00", nil),
		misses.Inputs{Results: results, BaseResults: reruns, Base: base, Maps: maps})
	if err != nil {
		t.Fatal(err)
	}
	outcome := map[string]string{}
	for _, f := range r.Failures {
		outcome[f.Feature] = f.Base
	}
	if outcome["features/x.feature"] != misses.BaseFailed || outcome["features/y.feature"] != misses.BasePassed ||
		outcome["features/z.feature"] != misses.BaseNotRerun || outcome["features/p.feature"] != misses.BaseFailed {
		t.Errorf("outcomes on the base = %v", outcome)
	}
	if len(r.Misses) != 2 {
		t.Fatalf("misses = %+v, want p and x", r.Misses)
	}
	p, x := r.Misses[0], r.Misses[1]
	if x.Feature != "features/x.feature" || x.Recorded != recorded || !slices.Equal(x.Paths, []string{"docs/a.md", "docs/b.md"}) || x.Note != "" {
		t.Errorf("x's miss = %+v", x)
	}
	if p.Feature != "features/p.feature" || p.Recorded != "" || len(p.Paths) != 0 || !strings.Contains(p.Note, "no entry") {
		t.Errorf("p's miss = %+v; main's maps hold no entry for it", p)
	}
	var md strings.Builder
	if err := r.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"5 features failed; 2 failed on the base " + base + " too",
		"| `features/x.feature` | local-machine/product-feature-acceptance | results-local-machine-product-feature-acceptance-core | **failed: a confirmed miss** |",
		"| `features/o.feature` | unknown | results-orphan | not rerun |",
		"`features/x.feature`, last passed at " + recorded + ": 2 paths changed since",
		"`features/p.feature`: main's maps hold no entry",
	} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, md.String())
		}
	}
}

func TestUnitBuildNotesAMissWhosePathsAreUnknown(t *testing.T) {
	results, reruns, maps := fixture(t)
	for name, c := range map[string]struct {
		git  misses.Git
		note string
	}{
		"git fails":       {fakeGit("", errors.New("unknown revision")), "git cannot compare"},
		"nothing changed": {fakeGit("", nil), "no path changed"},
	} {
		r, err := misses.Build(t.Context(), c.git, misses.Inputs{Results: results, BaseResults: reruns, Base: base, Maps: maps})
		if err != nil {
			t.Fatal(err)
		}
		if x := r.Misses[1]; len(x.Paths) != 0 || !strings.Contains(x.Note, c.note) {
			t.Errorf("%s: x's miss = %+v", name, x)
		}
	}
	r, err := misses.Build(t.Context(), fakeGit("", nil), misses.Inputs{Results: results, BaseResults: reruns, Base: base})
	if err != nil || len(r.Misses) != 2 || r.Misses[1].Note == "" {
		t.Errorf("without main's maps = %+v, %v", r, err)
	}
	var md strings.Builder
	empty := &misses.Report{Base: base}
	if err := empty.WriteMarkdown(&md); err != nil || !strings.Contains(md.String(), "No feature failed.") {
		t.Errorf("an empty report = %q, %v", md.String(), err)
	}
}

func TestUnitBuildRefusesWhatItCannotRead(t *testing.T) {
	results, reruns, _ := fixture(t)
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken")
	write(t, filepath.Join(broken, "x", misses.CucumberFile), "not json")
	badResult := filepath.Join(dir, "bad-result")
	write(t, filepath.Join(badResult, "x", misses.ResultFile), "not json")
	badMaps := filepath.Join(dir, "bad-maps")
	write(t, filepath.Join(badMaps, "features.json"), "{}")
	for name, in := range map[string]misses.Inputs{
		"short base":         {Results: results, BaseResults: reruns, Base: "abc"},
		"missing results":    {Results: filepath.Join(dir, "none"), BaseResults: reruns, Base: base},
		"broken report":      {Results: broken, BaseResults: reruns, Base: base},
		"broken result":      {Results: badResult, BaseResults: reruns, Base: base},
		"missing reruns":     {Results: results, BaseResults: filepath.Join(dir, "none"), Base: base},
		"missing maps":       {Results: results, BaseResults: reruns, Base: base, Maps: filepath.Join(dir, "none")},
		"maps that are none": {Results: results, BaseResults: reruns, Base: base, Maps: badMaps},
	} {
		if _, err := misses.Build(t.Context(), fakeGit("", nil), in); !errors.Is(err, misses.ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitReadOutputChecksTheMissesFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	write(t, good, `{"schema": 1, "base": "`+base+`", "misses": [{"feature": "features/x.feature", "recorded": "`+recorded+`", "paths": ["docs/a.md"]}]}`)
	o, err := misses.ReadOutput(good)
	if err != nil || len(o.Misses) != 1 || o.Misses[0].Paths[0] != "docs/a.md" {
		t.Fatalf("ReadOutput = %+v, %v", o, err)
	}
	for name, content := range map[string]string{
		"not json":     "nope",
		"other schema": `{"schema": 2, "base": "` + base + `", "misses": []}`,
		"short base":   `{"schema": 1, "base": "abc", "misses": []}`,
		"escaping":     `{"schema": 1, "base": "` + base + `", "misses": [{"feature": "features/x.feature", "paths": ["../etc"]}]}`,
		"absolute":     `{"schema": 1, "base": "` + base + `", "misses": [{"feature": "/x.feature", "paths": []}]}`,
	} {
		file := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		write(t, file, content)
		if _, err := misses.ReadOutput(file); !errors.Is(err, misses.ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := misses.ReadOutput(filepath.Join(dir, "none.json")); !errors.Is(err, misses.ErrInput) {
		t.Errorf("a missing file: %v", err)
	}
}

func run(t *testing.T, s misses.Settings, git misses.Git, args ...string) (string, error) {
	t.Helper()
	cmd := misses.NewCommand(func(*cobra.Command) (misses.Settings, error) { return s, nil }, git)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUnitMissesCommandReportsAndWritesTheMisses(t *testing.T) {
	results, reruns, maps := fixture(t)
	output := filepath.Join(t.TempDir(), "misses.json")
	s := misses.Settings{Results: results, BaseResults: reruns, Base: base, Maps: maps, Output: output}
	out, err := run(t, s, fakeGit("docs/a.md\x00", nil))
	if err != nil || !strings.Contains(out, "### Miss report") {
		t.Fatalf("misses = %q, %v", out, err)
	}
	o, err := misses.ReadOutput(output)
	if err != nil || o.Base != base || len(o.Misses) != 2 || !slices.Equal(o.Misses[1].Paths, []string{"docs/a.md"}) {
		t.Errorf("the misses file = %+v, %v", o, err)
	}
	if out, err = run(t, misses.Settings{Results: results}, nil, "rerun"); err != nil {
		t.Fatal(err)
	}
	var runs []misses.Rerun
	if err := json.Unmarshal([]byte(out), &runs); err != nil || len(runs) != 2 {
		t.Errorf("misses rerun = %q, %v", out, err)
	}
	for name, c := range map[string]struct {
		s    misses.Settings
		args []string
		want error
	}{
		"no results":        {misses.Settings{BaseResults: reruns, Base: base}, nil, misses.ErrSettings},
		"no reruns":         {misses.Settings{Results: results, Base: base}, nil, misses.ErrSettings},
		"no base":           {misses.Settings{Results: results, BaseResults: reruns}, nil, misses.ErrSettings},
		"unreadable":        {misses.Settings{Results: results, BaseResults: reruns, Base: "abc"}, nil, misses.ErrInput},
		"unwritable":        {misses.Settings{Results: results, BaseResults: reruns, Base: base, Output: filepath.Join(output, "x")}, nil, misses.ErrInput},
		"rerun, no results": {misses.Settings{}, []string{"rerun"}, misses.ErrSettings},
		"rerun, unreadable": {misses.Settings{Results: filepath.Join(results, "none")}, []string{"rerun"}, misses.ErrInput},
	} {
		if _, err := run(t, c.s, fakeGit("", nil), c.args...); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	loadErr := errors.New("settings")
	for _, args := range [][]string{nil, {"rerun"}} {
		cmd := misses.NewCommand(func(*cobra.Command) (misses.Settings, error) { return misses.Settings{}, loadErr }, nil)
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, loadErr) {
			t.Errorf("misses %v with failing settings = %v", args, err)
		}
	}
}
