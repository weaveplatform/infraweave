package misses_test

import (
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
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const module = "github.com/weaveplatform/infraweave"

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fixture writes two grouped pull requests' plans, one selecting
// internal/a and a feature, and the queue's results: a -json unit run, a
// text native log and a partition's cucumber report.
func fixture(t *testing.T) (plans, results string) {
	t.Helper()
	dir := t.TempDir()
	plans, results = filepath.Join(dir, "plans"), filepath.Join(dir, "results")
	write(t, filepath.Join(plans, "pr-1.json"), `{"schema":1,"unit":{"entries":[{"name":"`+module+`/internal/a","reasons":["changed"]}]},
		"acc":{"entries":[]},"features":{"partitions":[{"name":"core","entries":[{"name":"features/a/x.feature","reasons":["changed"]}]}]},
		"suites":{"entries":[]},"images":{"entries":[]}}`)
	write(t, filepath.Join(plans, "pr-2.json"), `{"schema":1,"unit":{"entries":[]},"acc":{"entries":[{"name":"`+module+`/internal/c","reasons":["changed"]}]},
		"features":{"partitions":[]},"suites":{"entries":[]},"images":{"entries":[]}}`)
	write(t, filepath.Join(plans, "notes.txt"), "not a plan")
	write(t, filepath.Join(results, "results-unit-ubuntu-latest", "go-test.json"), strings.Join([]string{
		`{"Action":"start","Package":"` + module + `/internal/a"}`,
		`{"Action":"fail","Package":"` + module + `/internal/a","Test":"TestUnitX"}`,
		`{"Action":"fail","Package":"` + module + `/internal/a"}`,
		`{"Action":"pass","Package":"` + module + `/internal/ok"}`,
		`{"Action":"fail","Package":"` + module + `/internal/b"}`,
		"# a linker message that is no event",
	}, "\n"))
	write(t, filepath.Join(results, "results-unit-windows-latest", "go-test.json"),
		`{"Action":"fail","Package":"`+module+`/internal/b"}`+"\n")
	write(t, filepath.Join(results, "results-native", "acceptance.log"), strings.Join([]string{
		"--- FAIL: TestAccContract (1.00s)",
		"FAIL",
		"FAIL\t" + module + "/internal/c\t12.3s",
		"FAIL\t" + module + "/internal/d [build failed]",
		"ok  \t" + module + "/internal/ok\t1.0s",
	}, "\n"))
	write(t, filepath.Join(results, "results-accept-core", misses.CucumberFile), `[
		{"uri":"features/a/x.feature","elements":[{"steps":[{"result":{"status":"failed"}}]}]},
		{"uri":"features/a/y.feature","elements":[{"steps":[{"result":{"status":"passed"}},{"result":{"status":"undefined"}}]}]},
		{"uri":"test/acceptance/features/a/z.feature","elements":[{"steps":[{"result":{"status":"failed"}}]}]},
		{"uri":"features/a/ok.feature","elements":[{"steps":[{"result":{"status":"passed"}}]}]}]`)
	return plans, results
}

// A failure a grouped plan selected is listed with that plan; one no plan
// selected is a miss, wherever and however often it failed.
func TestUnitBuildFindsEveryFailureAndItsSelection(t *testing.T) {
	plans, results := fixture(t)
	r, err := misses.Build(plans, results)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Plans, []string{"pr-1", "pr-2"}) {
		t.Errorf("plans = %v", r.Plans)
	}
	got := map[string]misses.Failure{}
	for _, f := range r.Failures {
		got[f.Kind+":"+f.Name] = f
	}
	want := map[string][]string{
		"package:" + module + "/internal/a": {"pr-1"},
		"package:" + module + "/internal/b": {},
		"package:" + module + "/internal/c": {"pr-2"},
		"package:" + module + "/internal/d": {},
		"feature:features/a/x.feature":      {"pr-1"},
		"feature:features/a/y.feature":      {},
		"feature:features/a/z.feature":      {},
	}
	if len(got) != len(want) {
		t.Errorf("failures = %+v", r.Failures)
	}
	for key, by := range want {
		if f, ok := got[key]; !ok || !slices.Equal(f.SelectedBy, by) {
			t.Errorf("%s = %+v, want selected by %v", key, f, by)
		}
	}
	if b := got["package:"+module+"/internal/b"]; !slices.Equal(b.Sources, []string{"results-unit-ubuntu-latest", "results-unit-windows-latest"}) {
		t.Errorf("internal/b failed in %v", b.Sources)
	}
	if n := len(r.Misses()); n != 4 {
		t.Errorf("%d misses, want 4", n)
	}
}

func TestUnitBuildEverythingSelectsEveryFailure(t *testing.T) {
	plans, results := fixture(t)
	write(t, filepath.Join(plans, "pr-3.json"), `{"schema":1,"everything":{"rule":"path","detail":"changed go.mod"}}`)
	r, err := misses.Build(plans, results)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(r.Misses()); n != 0 {
		t.Errorf("%d misses beside a plan that selects everything", n)
	}
}

func TestUnitBuildRefusesWhatItCannotRead(t *testing.T) {
	plans, results := fixture(t)
	empty := t.TempDir()
	bad := t.TempDir()
	write(t, filepath.Join(bad, "pr.json"), "{")
	cucumber := t.TempDir()
	write(t, filepath.Join(cucumber, "accept", misses.CucumberFile), "{")
	for name, c := range map[string][2]string{
		"no plans":        {empty, results},
		"missing plans":   {filepath.Join(empty, "none"), results},
		"bad plan":        {bad, results},
		"missing results": {plans, filepath.Join(empty, "none")},
		"bad cucumber":    {plans, cucumber},
	} {
		if _, err := misses.Build(c[0], c[1]); !errors.Is(err, misses.ErrInput) {
			t.Errorf("%s: Build = %v", name, err)
		}
	}
}

func runCommand(t *testing.T, s misses.Settings) (string, error) {
	t.Helper()
	cmd := misses.NewCommand(func(*cobra.Command) (misses.Settings, error) { return s, nil })
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(nil)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

// The command prints the Markdown report, writes the misses as JSON and
// exits 0 whatever failed.
func TestUnitCommandReportsAndWritesTheMisses(t *testing.T) {
	plans, results := fixture(t)
	output := filepath.Join(t.TempDir(), "misses.json")
	out, err := runCommand(t, misses.Settings{Plans: plans, Results: results, Output: output})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### Miss report", "Plans: pr-1, pr-2.", "7 failed; 4 outside", "| `features/a/y.feature` | feature | results-accept-core | **none: a miss** |"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	raw, err := repofiles.Read(t, output)
	if err != nil {
		t.Fatal(err)
	}
	var written []misses.Failure
	if err := json.Unmarshal(raw, &written); err != nil || len(written) != 4 {
		t.Errorf("misses.json = %s, %v", raw, err)
	}

	clean := t.TempDir()
	write(t, filepath.Join(clean, "results-unit", "go-test.json"), `{"Action":"pass","Package":"`+module+`/internal/ok"}`)
	if out, err := runCommand(t, misses.Settings{Plans: plans, Results: clean}); err != nil || !strings.Contains(out, "No package or feature failed.") {
		t.Errorf("a clean run = %q, %v", out, err)
	}
	for name, s := range map[string]misses.Settings{
		"no plans":   {Results: results},
		"no results": {Plans: plans},
	} {
		if _, err := runCommand(t, s); !errors.Is(err, misses.ErrSettings) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := runCommand(t, misses.Settings{Plans: plans, Results: results, Output: filepath.Join(clean, "none", "m.json")}); !errors.Is(err, misses.ErrInput) {
		t.Errorf("unwritable output: %v", err)
	}
	if _, err := runCommand(t, misses.Settings{Plans: clean, Results: results}); !errors.Is(err, misses.ErrInput) {
		t.Errorf("no plans: %v", err)
	}
}

func TestUnitCommandConfirmsOnlyFailuresReproducedInTheSameBaseCohort(t *testing.T) {
	plans, results := fixture(t)
	base := t.TempDir()
	const feature = `[{"uri":"features/a/y.feature","elements":[{"steps":[{"result":{"status":"failed"}}]}]}]`
	const other = `[{"uri":"features/a/z.feature","elements":[{"steps":[{"result":{"status":"failed"}}]}]}]`
	write(t, filepath.Join(base, "results-accept-core", misses.CucumberFile), feature)
	write(t, filepath.Join(base, "results-accept-identity", misses.CucumberFile), other)
	for _, dir := range []string{results, base} {
		write(t, filepath.Join(dir, "results-lab-policies", "result.json"), `{"passed":false}`)
		write(t, filepath.Join(dir, "results-lab-kubernetes", "result.json"), `{"passed":true}`)
	}
	write(t, filepath.Join(plans, "pr-3.json"), `{"schema":1,"suites":{"entries":[{"name":"policies","reasons":["changed"]}]}}`)
	output := filepath.Join(t.TempDir(), "misses.json")
	s := misses.Settings{Plans: plans, Results: results, Output: output, Candidates: true}
	if _, err := runCommand(t, s); err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if raw, err := repofiles.Read(t, output); err != nil || !strings.Contains(string(raw), "features/a/z.feature") {
		t.Fatalf("candidates: %s, %v", raw, err)
	}
	s.Candidates, s.BaseResults = false, base
	out, err := runCommand(t, s)
	if err != nil || !strings.Contains(out, "2 failed features or suites") || strings.Contains(out, "features/a/z.feature") {
		t.Fatalf("confirmed misses: %v\n%s", err, out)
	}
	raw, err := repofiles.Read(t, output)
	if err != nil {
		t.Fatal(err)
	}
	var confirmed []misses.Failure
	if err := json.Unmarshal(raw, &confirmed); err != nil || len(confirmed) != 2 ||
		confirmed[0].Name != "features/a/y.feature" || confirmed[1].Name != "policies" || !slices.Equal(confirmed[1].SelectedBy, []string{"pr-3"}) {
		t.Fatalf("confirmed misses: %s, %v", raw, err)
	}
	write(t, filepath.Join(base, "results-lab-kubernetes", "result.json"), `{}`)
	if _, err := runCommand(t, s); !errors.Is(err, misses.ErrInput) {
		t.Fatalf("malformed base result: %v", err)
	}
}
