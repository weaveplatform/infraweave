package misses_test

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const base = "0123456789abcdef0123456789abcdef01234567"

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
// the core parallel job partition of product-feature-acceptance and one in FIPS policy-workflows, and the base's
// reruns: x fails again, y passes, z did not run, and p fails.
func fixture(t *testing.T) (results, reruns string) {
	t.Helper()
	dir := t.TempDir()
	results, reruns = filepath.Join(dir, "results"), filepath.Join(dir, "base")
	write(t, filepath.Join(results, "results-local-machine-product-feature-acceptance-core", "cover", "accept", misses.CucumberFile),
		cucumber(map[string]bool{"features/x.feature": false, "features/y.feature": false, "features/z.feature": false, "features/ok.feature": true}))
	write(
		t,
		filepath.Join(results, "results-local-machine-product-feature-acceptance-core", "run", misses.ResultFile),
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
	return results, reruns
}

func TestUnitFailedListsEachFailedFeatureWithTheCapabilityProfileItRanIn(t *testing.T) {
	results, _ := fixture(t)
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

// A feature that fails on the pull request and on the base is a confirmed
// miss with no map behind it: the miss names how the pull request ran it,
// and the report says main is red and the selector is to be fixed.
func TestUnitBuildConfirmsAMissWithoutAMap(t *testing.T) {
	results, reruns := fixture(t)
	r, err := misses.Build(misses.Inputs{Results: results, BaseResults: reruns, Base: base})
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
	want := []misses.Miss{
		{Feature: "features/p.feature", CapabilityProfile: "local-machine/policy-workflows", FIPS: true},
		{Feature: "features/x.feature", CapabilityProfile: "local-machine/product-feature-acceptance", ParallelJobPartition: "core"},
	}
	if !slices.Equal(r.Misses, want) {
		t.Fatalf("misses = %+v, want %+v", r.Misses, want)
	}
	var md strings.Builder
	if err := r.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"5 features failed; 2 failed the same way on the base " + base + " too, each a confirmed miss: main is red.",
		"| `features/x.feature` | local-machine/product-feature-acceptance | results-local-machine-product-feature-acceptance-core | **failed: a confirmed miss** |",
		"| `features/o.feature` | unknown | results-orphan | not rerun |",
		"`features/x.feature` fails on the base " + base + " too, so main is red, and no test selection selected it for the change that broke it: " +
			"fix the selector so that change selects it.",
	} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, md.String())
		}
	}
	for _, gone := range []string{"last passed", "paths changed", "join its entry", "maps"} {
		if strings.Contains(md.String(), gone) {
			t.Errorf("the report names %q:\n%s", gone, md.String())
		}
	}
	md.Reset()
	empty := &misses.Report{Base: base}
	if err := empty.WriteMarkdown(&md); err != nil || !strings.Contains(md.String(), "No feature failed.") {
		t.Errorf("an empty report = %q, %v", md.String(), err)
	}
}

func TestUnitBuildRefusesWhatItCannotRead(t *testing.T) {
	results, reruns := fixture(t)
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken")
	write(t, filepath.Join(broken, "x", misses.CucumberFile), "not json")
	badResult := filepath.Join(dir, "bad-result")
	write(t, filepath.Join(badResult, "x", misses.ResultFile), "not json")
	for name, in := range map[string]misses.Inputs{
		"short base":      {Results: results, BaseResults: reruns, Base: "abc"},
		"missing results": {Results: filepath.Join(dir, "none"), BaseResults: reruns, Base: base},
		"broken report":   {Results: broken, BaseResults: reruns, Base: base},
		"broken result":   {Results: badResult, BaseResults: reruns, Base: base},
		"missing reruns":  {Results: results, BaseResults: filepath.Join(dir, "none"), Base: base},
	} {
		if _, err := misses.Build(in); !errors.Is(err, misses.ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func run(t *testing.T, s misses.Settings, args ...string) (string, error) {
	t.Helper()
	cmd := misses.NewCommand(func(*cobra.Command) (misses.Settings, error) { return s, nil })
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

// --output writes the base and each confirmed miss with how it ran, the
// selector-miss issue's input, and no map paths.
func TestUnitMissesCommandReportsAndWritesTheMisses(t *testing.T) {
	results, reruns := fixture(t)
	output := filepath.Join(t.TempDir(), "misses.json")
	s := misses.Settings{Results: results, BaseResults: reruns, Base: base, Output: output}
	out, err := run(t, s)
	if err != nil || !strings.Contains(out, "### Miss report") {
		t.Fatalf("misses = %q, %v", out, err)
	}
	raw, err := repofiles.Read(t, output)
	if err != nil {
		t.Fatal(err)
	}
	var o map[string]any
	if err := json.Unmarshal(raw, &o); err != nil || o["base"] != base {
		t.Fatalf("the misses file = %s, %v", raw, err)
	}
	ms, _ := o["misses"].([]any)
	if len(ms) != 2 {
		t.Fatalf("the misses file holds %v; want p and x", o["misses"])
	}
	x, _ := ms[1].(map[string]any)
	keys := slices.Sorted(maps.Keys(x))
	if !slices.Equal(keys, []string{"capabilityProfile", "feature", "fips", "parallelJobPartition"}) || x["parallelJobPartition"] != "core" {
		t.Errorf("x in the misses file = %v; want feature, capabilityProfile, parallelJobPartition and fips alone", x)
	}
	if out, err = run(t, misses.Settings{Results: results}, "rerun"); err != nil {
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
		if _, err := run(t, c.s, c.args...); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	loadErr := errors.New("settings")
	for _, args := range [][]string{nil, {"rerun"}} {
		cmd := misses.NewCommand(func(*cobra.Command) (misses.Settings, error) { return misses.Settings{}, loadErr })
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, loadErr) {
			t.Errorf("misses %v with failing settings = %v", args, err)
		}
	}
}
