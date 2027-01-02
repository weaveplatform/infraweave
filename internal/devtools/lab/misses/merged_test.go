package misses_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// buildMerged writes features/f.feature failing at line 5 on the pull
// request and on its base, and as merged says in the run of each merged
// pull request, and returns the settings that read them.
func buildMerged(t *testing.T, merged map[string][]failing) misses.Settings {
	t.Helper()
	dir := t.TempDir()
	s := misses.Settings{
		Results: filepath.Join(dir, "results"), BaseResults: filepath.Join(dir, "base"), MergedResults: filepath.Join(dir, "merged"),
		Base: base, Output: filepath.Join(dir, "misses.json"),
	}
	broken := []failing{{"S", 5, "expected 200, got 500"}}
	write(t, filepath.Join(s.Results, "results-core", misses.CucumberFile), failingReport(broken...))
	write(t, filepath.Join(s.BaseResults, "core", misses.CucumberFile), failingReport(broken...))
	write(t, filepath.Join(s.MergedResults, "README"), "")
	for number, scenarios := range merged {
		write(t, filepath.Join(s.MergedResults, number, "results-core", misses.CucumberFile), failingReport(scenarios...))
	}
	return s
}

// A test selection that selected the feature for the change that broke it
// worked: the pull request's own run failed, and it merged all the same.
// The report names that pull request, and no issue blames the selector.
func TestUnitAFeatureThatFailedBeforeItsPullRequestMergedIsNoMiss(t *testing.T) {
	s := buildMerged(t, map[string][]failing{
		"2092": {{"T", 6, "expected 200"}},
		"2093": {{"S", 5, "expected 200, got 502"}},
	})
	out, err := run(t, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"main is red",
		"| failed, no miss: failed in #2093 before it merged |",
		"- `features/f.feature` (unknown): failed in #2093 before it merged.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "fix the selector") || strings.Contains(out, "Not confirmed") {
		t.Errorf("the report blames the selector, or leaves main's failure unconfirmed:\n%s", out)
	}
	raw, err := repofiles.Read(t, s.Output)
	if err != nil {
		t.Fatal(err)
	}
	var o misses.Output
	if err := json.Unmarshal(raw, &o); err != nil || len(o.Misses) != 0 {
		t.Errorf("the misses file = %s, %v; want no miss", raw, err)
	}
}

// A merged pull request whose run failed the feature elsewhere, or only in
// setup, did not show what fails on main, so the miss stands.
func TestUnitAnotherFailureOfAMergedPullRequestLeavesTheMiss(t *testing.T) {
	for name, merged := range map[string]map[string][]failing{
		"none merged":     nil,
		"another step":    {"2093": {{"S", 6, "expected 200, got 500"}}},
		"failed in setup": {"2093": {{"S", 5, registryRefused}}},
	} {
		s := buildMerged(t, merged)
		r, err := misses.Build(misses.Inputs{Results: s.Results, BaseResults: s.BaseResults, MergedResults: s.MergedResults, Base: base})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Misses) != 1 || r.Failures[0].MergedIn != "" {
			t.Errorf("%s: misses = %+v, merged in %q; want the miss confirmed", name, r.Misses, r.Failures[0].MergedIn)
		}
	}
}

func TestUnitMergedResultsThatCannotBeReadFailTheReport(t *testing.T) {
	s := buildMerged(t, map[string][]failing{"2093": nil})
	write(t, filepath.Join(s.MergedResults, "2093", "results-core", misses.ResultFile), "{")
	if _, err := run(t, s); err == nil {
		t.Error("misses read a broken result record of a merged pull request")
	}
	s.MergedResults = filepath.Join(s.MergedResults, "none")
	if _, err := run(t, s); err == nil {
		t.Error("misses read a directory that does not exist")
	}
}
