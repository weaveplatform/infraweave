package lab

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, &out, &errOut)
	return out.String(), errOut.String(), code
}

// matrix prints every pull request partition, and matrix --fips the
// native shard before them, byte for byte as the golden files hold them.
func TestUnitMatrixMatchesTheGoldenFiles(t *testing.T) {
	for golden, args := range map[string][]string{
		"matrix-partitions.json": {"matrix"},
		"matrix-fips.json":       {"matrix", "--fips"},
	} {
		want, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/testdata", golden))
		if err != nil {
			t.Fatal(err)
		}
		out, errOut, code := run(t, args...)
		if code != 0 || out != string(want) {
			t.Errorf("%v printed %q (%d, %s); want %q", args, out, code, errOut, want)
		}
	}
}

// writePlan writes p as the plan file matrix --plan reads.
func writePlan(t *testing.T, p plan.Plan) string {
	t.Helper()
	p.Schema = plan.Schema
	file := filepath.Join(t.TempDir(), "plan.json")
	var b bytes.Buffer
	if err := p.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// --plan keeps each partition with a selected feature, listing those
// features; under --fips it keeps nothing unless the plan selects FIPS,
// and then native beside those partitions. A plan that selects everything
// keeps every shard.
func TestUnitMatrixKeepsWhatThePlanSelects(t *testing.T) {
	entry := func(name string) plan.Entry { return plan.Entry{Name: name, Reasons: []string{"changed"}} }
	features := plan.FeaturesSection{Partitions: []plan.Partition{
		{Name: "core", Entries: []plan.Entry{entry("features/a/one.feature"), entry("features/a/two.feature")}},
		{Name: "runs", Entries: []plan.Entry{entry("features/runs/r.feature")}},
		{Name: "identity"},
	}}
	narrow := writePlan(t, plan.Plan{
		Features: features,
		FIPS:     plan.Verdict{Selected: true, Reasons: []string{"changed internal/x/x.go, whose package imports crypto/sha256"}},
	})
	out, errOut, code := run(t, "matrix", "--plan", narrow)
	want := `{"include":[{"shard":"runs","partition":"runs","timeout":75,"features":"features/runs/r.feature"},` +
		`{"shard":"core","partition":"core","timeout":75,"features":"features/a/one.feature,features/a/two.feature"}]}` + "\n"
	if code != 0 || out != want {
		t.Errorf("matrix --plan = %q (%d, %s); want %q", out, code, errOut, want)
	}
	out, _, _ = run(t, "matrix", "--fips", "--plan", narrow)
	if !strings.HasPrefix(out, `{"include":[{"shard":"native","partition":"","timeout":75},{"shard":"runs"`) {
		t.Errorf("matrix --fips --plan = %q", out)
	}
	noFIPS := writePlan(t, plan.Plan{Features: features, FIPS: plan.Verdict{Reasons: []string{}, Reason: "no crypto"}})
	if out, _, code := run(t, "matrix", "--fips", "--plan", noFIPS); code != 0 || out != `{"include":[]}`+"\n" {
		t.Errorf("matrix --fips with FIPS not selected = %q (%d)", out, code)
	}
	if out, _, _ := run(t, "matrix", "--plan", noFIPS); out != want {
		t.Errorf("matrix --plan without FIPS = %q", out)
	}
	none := writePlan(t, plan.Plan{FIPS: plan.Verdict{Selected: true, Reasons: []string{"changed"}}})
	if out, _, code := run(t, "matrix", "--plan", none); code != 0 || out != `{"include":[]}`+"\n" {
		t.Errorf("matrix --plan of nothing = %q (%d)", out, code)
	}
	if out, _, code := run(t, "matrix", "--fips", "--plan", none); code != 0 || out != `{"include":[{"shard":"native","partition":"","timeout":75}]}`+"\n" {
		t.Errorf("matrix --fips --plan of FIPS alone = %q (%d)", out, code)
	}
	all := writePlan(t, plan.Plan{Everything: &plan.Everything{Rule: plan.RulePath, Detail: "changed go.mod"}})
	golden, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/testdata", "matrix-fips.json"))
	if err != nil {
		t.Fatal(err)
	}
	if out, _, _ := run(t, "matrix", "--fips", "--plan", all); out != string(golden) {
		t.Errorf("matrix --fips with everything = %q", out)
	}
	t.Setenv("INFRAWEAVE_LAB_MATRIX_PLAN", narrow)
	if out, _, _ := run(t, "matrix"); !strings.Contains(out, `"features":"features/runs/r.feature"`) {
		t.Errorf("INFRAWEAVE_LAB_MATRIX_PLAN is not matrix.plan: %q", out)
	}
	if _, errOut, code := run(t, "matrix", "--plan", filepath.Join(t.TempDir(), "missing.json")); code != 1 || !strings.Contains(errOut, "plan file") {
		t.Errorf("a missing plan: %d %s", code, errOut)
	}
}

func TestUnitSuiteListCoversEverySuite(t *testing.T) {
	c, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	out, _, code := run(t, "suite", "list")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 1+len(c.Suites()) || !strings.HasPrefix(lines[0], "SUITE") {
		t.Fatalf("suite list (%d):\n%s", code, out)
	}
	for i, s := range c.Suites() {
		if fields := strings.Fields(lines[i+1]); fields[0] != s.Name || fields[1] != dash(string(s.Target)) {
			t.Errorf("line %q; want suite %s, target %s", lines[i+1], s.Name, s.Target)
		}
	}
	if !regexp.MustCompile(`(?m)^policies +process +dockerservices +- +@policies +-$`).MatchString(out) {
		t.Errorf("an empty column is not a dash:\n%s", out)
	}
}

func TestUnitSuiteShowPrintsTheTarget(t *testing.T) {
	out, _, code := run(t, "suite", "show", "workers-aws")
	for _, want := range []string{
		"name: workers-aws\n", "target: process\n", "partition: managed-cloud-workers\n", "partitionTags:\n  - '@managed-cloud-workers'\n",
		"platform: aws\n", "roots:\n  - test/terraform/cloud/aws\n", "platformCloud: aws\n", "clouds:\n  - aws\n  - azure\n  - google\n", "  ttlMinutes: 300\n", "digest: ",
	} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("suite show lacks %q (%d):\n%s", want, code, out)
		}
	}
	out, _, _ = run(t, "suite", "show", "vcs")
	if !strings.Contains(out, "optional:\n  - bitbucket-dc\n") || strings.Contains(out, "bounds") {
		t.Errorf("suite show vcs:\n%s", out)
	}
	out, _, _ = run(t, "suite", "show", "native")
	if !strings.Contains(out, "name: native\nkind: packages\npartition: \"\"\ntags: \"\"\nplatform: containers\n") {
		t.Errorf("suite show native:\n%s", out)
	}
	_, errOut, code := run(t, "suite", "show", "nothing")
	if code != 1 || !strings.Contains(errOut, `infraweave-lab: show: unknown suite "nothing"`) {
		t.Errorf("an unknown suite: %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "suite", "show"); code != 1 || !strings.Contains(errOut, "accepts 1 arg") {
		t.Errorf("show without a suite: %d %s", code, errOut)
	}
}

func TestUnitHelpAndVersion(t *testing.T) {
	for _, args := range [][]string{nil, {"suite"}, {"--help"}} {
		if out, _, code := run(t, args...); code != 0 || !strings.Contains(out, "Usage:") {
			t.Errorf("%v: %d\n%s", args, code, out)
		}
	}
	if _, errOut, code := run(t, "nothing"); code != 1 || !strings.HasPrefix(errOut, "infraweave-lab: ") {
		t.Errorf("an unknown command: %d %s", code, errOut)
	}
	saved := os.Args
	t.Cleanup(func() { os.Args = saved })
	os.Args = []string{"infraweave-lab", "matrix", "--config", filepath.Join(t.TempDir(), "missing.yaml")}
	if code := Execute(); code != 1 {
		t.Errorf("Execute with a missing config = %d", code)
	}
}

// settings runs load on a matrix command parsed from args.
func settings(t *testing.T, args ...string) (*Config, error) {
	t.Helper()
	root := NewRoot()
	var got *Config
	var loadErr error
	for _, c := range root.Commands() {
		if c.Name() == "matrix" {
			c.RunE = func(cmd *cobra.Command, _ []string) error {
				got, loadErr = load(cmd)
				return nil
			}
		}
	}
	root.SetArgs(append([]string{"matrix"}, args...))
	root.SetOut(&bytes.Buffer{})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return got, loadErr
}

// Settings take flag > INFRAWEAVE_LAB_* environment > file, and the file
// is decoded strictly.
func TestUnitSettingsPrecedenceAndStrictFile(t *testing.T) {
	dir := t.TempDir()
	file := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	on := file("on.yaml", "fips: true\n")
	if c, err := settings(t); err != nil || c.FIPS {
		t.Errorf("default = %+v, %v", c, err)
	}
	if c, err := settings(t, "--config", on); err != nil || !c.FIPS {
		t.Errorf("file = %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAB_FIPS", "false")
	if c, err := settings(t, "--config", on); err != nil || c.FIPS {
		t.Errorf("environment over file = %+v, %v", c, err)
	}
	if c, err := settings(t, "--config", on, "--fips=true"); err != nil || !c.FIPS {
		t.Errorf("flag over environment = %+v, %v", c, err)
	}
	for name, body := range map[string]string{"unknown.yaml": "fips: true\nsuites: test/lab/suites\n", "broken.yaml": "fips: [\n"} {
		if _, err := settings(t, "--config", file(name, body)); err == nil {
			t.Errorf("%s loaded", name)
		}
	}
	if _, errOut, code := run(t, "suite", "list", "--config", file("bad.yaml", "nothing: 1\n")); code != 1 || !strings.Contains(errOut, "config") {
		t.Errorf("suite list with an unknown key: %d %s", code, errOut)
	}
}

// planSettings runs load on a plan command parsed from args.
func planSettings(t *testing.T, args ...string) (*Config, error) {
	t.Helper()
	root := NewRoot()
	var got *Config
	var loadErr error
	for _, c := range root.Commands() {
		if c.Name() == "plan" {
			c.RunE = func(cmd *cobra.Command, _ []string) error {
				got, loadErr = load(cmd)
				return nil
			}
		}
	}
	root.SetArgs(append([]string{"plan"}, args...))
	root.SetOut(&bytes.Buffer{})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return got, loadErr
}

// plan's settings are the plan section, with the same precedence;
// --explain is no setting, so the strict decode never sees it.
func TestUnitPlanSettings(t *testing.T) {
	dir := t.TempDir()
	file := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	text := file("text.yaml", "plan:\n  format: text\n  maps: /maps\n")
	if c, err := planSettings(t, "--explain", "internal/x"); err != nil || c.Plan.Format != "json" || c.Plan.Base != "" {
		t.Errorf("default = %+v, %v", c, err)
	}
	if c, err := planSettings(t, "--config", text); err != nil || c.Plan.Format != "text" || c.Plan.Maps != "/maps" {
		t.Errorf("file = %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAB_PLAN_FORMAT", "json")
	t.Setenv("INFRAWEAVE_LAB_PLAN_BASE", "origin/release")
	if c, err := planSettings(t, "--config", text); err != nil || c.Plan.Format != "json" || c.Plan.Base != "origin/release" {
		t.Errorf("environment over file = %+v, %v", c, err)
	}
	if c, err := planSettings(t, "--config", text, "--format", "text", "--head", "abc"); err != nil || c.Plan.Format != "text" || c.Plan.Head != "abc" {
		t.Errorf("flag over environment = %+v, %v", c, err)
	}
	if _, err := planSettings(t, "--config", file("unknown.yaml", "plan:\n  explain: x\n")); err == nil {
		t.Error("plan.explain loaded from a file")
	}
	if _, errOut, code := run(t, "plan", "--config", file("bad.yaml", "plan:\n  nothing: 1\n")); code != 1 || !strings.Contains(errOut, "config") {
		t.Errorf("plan with an unknown plan key: %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "plan", "--format", "yaml", "--explain", "x"); code != 1 || !strings.Contains(errOut, `format "yaml"`) {
		t.Errorf("plan --format yaml: %d %s", code, errOut)
	}
}
