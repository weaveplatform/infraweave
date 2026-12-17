package misses_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
)

// registryRefused is the error a dependency's start returns when the
// registry refuses the runner's login.
const registryRefused = "@postgres: run postgres: generic container: create container: " +
	"Error response from daemon: authentication required - incorrect username or password"

// failing is a gherkin feature scenario of a cucumber report that fails
// in its step at line with message: a step at line 4 passes before it and
// one at line 9 is skipped after it, and an empty message is an undefined
// step.
type failing struct {
	scenario string
	line     int
	message  string
}

// failingReport is a cucumber report of the feature features/f.feature in
// which each gherkin feature scenario fails as it says.
func failingReport(scenarios ...failing) string {
	type result struct {
		Status       string `json:"status"`
		ErrorMessage string `json:"error_message,omitempty"` //nolint:tagliatelle // the cucumber report's field name
	}
	type step struct {
		Keyword string `json:"keyword"`
		Name    string `json:"name"`
		Line    int    `json:"line"`
		Result  result `json:"result"`
	}
	type element struct {
		Name  string `json:"name"`
		Type  string `json:"type"`
		Steps []step `json:"steps"`
	}
	elements := make([]element, 0, len(scenarios))
	for _, s := range scenarios {
		status := "failed"
		if s.message == "" {
			status = "undefined"
		}
		elements = append(elements, element{Name: s.scenario, Type: "scenario", Steps: []step{
			{Keyword: "Given ", Name: "a running infraweave server", Line: 4, Result: result{Status: "passed"}},
			{Keyword: "When ", Name: "step " + string(rune('A'+s.line)), Line: s.line, Result: result{Status: status, ErrorMessage: s.message}},
			{Keyword: "Then ", Name: "it answers 200", Line: 9, Result: result{Status: "skipped"}},
		}})
	}
	raw, _ := json.Marshal([]struct {
		URI      string    `json:"uri"`
		Elements []element `json:"elements"`
	}{{URI: "test/acceptance/features/f.feature", Elements: elements}})
	return string(raw)
}

// buildOne builds the report of features/f.feature failing as pr says on
// the pull request and as onBase says on the base.
func buildOne(t *testing.T, pr, onBase []failing) *misses.Report {
	t.Helper()
	dir := t.TempDir()
	results, reruns := filepath.Join(dir, "results"), filepath.Join(dir, "base")
	write(t, filepath.Join(results, "results-local-machine-product-feature-acceptance-core", misses.CucumberFile), failingReport(pr...))
	write(t, filepath.Join(results, "results-local-machine-product-feature-acceptance-core", misses.ResultFile),
		`{"capabilityProfile": "local-machine/product-feature-acceptance", "parallelJobPartition": "core", "fips": false}`)
	write(t, filepath.Join(reruns, "product-feature-acceptance-core", misses.CucumberFile), failingReport(onBase...))
	r, err := misses.Build(misses.Inputs{Results: results, BaseResults: reruns, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func markdown(t *testing.T, r *misses.Report) string {
	t.Helper()
	var md strings.Builder
	if err := r.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	return md.String()
}

// A dependency the registry refuses, or a Before hook that fails, stops a
// gherkin feature scenario before its own steps run: when that is every failure on either
// side, the feature says nothing of main and is no miss, which the report
// still names and the misses file leaves out.
func TestUnitAFeatureThatFailsInSetupOnBothSidesIsNoMiss(t *testing.T) {
	hook := "before scenario hook failed: scenario dir: no space left on device"
	nested := "step failed: no evidence out/server.stdout:\n  Given a running infraweave server\n    \x1b[1;31m" + registryRefused + "\x1b[0m"
	for name, c := range map[string]struct{ pr, base []failing }{
		"the registry refuses both":                           {[]failing{{"S", 5, registryRefused}}, []failing{{"S", 5, registryRefused}}},
		"a Before hook fails on both":                         {[]failing{{"S", 5, hook}}, []failing{{"S", 5, hook}}},
		"a nested run's dependency on both":                   {[]failing{{"S", 5, nested}}, []failing{{"S", 5, nested}}},
		"setup on the pull request alone":                     {[]failing{{"S", 5, registryRefused}}, []failing{{"S", 5, "expected 200, got 500"}}},
		"setup on the base alone":                             {[]failing{{"S", 5, "expected 200, got 500"}}, []failing{{"S", 5, registryRefused}}},
		"every gherkin feature scenario in setup on one side": {[]failing{{"S", 5, registryRefused}, {"T", 6, hook}}, []failing{{"S", 5, "expected 200"}}},
	} {
		r := buildOne(t, c.pr, c.base)
		if len(r.Misses) != 0 || len(r.Output().Misses) != 0 {
			t.Errorf("%s: misses = %+v, want none", name, r.Misses)
		}
		if md := markdown(t, r); !strings.Contains(md, "- `features/f.feature` (local-machine/product-feature-acceptance): not confirmed: failed in setup.") ||
			!strings.Contains(md, "| `features/f.feature` | local-machine/product-feature-acceptance | "+
				"results-local-machine-product-feature-acceptance-core | failed, not confirmed: failed in setup |") {
			t.Errorf("%s: the report does not name the feature as failed in setup:\n%s", name, md)
		}
	}
}

// A base that fails the feature in another step, or in another
// gherkin feature scenario,
// fails for another reason than the pull request: no miss, and the report
// says it failed differently.
func TestUnitAFeatureThatFailsInADifferentStepOnTheBaseIsNoMiss(t *testing.T) {
	for name, c := range map[string]struct{ pr, base []failing }{
		"another step":                     {[]failing{{"S", 5, "expected 200, got 500"}}, []failing{{"S", 6, "expected 200, got 500"}}},
		"another gherkin feature scenario": {[]failing{{"S", 5, "expected 200, got 500"}}, []failing{{"T", 5, "expected 200, got 500"}}},
		"the shared step in setup on the pull request": {
			[]failing{{"S", 5, registryRefused}, {"T", 6, "expected 200"}}, []failing{{"S", 5, "expected 200"}, {"T", 7, "expected 200"}},
		},
	} {
		r := buildOne(t, c.pr, c.base)
		if len(r.Misses) != 0 {
			t.Errorf("%s: misses = %+v, want none", name, r.Misses)
		}
		got := r.Unconfirmed()
		if len(got) != 1 || got[0].Reason != misses.ReasonDifferent || got[0].Base != misses.BaseFailed {
			t.Errorf("%s: unconfirmed = %+v, want features/f.feature, failed differently on the base", name, got)
		}
		if md := markdown(t, r); !strings.Contains(md, "not confirmed: failed differently on the base.") {
			t.Errorf("%s: the report lacks the reason:\n%s", name, md)
		}
	}
}

// A gherkin feature scenario that fails in the same step of its own on
// both sides is a confirmed miss, whatever its error says and whatever else
// failed beside it; Failed records each failing gherkin feature scenario's
// first failed or undefined step.
func TestUnitAFeatureThatFailsInTheSameStepOnBothSidesIsAMiss(t *testing.T) {
	for name, c := range map[string]struct{ pr, base []failing }{
		"the same error":     {[]failing{{"S", 5, "expected 200, got 500"}}, []failing{{"S", 5, "expected 200, got 500"}}},
		"another error":      {[]failing{{"S", 5, "expected 200, got 500"}}, []failing{{"S", 5, "expected 200, got 502"}}},
		"an undefined step":  {[]failing{{"S", 5, ""}}, []failing{{"S", 5, ""}}},
		"setup beside it":    {[]failing{{"S", 5, "expected 200"}, {"T", 6, registryRefused}}, []failing{{"S", 5, "expected 200"}, {"T", 6, registryRefused}}},
		"one shared of many": {[]failing{{"S", 5, "expected 200"}, {"T", 6, "expected 200"}}, []failing{{"S", 7, "expected 200"}, {"T", 6, "expected 200"}}},
	} {
		r := buildOne(t, c.pr, c.base)
		want := []misses.Miss{{Feature: "features/f.feature", CapabilityProfile: "local-machine/product-feature-acceptance", ParallelJobPartition: "core"}}
		if !slices.Equal(r.Misses, want) || !slices.Equal(r.Output().Misses, want) || len(r.Unconfirmed()) != 0 {
			t.Errorf("%s: misses = %+v, unconfirmed = %+v; want features/f.feature confirmed", name, r.Misses, r.Unconfirmed())
		}
		if md := markdown(t, r); !strings.Contains(md, "**failed: a confirmed miss**") || strings.Contains(md, "Not confirmed") {
			t.Errorf("%s: the report = %s", name, md)
		}
	}
	r := buildOne(t, []failing{{"S", 5, "expected 200"}, {"T", 6, registryRefused}}, []failing{{"S", 5, "expected 200"}})
	want := []misses.FailedScenario{
		{Name: "S", Keyword: "When", Text: "step F", Line: 5},
		{Name: "T", Keyword: "When", Text: "step G", Line: 6, Setup: true},
	}
	if got := r.Failures[0].FailedScenarios; !slices.Equal(got, want) {
		t.Errorf("failed gherkin feature scenarios = %+v, want %+v", got, want)
	}
}

// A registry that refuses the runner's login fails every feature in
// setup on the pull request and on its base alike, in a Background's step,
// in a gherkin feature scenario's own first step, and in a nested run's
// output: no miss.
func TestUnitARegistryRefusingTheRunnersLoginConfirmsNoMiss(t *testing.T) {
	r, err := misses.Build(misses.Inputs{
		Results: filepath.Join("testdata", "registry-refused", "results"), BaseResults: filepath.Join("testdata", "registry-refused", "base"), Base: base,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Misses) != 0 || len(r.Output().Misses) != 0 {
		t.Fatalf("misses = %+v, want none", r.Misses)
	}
	got := map[string]string{}
	for _, f := range r.Unconfirmed() {
		got[f.Feature] = f.Base + ", " + f.Reason
	}
	if len(r.Failures) != 2 || len(got) != 2 ||
		got["features/api/updates.feature"] != misses.BaseFailed+", "+misses.ReasonSetup ||
		got["features/selftest/harness.feature"] != misses.BaseFailed+", "+misses.ReasonSetup {
		t.Errorf("unconfirmed = %v of %d failures, want updates and harness, failed in setup", got, len(r.Failures))
	}
	updates := []misses.FailedScenario{{
		Name: "On a stack, a PATCH keeps what it leaves out and a PUT resets it", Keyword: "Given",
		Text: "two infraweave servers, A and B, on one database", Line: 14, Setup: true,
	}}
	if !slices.Equal(r.Failures[0].FailedScenarios, updates) || len(r.Failures[1].FailedScenarios) != 2 ||
		!r.Failures[1].FailedScenarios[0].Setup || !r.Failures[1].FailedScenarios[1].Setup || r.Failures[1].FailedScenarios[1].Line != 81 {
		t.Errorf("failed gherkin feature scenarios = %+v and %+v", r.Failures[0].FailedScenarios, r.Failures[1].FailedScenarios)
	}
}
