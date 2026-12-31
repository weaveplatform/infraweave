package testselection

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

func embedded(t *testing.T) *capabilityprofile.Catalog {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func selects(names ...string) []Entry {
	entries := make([]Entry, 0, len(names))
	for _, n := range names {
		entries = append(entries, Entry{Name: n, Reasons: []string{"changed"}})
	}
	return entries
}

func nothingSelection() *Selection {
	reasons := []string{}
	return &Selection{
		Schema: Schema, Base: "base", Head: "head",
		FIPS: Verdict{Reasons: reasons, Reason: "no crypto"},
		Go: Go{
			Tests: Tests{Mode: TestsNone, Packages: []string{}, Systems: []string{}, Reasons: reasons, Reason: "no input"},
			Build: Verdict{Reasons: reasons, Reason: "no input"},
			Lint:  Verdict{Reasons: reasons, Reason: "no input"},
		},
		Features: FeaturesSection{ParallelJobPartitions: []Entry{}, Reason: "no feature"},
		Checks: Checks{
			Workflows: Verdict{Reasons: reasons, Reason: "no workflow"}, Reference: Verdict{Reasons: reasons, Reason: "no reference"},
			Generated: Verdict{Reasons: reasons, Reason: "no generated input"},
		},
	}
}

func values(t *testing.T, p *Selection) map[string]string {
	t.Helper()
	outs, err := p.Outputs(embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(outs))
	m := map[string]string{}
	for i, o := range outs {
		got[i], m[o.Name] = o.Name, o.Value
	}
	if !slices.Equal(got, OutputNames) {
		t.Fatalf("outputs %v, want %v", got, OutputNames)
	}
	return m
}

func skippable(t *testing.T, raw string) map[string]bool {
	t.Helper()
	var m map[string]bool
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("skippable %q: %v", raw, err)
	}
	want := 0
	for _, g := range GateJobs {
		if g.Output != "" {
			want++
		}
	}
	if len(m) != want {
		t.Errorf("skippable has %d keys, want one per gate job with an output (%d): %s", len(m), want, raw)
	}
	return m
}

func TestUnitOutputsFollowTheContract(t *testing.T) {
	t.Parallel()
	one := nothingSelection()
	one.Features.ParallelJobPartitions = selects("core")
	one.Go.Tests = Tests{Mode: TestsAll, Packages: []string{"./..."}, Systems: []string{"linux", "darwin", "windows"}, Acceptance: true, Reasons: []string{"changed"}}
	one.Records = Records{Coverage: true, Reads: true}
	maps := "abc123"
	one.Maps = &maps
	got := values(t, one)
	for name, want := range map[string]string{
		"everything": "false", "maps": "abc123",
		"parallel-job-partitions":     `{"include":[{"shard":"core","capabilityProfile":"product-feature-acceptance","parallelJobPartition":"core","timeout":75}]}`,
		"parallel-job-partitions-any": "true", "fips": "false", "fips-parallel-job-partitions": `{"include":[]}`, "fips-parallel-job-partitions-any": "false",
		"capability-profiles": `{"include":[]}`, "capability-profiles-any": "false", "deployed-server-journeys": "false",
		"runner-images": `{"include":[]}`, "runner-images-any": "false", "server-image": "false", "worker-image": "false",
		"go-tests": "true", "go-build": "false", "go-lint": "false",
		"go-tests-mode": "all", "go-tests-packages": "./...", "unit-systems": `["ubuntu-latest","macos-latest","windows-latest"]`, "go-acceptance": "true",
		"workflows": "false", "reference": "false", "generated": "false",
		"records-coverage": "true", "records-reads": "true", "class": "", "release-pull-request": "false",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
	if all, err := json.Marshal(UnitSystems()); err != nil || got["unit-systems"] != string(all) {
		t.Errorf("unit-systems of a test selection running every package = %s; UnitSystems, which the publish workflow saves caches for, = %s, %v", got["unit-systems"], all, err)
	}
	if strings.Contains(got["parallel-job-partitions"], "features") {
		t.Error("a shard lists features")
	}
	s := skippable(t, got["skippable"])
	for job, want := range map[string]bool{
		"unit": false, "go-acceptance-packages": false, "product-feature-acceptance": false, "lint": true, "workflows": true, "reference": true,
		"generated": true, "parity": true, "images": true, "worker-artifacts": true, "server-image": true, "coverage": false, "maps": false, "fips-only": true,
	} {
		if s[job] != want {
			t.Errorf("skippable[%s] = %v, want %v", job, s[job], want)
		}
	}
	if _, ok := s["docs"]; ok {
		t.Error("the docs check may be skipped")
	}

	read := nothingSelection()
	read.Go.Tests = Tests{Mode: TestsPackages, Packages: []string{"./api", "./pkg/sdk"}, Systems: []string{"linux"}, Reasons: []string{"reads"}}
	read.Records = Records{Reads: true}
	read.Class, read.ReleasePullRequest = ClassDocumentationOnly, true
	got = values(t, read)
	for name, want := range map[string]string{
		"go-tests": "true", "go-tests-mode": "packages", "go-tests-packages": "./api ./pkg/sdk", "unit-systems": `["ubuntu-latest"]`,
		"go-acceptance": "false", "records-coverage": "false", "records-reads": "true", "class": "documentation-only", "release-pull-request": "true",
	} {
		if got[name] != want {
			t.Errorf("packages: %s = %q, want %q", name, got[name], want)
		}
	}
	s = skippable(t, got["skippable"])
	for job, want := range map[string]bool{"unit": false, "go-acceptance-packages": true, "coverage": true, "maps": false} {
		if s[job] != want {
			t.Errorf("packages: skippable[%s] = %v, want %v", job, s[job], want)
		}
	}

	none := values(t, nothingSelection())
	for name, want := range map[string]string{
		"everything": "false", "maps": "", "parallel-job-partitions": `{"include":[]}`, "parallel-job-partitions-any": "false",
		"go-tests": "false", "capability-profiles": `{"include":[]}`,
		"go-tests-mode": "none", "go-tests-packages": "", "unit-systems": "[]", "go-acceptance": "false",
		"records-coverage": "false", "records-reads": "false",
	} {
		if none[name] != want {
			t.Errorf("nothing: %s = %q, want %q", name, none[name], want)
		}
	}
	for job, ok := range skippable(t, none["skippable"]) {
		if !ok {
			t.Errorf("a test selection selecting nothing does not let %s be skipped", job)
		}
	}

	built := nothingSelection()
	built.Images.Entries = selects(image.TargetWorker, image.RunnerPrefix+"pulumi")
	built.RunnerImages = []runnerimage.Candidate{
		{Kind: "pulumi", Tag: "3.280.0-r4", ID: "pulumi", Version: "3.280.0"},
		{Kind: "pulumi", Tag: "3.200.0-r4", ID: "pulumi-3.200.0", Version: "3.200.0"},
	}
	got = values(t, built)
	for name, want := range map[string]string{
		"runner-images": `{"include":[{"kind":"pulumi","tag":"3.280.0-r4","id":"pulumi","version":"3.280.0"},` +
			`{"kind":"pulumi","tag":"3.200.0-r4","id":"pulumi-3.200.0","version":"3.200.0"}]}`,
		"runner-images-any": "true", "server-image": "false", "worker-image": "true",
	} {
		if got[name] != want {
			t.Errorf("images: %s = %q, want %q", name, got[name], want)
		}
	}
	s = skippable(t, got["skippable"])
	for job, want := range map[string]bool{"images": false, "worker-artifacts": false, "server-image": true} {
		if s[job] != want {
			t.Errorf("images: skippable[%s] = %v, want %v", job, s[job], want)
		}
	}

	other := nothingSelection()
	other.Go.Tests = Tests{Mode: TestsPackages, Packages: []string{"./api"}, Systems: []string{"plan9"}, Reasons: []string{"reads"}}
	if _, err := other.Outputs(embedded(t)); !errors.Is(err, ErrOutput) {
		t.Errorf("tests on a system no runner label runs: %v", err)
	}
}

// Only test selection and the docs check run on every pull request: a gate job added
// without an output would run on a documentation-only pull request too.
func TestUnitOnlyTheSelectionAndTheDocsCheckAlwaysRun(t *testing.T) {
	t.Parallel()
	var always []string
	for _, g := range GateJobs {
		if g.Output == "" {
			always = append(always, g.Job)
		}
	}
	if !slices.Equal(always, []string{"test-selection", "docs"}) {
		t.Errorf("the gate jobs that always run are %v, not test selection and docs", always)
	}
}

func TestUnitOutputsOfASelectionSelectingEverythingAreAllTrueAndComplete(t *testing.T) {
	t.Parallel()
	parts := embedded(t).Placement()
	p := nothingSelection()
	p.Everything = &Everything{Rule: RulePath, Detail: "go.mod changed"}
	for _, q := range parts.ParallelJobPartitions {
		p.Features.ParallelJobPartitions = append(p.Features.ParallelJobPartitions, Entry{Name: q.Name})
	}
	p.CapabilityProfiles.Entries = selects(
		"local-machine/policy-workflows", "local-machine/kubernetes-worker-execution", "local-machine/deployed-server-journeys",
		"local-machine/scim-protocol-compliance",
	)
	p.Images.Entries = selects(allImages()...)
	p.RunnerImages = []runnerimage.Candidate{{Kind: "terraform", Tag: "1.17.3-r13", ID: "terraform", Version: "1.17.3"}}
	p.FIPS = Verdict{Selected: true}
	p.Go.Tests = Tests{Mode: TestsAll, Packages: []string{"./..."}, Systems: []string{"linux", "darwin", "windows"}, Acceptance: true}
	for _, j := range []string{GoBuild, GoLint} {
		p.Go.verdict(j).Selected = true
	}
	for _, c := range CheckNames {
		p.Checks.Check(c).Selected = true
	}
	p.Records = Records{Coverage: true, Reads: true}
	p.ReleasePullRequest = true
	got := values(t, p)
	for _, name := range []string{
		"everything", "parallel-job-partitions-any", "fips", "fips-parallel-job-partitions-any", "capability-profiles-any",
		"deployed-server-journeys", "runner-images-any", "server-image", "worker-image", "go-tests", "go-build", "go-lint", "workflows",
		"reference", "generated", "go-acceptance", "records-coverage", "records-reads", "release-pull-request",
	} {
		if got[name] != "true" {
			t.Errorf("%s = %q, want true", name, got[name])
		}
	}
	count := func(name string) int {
		var m struct {
			Include []json.RawMessage `json:"include"`
		}
		if err := json.Unmarshal([]byte(got[name]), &m); err != nil {
			t.Fatal(err)
		}
		return len(m.Include)
	}
	if n := count("runner-images"); n != len(p.RunnerImages) {
		t.Errorf("%d runner images, want %d", n, len(p.RunnerImages))
	}
	if n := count("parallel-job-partitions"); n != len(parts.ParallelJobPartitions) {
		t.Errorf("%d parallel job partitions, want %d", n, len(parts.ParallelJobPartitions))
	}
	if n := count(
		"fips-parallel-job-partitions",
	); n != len(parts.ParallelJobPartitions)+1 ||
		!strings.HasPrefix(got["fips-parallel-job-partitions"], `{"include":[{"shard":"go-acceptance-packages"`) {
		t.Errorf("fips-parallel-job-partitions lists %d shards: %s", n, got["fips-parallel-job-partitions"])
	}
	if want := `{"include":[{"capabilityProfile":"kubernetes-worker-execution","hostingEnvironment":"local-machine",` +
		`"provisionedTestInfrastructure":"local-k3s-cluster","timeout":30},` +
		`{"capabilityProfile":"policy-workflows","hostingEnvironment":"local-machine",` +
		`"provisionedTestInfrastructure":"local-docker-services","timeout":30},` +
		`{"capabilityProfile":"scim-protocol-compliance","hostingEnvironment":"local-machine",` +
		`"provisionedTestInfrastructure":"local-testcontainers","timeout":30}]}`; got["capability-profiles"] != want {
		t.Errorf("capability-profiles = %s, want %s", got["capability-profiles"], want)
	}
	for job, ok := range skippable(t, got["skippable"]) {
		if ok {
			t.Errorf("a run-everything test selection lets %s be skipped", job)
		}
	}
}

func TestUnitOutputsRefuseAGateJobWithNoOutput(t *testing.T) {
	old := GateJobs
	t.Cleanup(func() { GateJobs = old })
	GateJobs = append(slices.Clone(old), GateJob{"no-such-job", "no-such-output"})
	if _, err := nothingSelection().Outputs(embedded(t)); err == nil {
		t.Error("a gate job reading an output the test selection does not write passed")
	}
}

func TestUnitWriteGitHubOutputRefusesANewline(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := WriteGitHubOutput(&b, []Output{{"a", "1"}, {"b", "x"}}); err != nil || b.String() != "a=1\nb=x\n" {
		t.Errorf("WriteGitHubOutput = %q, %v", b.String(), err)
	}
	for _, o := range []Output{{"a", "1\nb=2"}, {"a\nb", "1"}, {"", "1"}, {"a=b", "1"}} {
		if err := WriteGitHubOutput(&bytes.Buffer{}, []Output{o}); err == nil {
			t.Errorf("%+v was written", o)
		}
	}
}

func TestUnitGitHubSummaryPrintsEverySection(t *testing.T) {
	t.Parallel()
	p := nothingSelection()
	maps := "abc123"
	p.Maps = &maps
	p.Features.ParallelJobPartitions = selects("core", "runs")
	p.CapabilityProfiles.Entries = selects("local-machine/deployed-server-journeys")
	p.Images.Entries = selects(image.TargetServer)
	p.Go.Lint = Verdict{Selected: true, Reasons: []string{"changed"}}
	p.Go.Tests = Tests{Mode: TestsPackages, Packages: []string{"./api"}, Systems: []string{"linux"}, Reasons: []string{"reads"}}
	p.Records = Records{Coverage: true, Reads: true}
	p.Class = ClassReleaseOnly
	outs, err := p.Outputs(embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := WriteGitHubSummary(&b, p, outs); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"### Selection\n\nMaps recorded at abc123.\n\n| Section | Selected |\n|---|---|\n",
		"| parallel job partitions | core, runs |\n", "| capability profiles | local-machine/deployed-server-journeys |\n",
		"| images | server |\n", "| FIPS | not selected: no crypto |\n",
		"| parallel job partition jobs | 2 |\n", "| FIPS shards | 0 |\n", "| local-machine capability profile jobs | 0 |\n",
		"| deployed-server-journeys | true |\n",
		"| go tests | selected |\n", "| go tests mode | packages: ./api on [\"ubuntu-latest\"] |\n", "| go-acceptance-packages | false |\n",
		"| go lint | selected |\n",
		"| check workflows | not selected: no workflow |\n",
		"| check reference | not selected: no reference |\n", "| check generated | not selected: no generated input |\n",
		"| records | coverage true, reads true |\n", "| class | release-only |\n", "| release pull request | false |\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, b.String())
		}
	}

	unrecorded := "def456"
	p.Unrecorded, p.Maps = &unrecorded, nil
	p.Features.ParallelJobPartitions = nil
	b.Reset()
	if err := WriteGitHubSummary(&b, p, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"No pull request run recorded def456; selecting from base.\nMaps recorded at none.\n", "| parallel job partitions | none |\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, b.String())
		}
	}

	p.Everything = &Everything{Rule: RulePath, Detail: "go.mod changed"}
	b.Reset()
	if err := WriteGitHubSummary(&b, p, outs); err != nil || !strings.Contains(b.String(), "Everything runs: path: go.mod changed.\n") {
		t.Errorf("the run-everything summary (%v):\n%s", err, b.String())
	}
}

func TestUnitGateExpressionNamesEveryGateJob(t *testing.T) {
	t.Parallel()
	expr := GateExpression()
	if !strings.HasPrefix(expr, "!(") || !strings.HasSuffix(expr, ")") {
		t.Fatalf("expression %q", expr)
	}
	seen := map[string]bool{}
	for _, g := range GateJobs {
		if seen[g.Job] {
			t.Errorf("gate job %s is listed twice", g.Job)
		}
		seen[g.Job] = true
		if n := strings.Count(expr, "needs."+g.Job+".result == 'success'"); n != 1 {
			t.Errorf("%s has %d success clauses", g.Job, n)
		}
		skip := "needs." + g.Job + ".result == 'skipped'"
		if (g.Output != "") != strings.Contains(expr, skip) {
			t.Errorf("%s (output %q) skip clause mismatch", g.Job, g.Output)
		}
	}
	if n := strings.Count(expr, " && "); n < len(GateJobs)-1 {
		t.Errorf("%d joins for %d jobs", n, len(GateJobs))
	}
}

func readFlags(cmd *cobra.Command) (Settings, error) {
	s, _ := flags(cmd)
	s.Read, _ = cmd.Flags().GetString("read")
	return s, nil
}

func runRead(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewCommand(readFlags, selector(t, t.TempDir()))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func storedSelection(t *testing.T, p *Selection) string {
	t.Helper()
	var b bytes.Buffer
	if err := p.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "test-selection.json")
	if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestUnitSelectionReadRendersAStoredSelection(t *testing.T) {
	t.Parallel()
	p := nothingSelection()
	p.Features.ParallelJobPartitions = selects("core")
	file := storedSelection(t, p)
	out, err := runRead(t, "--read", file, "--format", FormatGitHubOutput)
	if err != nil || !strings.HasPrefix(out, "everything=false\nmaps=\nparallel-job-partitions={") || !strings.Contains(out, "\nparallel-job-partitions-any=true\n") {
		t.Errorf("--read github-output (%v):\n%s", err, out)
	}
	out, err = runRead(t, "--read", file, "--format", FormatGitHubSummary)
	if err != nil || !strings.HasPrefix(out, "### Selection\n") || !strings.Contains(out, "| parallel job partitions | core |\n") {
		t.Errorf("--read github-summary (%v):\n%s", err, out)
	}
	out, err = runRead(t, "--read", file, "--format", FormatText)
	if err != nil || !strings.Contains(out, "base: base\nhead: head\n") {
		t.Errorf("--read text (%v):\n%s", err, out)
	}
	if _, err := runRead(t, "--read", filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing test selection file was read")
	}
}

func TestUnitSelectionReadRefusesSelectionningFlags(t *testing.T) {
	t.Parallel()
	file := storedSelection(t, nothingSelection())
	for _, flag := range []string{"base", "head", "maps", "explain"} {
		_, err := runRead(t, "--read", file, "--"+flag, "x")
		if err == nil || !strings.Contains(err.Error(), "--read and --"+flag) {
			t.Errorf("--read with --%s: %v", flag, err)
		}
	}
}
