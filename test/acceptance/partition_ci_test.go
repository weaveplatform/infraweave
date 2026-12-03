package acceptance

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

type partitionWorkflow struct {
	Jobs map[string]partitionJob `yaml:"jobs"`
}

type partitionJob struct {
	Name            string   `yaml:"name"`
	If              string   `yaml:"if"`
	Needs           []string `yaml:"needs"`
	ContinueOnError bool     `yaml:"continue-on-error"` //nolint:tagliatelle // GitHub Actions field
	Strategy        struct {
		FailFast bool            `yaml:"fail-fast"` //nolint:tagliatelle // GitHub Actions field
		Matrix   partitionMatrix `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []partitionStep `yaml:"steps"`
}

type partitionMatrix struct {
	Partition []string `yaml:"partition"`
	OS        []string `yaml:"os"`
	Include   []struct {
		Partition string `yaml:"partition"`
		Timeout   int    `yaml:"timeout"`
	} `yaml:"include"`
	Expression string
}

func (m *partitionMatrix) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&m.Expression) //nolint:wrapcheck // YAML decoder preserves the workflow location
	}
	type literal partitionMatrix
	return node.Decode((*literal)(m)) //nolint:wrapcheck // YAML decoder preserves the workflow location
}

type partitionStep struct {
	ID              string            `yaml:"id"`
	If              string            `yaml:"if"`
	ContinueOnError bool              `yaml:"continue-on-error"` //nolint:tagliatelle // GitHub Actions field
	Uses            string            `yaml:"uses"`
	Shell           string            `yaml:"shell"`
	Run             string            `yaml:"run"`
	With            map[string]string `yaml:"with"`
	Env             map[string]string `yaml:"env"`
}

func partitionWorkflowAt(t *testing.T, name string) partitionWorkflow {
	t.Helper()
	raw, err := repofiles.Read(t, ".github/workflows/"+name)
	if err != nil {
		t.Fatal(err)
	}
	var workflow partitionWorkflow
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow
}

func samePartitions(t *testing.T, name string, actual, expected []string) {
	t.Helper()
	actual, expected = slices.Clone(actual), slices.Clone(expected)
	slices.Sort(actual)
	slices.Sort(expected)
	if !slices.Equal(actual, expected) {
		t.Errorf("%s partitions=%v, require exactly %v", name, actual, expected)
	}
}

// A valid harness selector is insufficient if no required job actually runs
// it. Keep the registry, CI matrices and aggregate artifact gates in agreement.
func TestUnitCIPartitionsRunAndCollectEveryRegisteredWorkload(t *testing.T) {
	quality := partitionWorkflowAt(t, "quality-gate.yml")
	nightly := partitionWorkflowAt(t, "nightly.yml")
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	var stress []string
	for _, partition := range catalog.Partitions().PullRequest {
		if strings.HasPrefix(partition.Name, "terraform") || partition.Name == "runs" || partition.Name == "run-credentials" {
			stress = append(stress, partition.Name)
		}
	}
	// infraweave-lab matrix prints every partition of the catalogue, which
	// its golden file holds, and only a pull request's plan narrows it.
	if got := quality.Jobs["accept"].Strategy.Matrix.Expression; got != "${{ fromJSON(needs.plan.outputs.accept) }}" {
		t.Errorf("the required acceptance matrix is %q, not the plan job's", got)
	}
	if !slices.ContainsFunc(quality.Jobs["plan"].Steps, func(step partitionStep) bool {
		return step.ID == "plan" && strings.Contains(step.Run, `accept=$("$lab" matrix "${narrow[@]}")`)
	}) {
		t.Error("the plan job does not print the acceptance matrix with infraweave-lab matrix")
	}
	samePartitions(t, "worker stress", nightly.Jobs["stress"].Strategy.Matrix.Partition, stress)
	for _, gate := range []string{"gate", "coverage", "parity"} {
		if !slices.Contains(quality.Jobs[gate].Needs, "accept") {
			t.Errorf("%s does not depend on every acceptance matrix job", gate)
		}
	}
	for _, artifact := range []struct {
		job, key, value string
	}{
		{"accept", "name", "cover-accept-${{ matrix.partition }}"},
		{"accept", "path", "cover/accept"},
		{"coverage", "pattern", "cover-*"},
		{"parity", "pattern", "cover-accept-*"},
	} {
		found := slices.ContainsFunc(quality.Jobs[artifact.job].Steps, func(step partitionStep) bool { return step.With[artifact.key] == artifact.value })
		if !found {
			t.Errorf("%s does not collect every partition artifact via %s=%q", artifact.job, artifact.key, artifact.value)
		}
	}
	if !slices.ContainsFunc(quality.Jobs["accept"].Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `args=(run "$PARTITION"`) && strings.Contains(step.Run, `args+=(--features "$FEATURES")`) &&
			strings.Contains(step.Run, "args+=(--record-features)") && step.Env["FEATURES"] == "${{ matrix.features }}" &&
			step.Env["RECORD"] == "${{ github.event_name == 'merge_group' }}" && step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1"
	}) {
		t.Error("required acceptance does not run the plan's features, record the queue's feature maps or require Docker")
	}
}

func TestUnitCINativeAcceptanceIsRequired(t *testing.T) {
	quality := partitionWorkflowAt(t, "quality-gate.yml")
	if !slices.ContainsFunc(quality.Jobs["native"].Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, "args=(run native") && strings.Contains(step.Run, `args+=(--plan "$RUNNER_TEMP/plan/plan.json")`) &&
			strings.Contains(step.Run, `[ "$EVERYTHING" = false ]`) && strings.Contains(step.Run, "INFRAWEAVE_TEST_READS") &&
			step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1"
	}) {
		t.Error("required native acceptance must run every non-feature TestAcc unless a plan narrows it, record the queue's reads and require Docker")
	}
	for _, name := range []string{"gate", "coverage"} {
		if !slices.Contains(quality.Jobs[name].Needs, "native") {
			t.Errorf("%s can pass without native acceptance", name)
		}
	}
	for _, required := range []struct{ key, value string }{
		{"name", "cover-native"},
		{"path", "cover/native"},
	} {
		if !slices.ContainsFunc(quality.Jobs["native"].Steps, func(step partitionStep) bool {
			return step.With[required.key] == required.value
		}) {
			t.Errorf("native coverage and capture reports are not retained via %s=%s", required.key, required.value)
		}
	}
	raw, err := repofiles.Read(t, "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	_, recipe, ok := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\naccept-native:\n")
	if !ok {
		t.Fatal("missing native acceptance target")
	}
	recipe, _, _ = strings.Cut(recipe, "\n\n")
	for _, required := range []string{"-run '^TestAcc'", "-skip '^TestAccFeatures$$'", "./...", "-timeout 60m", "/native"} {
		if !strings.Contains(recipe, required) {
			t.Errorf("native target omits %s", required)
		}
	}
}

// postgres-next reports and never blocks a merge, so it runs nightly and
// not in the quality gate.
func TestUnitNextPostgresPreservesNativeAndIdentityCoverage(t *testing.T) {
	if _, ok := partitionWorkflowAt(t, "quality-gate.yml").Jobs["postgres-next"]; ok {
		t.Error("the quality gate runs postgres-next, so an upstream PostgreSQL regression fails pull requests")
	}
	nightly := partitionWorkflowAt(t, "nightly.yml")
	samePartitions(t, "next PostgreSQL", nightly.Jobs["postgres-next"].Strategy.Matrix.Partition, []string{"core", "identity", "native"})
	next := nightly.Jobs["postgres-next"]
	if !slices.ContainsFunc(next.Steps, func(step partitionStep) bool {
		return step.Env["INFRAWEAVE_POSTGRES"] == "next" && step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1" &&
			strings.Contains(step.Run, "make accept-native") && strings.Contains(step.Run, "make accept PARTITION=")
	}) {
		t.Error("next PostgreSQL omits an acceptance workload")
	}
}

// Nightly runs what pull requests and the queue never run: postgres-next,
// the map drift check and, on Saturdays, stress. Each failure reaches the
// issue reporter.
func TestUnitNightlyRunsOnlyWhatTheQueueDoesNot(t *testing.T) {
	nightly := partitionWorkflowAt(t, "nightly.yml")
	jobs := make([]string, 0, len(nightly.Jobs))
	for name := range nightly.Jobs {
		jobs = append(jobs, name)
	}
	samePartitions(t, "nightly jobs", jobs, []string{"postgres-next", "maps-drift", "stress", "report", "timings"})
	samePartitions(t, "nightly issue reporter's needs", nightly.Jobs["report"].Needs, []string{"postgres-next", "maps-drift", "stress"})
	if !slices.ContainsFunc(nightly.Jobs["maps-drift"].Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `"$RUNNER_TEMP/bin/infraweave-lab" maps check`) && step.Env["GH_TOKEN"] != ""
	}) {
		t.Error("the nightly does not check main's selection maps for drift")
	}
}

func TestUnitCIRecordsActualTestedRevision(t *testing.T) {
	quality, nightly := partitionWorkflowAt(t, "quality-gate.yml"), partitionWorkflowAt(t, "nightly.yml")
	jobs := map[string]partitionJob{"postgres-next": nightly.Jobs["postgres-next"]}
	for _, name := range []string{"unit", "accept", "native", "fips-unit", "fips-tests"} {
		jobs[name] = quality.Jobs[name]
	}
	for name, job := range jobs {
		if !slices.ContainsFunc(job.Steps, func(step partitionStep) bool {
			return step.Shell == "bash" && (strings.Contains(step.Run, "git rev-parse HEAD") && strings.Contains(step.Run, "HEAD^{tree}") ||
				strings.Contains(step.Run, "python3 .github/fips_gate.py record")) &&
				step.Env["PR_HEAD"] != "" && step.Env["PR_BASE"] != ""
		}) {
			t.Errorf("%s omits Bash-safe source head, base or actual tested checkout/tree provenance", name)
		}
		if !slices.ContainsFunc(job.Steps, func(step partitionStep) bool {
			return strings.HasPrefix(step.With["name"], "validation-") && strings.HasSuffix(step.With["path"], "/validation/revision.json")
		}) {
			t.Errorf("%s does not retain tested-revision provenance", name)
		}
	}
}

func TestUnitCIFIPSUsesCatalogueCompleteSelectorsAndFailClosedAggregate(t *testing.T) {
	workflow := partitionWorkflowAt(t, "quality-gate.yml")
	unit, suites, aggregate := workflow.Jobs["fips-unit"], workflow.Jobs["fips-tests"], workflow.Jobs["fips-only"]
	if !slices.ContainsFunc(workflow.Jobs["plan"].Steps, func(step partitionStep) bool {
		return step.ID == "plan" && strings.Contains(step.Run, `fips=$("$lab" matrix --fips "${narrow[@]}")`)
	}) || !slices.ContainsFunc(unit.Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `make test FIPS=1 PACKAGES="$PACKAGES"`)
	}) {
		t.Error("FIPS unit suite or catalogue producer is missing")
	}
	if suites.Strategy.Matrix.Expression != "${{ fromJSON(needs.plan.outputs.fips) }}" || suites.Strategy.FailFast {
		t.Error("FIPS matrix must execute every selected catalogue job without cancelling siblings")
	}
	samePartitions(t, "FIPS matrix prerequisites", suites.Needs, []string{"plan", "fips-unit"})
	if !strings.Contains(suites.If, "needs.fips-unit.result == 'skipped'") || !strings.Contains(suites.If, "needs.plan.outputs.fips-any == 'true'") {
		t.Errorf("FIPS shards run under %q, so a plan without unit packages may skip them", suites.If)
	}
	if !slices.ContainsFunc(suites.Steps, func(step partitionStep) bool {
		return step.ID == "suite" && strings.Contains(step.Run, "args=(run native --fips") &&
			strings.Contains(step.Run, `args=(run "$PARTITION" --fips`) && strings.Contains(step.Run, `args+=(--features "$FEATURES")`) &&
			step.Env["PARTITION"] == "${{ matrix.partition }}" && step.Env["SHARD"] == "${{ matrix.shard }}" &&
			step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1" && step.Env["INFRAWEAVE_ACCEPT_PROGRESS"] == "1" &&
			strings.Contains(step.Run, "accept_progress.py")
	}) {
		t.Error("FIPS matrix omits native/capture or explicit feature selectors, Docker refusal or progress")
	}
	if aggregate.Name != "fips-only" || aggregate.If != "always()" {
		t.Error("FIPS aggregate must preserve its required name and run after failures/skips")
	}
	samePartitions(t, "FIPS aggregate dependencies", aggregate.Needs, []string{"plan", "fips-unit", "fips-tests"})
	if !slices.Contains(workflow.Jobs["gate"].Needs, "fips-only") || !slices.ContainsFunc(aggregate.Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, "fips_gate.py check") && step.Shell == "bash" &&
			strings.Contains(step.Run, `--unit "$FIPS_UNIT" --everything "$EVERYTHING"`) &&
			step.Env["FIPS_CHILDREN"] == "${{ toJSON(needs) }}" && step.Env["FIPS_MATRIX"] == "${{ needs.plan.outputs.fips }}" &&
			step.Env["FIPS_UNIT"] == "${{ needs.plan.outputs.unit }}" && step.Env["EVERYTHING"] == "${{ needs.plan.outputs.everything }}"
	}) {
		t.Error("Required FIPS gate does not validate child outcomes and complete receipt membership")
	}
	for name, job := range map[string]partitionJob{"fips-unit": unit, "fips-tests": suites} {
		if !slices.ContainsFunc(job.Steps, func(step partitionStep) bool {
			return step.ID == "suite" && step.If == "" && !step.ContinueOnError
		}) {
			t.Errorf("%s can skip or ignore its required suite", name)
		}
		if !slices.ContainsFunc(job.Steps, func(step partitionStep) bool {
			return step.If == "always()" && step.With["if-no-files-found"] == "error" &&
				strings.HasPrefix(step.With["name"], "fips-result-") && strings.Contains(step.With["name"], "github.run_attempt")
		}) {
			t.Errorf("%s can omit its unique bounded execution receipt", name)
		}
	}
	raw, err := repofiles.Read(t, "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{"ACCEPT_FEATURES_ONLY = $(strip $(PARTITION))", "^TestAccFeatures$$,^TestAcc", "./test/acceptance,./...", "ACCEPT_TIMEOUT ?= $(if $(PARTITION),60m,120m)", "PACKAGES ?= ./..."} {
		if !strings.Contains(string(raw), selector) {
			t.Errorf("feature partitions can omit a newly registered catalogue entry or share an unbounded budget: missing %s", selector)
		}
	}
}

// A queue run with a failure reports each failed package or feature that
// no grouped pull request's plan selected, from the results the unit,
// native and partition jobs keep, and never changes the run's result.
func TestUnitCIMergeQueueReportsMisses(t *testing.T) {
	workflow := partitionWorkflowAt(t, "quality-gate.yml")
	for job, artifact := range map[string]string{
		"unit":   "results-unit-${{ matrix.os }}",
		"native": "results-native",
		"accept": "results-accept-${{ matrix.partition }}",
	} {
		if !slices.ContainsFunc(workflow.Jobs[job].Steps, func(step partitionStep) bool {
			return step.With["name"] == artifact && step.If == "always() && github.event_name == 'merge_group'"
		}) {
			t.Errorf("%s does not keep its results for the miss report as %s", job, artifact)
		}
	}
	if !slices.ContainsFunc(workflow.Jobs["unit"].Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `json=(TEST_JSON="$results/go-test.json")`)
	}) {
		t.Error("the queue's unit run does not keep go test's JSON events")
	}
	misses := workflow.Jobs["misses"]
	samePartitions(t, "miss report's needs", misses.Needs, []string{"plan", "unit", "native", "accept"})
	if slices.Contains(workflow.Jobs["gate"].Needs, "misses") {
		t.Error("the required check needs the miss report, which reports and never blocks")
	}
	for _, want := range []string{`plan --base "$commit^" --head "$commit"`, "misses --plans", "--label selector-miss --label area:testing --label bug"} {
		if !slices.ContainsFunc(misses.Steps, func(step partitionStep) bool { return strings.Contains(step.Run, want) }) {
			t.Errorf("the miss report lacks %s", want)
		}
	}
	if !misses.ContinueOnError {
		t.Error("a failing miss report can fail the queue's run")
	}
}

// Every testing workflow's last job writes each job's queue and run time
// to the run's summary, after every other job.
func TestUnitCIWorkflowsReportQueueAndRunTimes(t *testing.T) {
	for _, name := range []string{"quality-gate.yml", "nightly.yml"} {
		workflow := partitionWorkflowAt(t, name)
		timings := workflow.Jobs["timings"]
		var others []string
		for job := range workflow.Jobs {
			if job != "timings" {
				others = append(others, job)
			}
		}
		samePartitions(t, name+" timings' needs", timings.Needs, others)
		if timings.If != "${{ !cancelled() }}" || !slices.ContainsFunc(timings.Steps, func(step partitionStep) bool {
			return step.Uses == "./.github/actions/job-timings"
		}) {
			t.Errorf("%s does not write its jobs' queue and run times after every job", name)
		}
	}
}

// Push to main runs no test, but pull requests and the queue restore the
// Go build caches main saves, so go-caches.yml compiles the unit test
// binaries there, plainly and as certified FIPS builds, without running
// one, and saves the FIPS builds under the prefix the gate restores.
func TestUnitCIWarmsTheBuildCachesOnMain(t *testing.T) {
	raw, err := repofiles.Read(t, ".github/workflows/go-caches.yml")
	if err != nil {
		t.Fatal(err)
	}
	var triggers struct {
		On map[string]struct {
			Branches []string `yaml:"branches"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &triggers); err != nil {
		t.Fatal(err)
	}
	if len(triggers.On) != 2 || !slices.Equal(triggers.On["push"].Branches, []string{"main"}) {
		t.Errorf("go-caches.yml runs on %v, want push to main and dispatch", triggers.On)
	}
	caches := partitionWorkflowAt(t, "go-caches.yml")
	samePartitions(t, "build cache systems", caches.Jobs["go"].Strategy.Matrix.OS, []string{"ubuntu-latest", "macos-latest", "windows-latest"})
	quality := partitionWorkflowAt(t, "quality-gate.yml")
	prefix := func(job partitionJob) string {
		for _, step := range job.Steps {
			if step.ID == "fips_cache" {
				return step.Run
			}
		}
		return ""
	}
	if p := prefix(caches.Jobs["fips"]); p == "" || p != prefix(quality.Jobs["fips-unit"]) {
		t.Errorf("the warmed FIPS cache is named by %q, which fips-unit does not restore", p)
	}
	for name, job := range caches.Jobs {
		compiles := false
		for _, step := range job.Steps {
			if strings.Contains(step.Run, "go test") {
				compiles = true
				if !strings.Contains(step.Run, "-exec true") || !strings.Contains(step.Run, "-race -cover -coverpkg=") {
					t.Errorf("%s runs tests, or compiles them with flags make test does not use: %s", name, step.Run)
				}
			}
		}
		if !compiles {
			t.Errorf("%s compiles no test binary", name)
		}
	}
	if !slices.ContainsFunc(caches.Jobs["fips"].Steps, func(step partitionStep) bool {
		return step.Env["GOFIPS140"] == "certified" && step.Env["GODEBUG"] == "fips140=only" && strings.Contains(step.Run, "go test")
	}) {
		t.Error("the FIPS cache is not built as make test FIPS=1 builds")
	}
}

// The merge queue's ruleset requires the `Quality gate` check on the merge
// commit. A gate that never reports there leaves every queued pull request
// waiting until the check timeout, and a job the queue may skip would let
// the merge commit pass without what pull requests may leave out. Every
// job but the gate, fips-only and the report-only ones runs only as the
// plan selects, and every event but a pull request selects everything.
func TestUnitCIMergeQueueRunsTheFullGate(t *testing.T) {
	raw, err := repofiles.Read(t, ".github/workflows/quality-gate.yml")
	if err != nil {
		t.Fatal(err)
	}
	var triggers struct {
		On map[string]struct {
			Types []string `yaml:"types"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &triggers); err != nil {
		t.Fatal(err)
	}
	title, err := repofiles.Read(t, ".github/workflows/pr-title-validation.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(title), "merge_group:") {
		t.Error("the required title check never reports in the merge queue")
	}
	if _, ok := triggers.On["pull_request"]; !ok {
		t.Error("pull requests no longer run the quality gate")
	}
	if _, ok := triggers.On["push"]; ok {
		t.Error("push to main reruns the quality gate the merge queue ran on the same commit")
	}
	if !slices.Equal(triggers.On["merge_group"].Types, []string{"checks_requested"}) {
		t.Error("the merge queue does not run the quality gate on its merge commits")
	}
	workflow := partitionWorkflowAt(t, "quality-gate.yml")
	gate := workflow.Jobs["gate"]
	if gate.Name != "Quality gate" || gate.If != "always()" {
		t.Errorf("the required check is %q with if %q; the ruleset requires %q reported after any failure", gate.Name, gate.If, "Quality gate")
	}
	conditions := map[string]string{
		"coverage": "github.event_name != 'pull_request'",
		"maps":     "github.event_name == 'merge_group'",
		"misses":   "always() && github.event_name == 'merge_group' && contains(needs.*.result, 'failure')",
		"timings":  "${{ !cancelled() }}",
	}
	for name, job := range workflow.Jobs {
		want, fixed := conditions[name]
		switch {
		case name == "gate" || name == "fips-only" || name == "fips-tests" || job.If == "":
		case fixed && job.If != want:
			t.Errorf("%s runs under %q, want %q", name, job.If, want)
		case !fixed && !strings.HasPrefix(job.If, "needs.plan.outputs."):
			t.Errorf("%s runs under %q, which the plan does not decide, so the queue's run may leave it out", name, job.If)
		}
	}
	for _, name := range []string{"plan", "unit", "accept", "native", "lab-batch", "fips-only", "parity", "coverage", "maps", "images", "server-image"} {
		if !slices.Contains(gate.Needs, name) {
			t.Errorf("the required check passes without %s", name)
		}
	}
	if !slices.ContainsFunc(gate.Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `$event == "pull_request" and $selected[.key] == "false"`)
	}) {
		t.Error("the required check passes a skipped job outside a pull request or one the plan selected")
	}
	if !slices.ContainsFunc(workflow.Jobs["plan"].Steps, func(step partitionStep) bool {
		return step.ID == "plan" && step.Env["EVENT"] == "${{ github.event_name }}" &&
			strings.Contains(step.Run, `if [ "$EVENT" = pull_request ]; then`) &&
			strings.Contains(step.Run, `a '"$EVENT"' run selects everything`)
	}) {
		t.Error("the plan job can narrow a run that is not a pull request's")
	}
	if !slices.ContainsFunc(workflow.Jobs["maps"].Steps, func(step partitionStep) bool {
		return step.With["name"] == "selection-maps-${{ github.sha }}"
	}) {
		t.Error("the merge queue does not publish its selection maps under the merge commit")
	}
	maps := partitionWorkflowAt(t, "selection-maps.yml")
	if !slices.ContainsFunc(maps.Jobs["maps"].Steps, func(step partitionStep) bool {
		return step.With["name"] == "selection-maps-${{ github.sha }}" && step.With["retention-days"] == "90"
	}) {
		t.Error("push to main does not re-publish the queue's selection maps")
	}
	if _, err := os.Stat("../../.github/workflows/auto-merge.yml"); !os.IsNotExist(err) {
		t.Error("auto-merge.yml merges around the merge queue, which a maintainer feeds by hand")
	}
}
