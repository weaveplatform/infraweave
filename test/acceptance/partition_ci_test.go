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
			strings.Contains(step.Run, "args+=(--record-features)") && step.Env["FEATURES"] == "${{ matrix.features }}" && step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1"
	}) {
		t.Error("required acceptance does not run the plan's features, record the feature maps or require Docker")
	}
}

func TestUnitCINativeAcceptanceIsRequired(t *testing.T) {
	quality := partitionWorkflowAt(t, "quality-gate.yml")
	if !slices.ContainsFunc(quality.Jobs["native"].Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, "run native --directory") &&
			step.Env["INFRAWEAVE_TEST_READS"] == "stdout" &&
			step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1"
	}) {
		t.Error("native acceptance must run through the Go lab and record reads")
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

func TestUnitNightlyRunsOnlyChangedInputs(t *testing.T) {
	nightly := partitionWorkflowAt(t, "nightly.yml")
	jobs := make([]string, 0, len(nightly.Jobs))
	for name := range nightly.Jobs {
		jobs = append(jobs, name)
	}
	samePartitions(t, "nightly jobs", jobs, []string{"changes", "postgres-next", "stress", "passed", "report", "timings"})
	for job, output := range map[string]string{"postgres-next": "postgres", "stress": "stress"} {
		if !strings.Contains(nightly.Jobs[job].If, "needs.changes.outputs."+output) {
			t.Errorf("%s runs without a change-selection result", job)
		}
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
				strings.Contains(step.Run, "go run ./tools/infraweave-lab fips-only record")) &&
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
		return strings.Contains(step.Run, `make test FIPS=1 PACKAGES=./...`)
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
			strings.Contains(step.Run, `infraweave-lab" progress`)
	}) {
		t.Error("FIPS matrix omits native/capture or explicit feature selectors, Docker refusal or progress")
	}
	if aggregate.Name != "fips-only" || aggregate.If != "always()" {
		t.Error("FIPS aggregate must preserve its required name and run after failures/skips")
	}
	samePartitions(t, "FIPS aggregate dependencies", aggregate.Needs, []string{"plan", "fips-unit", "fips-tests"})
	if !slices.Contains(workflow.Jobs["gate"].Needs, "fips-only") || !slices.ContainsFunc(aggregate.Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, "fips-only check") && step.Shell == "bash" &&
			strings.Contains(step.Run, `--unit="$FIPS_UNIT" --everything=`) &&
			step.Env["FIPS_CHILDREN"] == "${{ toJSON(needs) }}" && step.Env["FIPS_MATRIX"] == "${{ needs.plan.outputs.fips }}" &&
			step.Env["FIPS_UNIT"] == "${{ needs.plan.outputs.fips-unit }}" && step.Env["EVERYTHING"] == "${{ needs.plan.outputs.everything }}"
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
}

func TestUnitCIPullRequestConfirmsMissesOnTheBase(t *testing.T) {
	workflow := partitionWorkflowAt(t, "quality-gate.yml")
	for job, artifact := range map[string]string{
		"accept":    "results-accept-${{ matrix.partition }}",
		"lab-suite": "results-lab-${{ matrix.suite }}",
	} {
		if !slices.ContainsFunc(workflow.Jobs[job].Steps, func(step partitionStep) bool {
			return step.With["name"] == artifact && step.If == "always()"
		}) {
			t.Errorf("%s does not keep its failure evidence as %s", job, artifact)
		}
	}
	report := workflow.Jobs["misses"]
	samePartitions(t, "miss report dependencies", report.Needs, []string{"plan", "accept", "lab-suite"})
	if slices.Contains(workflow.Jobs["gate"].Needs, "misses") || !report.ContinueOnError {
		t.Error("the report must run independently of the required check")
	}
	for _, want := range []string{`git checkout --detach "$BASE"`, "misses --plans", "--base-results", "--label selector-miss"} {
		if !slices.ContainsFunc(report.Steps, func(step partitionStep) bool { return strings.Contains(step.Run, want) }) {
			t.Errorf("the miss report lacks %s", want)
		}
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

func TestUnitCIPullRequestGatesAndMainPublishes(t *testing.T) {
	raw, err := repofiles.Read(t, ".github/workflows/quality-gate.yml")
	if err != nil {
		t.Fatal(err)
	}
	var triggers struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &triggers); err != nil {
		t.Fatal(err)
	}
	if _, ok := triggers.On["pull_request"]; !ok || len(triggers.On) != 1 {
		t.Errorf("quality gate triggers = %v, want pull_request", triggers.On)
	}
	title, err := repofiles.Read(t, ".github/workflows/pr-title-validation.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(title), "✅ Validate PR Title") || strings.Contains(string(title), "merge_group") {
		t.Error("title validation must retain its required name on pull requests")
	}
	workflow := partitionWorkflowAt(t, "quality-gate.yml")
	gate := workflow.Jobs["gate"]
	if gate.Name != "Quality gate" || gate.If != "always()" {
		t.Errorf("the required check must report after any outcome: %q %q", gate.Name, gate.If)
	}
	for _, name := range []string{"plan", "unit", "accept", "native", "lab-suite", "deployed", "fips-only", "parity", "coverage", "maps", "images", "server-image"} {
		if !slices.Contains(gate.Needs, name) {
			t.Errorf("the required check passes without %s", name)
		}
	}
	if !slices.ContainsFunc(gate.Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `.value.result == "skipped" and $selected[.key] == "false"`)
	}) {
		t.Error("the required gate can pass for a selected job that did not run")
	}
	publish := partitionWorkflowAt(t, "publish.yml")
	for _, artifact := range []string{"coverage-baseline-${{ github.sha }}", "selection-maps-${{ github.sha }}"} {
		if !slices.ContainsFunc(publish.Jobs["publish"].Steps, func(step partitionStep) bool {
			return step.With["name"] == artifact && step.With["retention-days"] == "90"
		}) {
			t.Errorf("publish does not retain %s", artifact)
		}
	}
	if _, err := os.Stat("../../.github/workflows/auto-merge.yml"); !os.IsNotExist(err) {
		t.Error("the maintainer owns squash merges")
	}
}
