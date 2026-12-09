package acceptance

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

type partitionWorkflow struct {
	Jobs map[string]partitionJob `yaml:"jobs"`
}

type partitionJob struct {
	Name            string            `yaml:"name"`
	If              string            `yaml:"if"`
	Needs           jobNeeds          `yaml:"needs"`
	ContinueOnError bool              `yaml:"continue-on-error"` //nolint:tagliatelle // GitHub Actions field
	Permissions     map[string]string `yaml:"permissions"`
	Strategy        struct {
		FailFast bool            `yaml:"fail-fast"` //nolint:tagliatelle // GitHub Actions field
		Matrix   partitionMatrix `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []partitionStep `yaml:"steps"`
}

// jobNeeds is a job's needs, which a workflow writes as a list or, for
// one job, as its name.
type jobNeeds []string

func (n *jobNeeds) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*n = jobNeeds{node.Value}
		return nil
	}
	return node.Decode((*[]string)(n)) //nolint:wrapcheck // YAML decoder preserves the workflow location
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

func workflowAt(t *testing.T, name string) partitionWorkflow {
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
func TestUnitCIParallelJobPartitionsRunAndCollectEveryRegisteredWorkload(t *testing.T) {
	quality := workflowAt(t, "quality-gate.yml")
	nightly := workflowAt(t, "nightly.yml")
	catalog, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	var stress []string
	for _, partition := range catalog.Placement().ParallelJobPartitions {
		if strings.HasPrefix(partition.Name, "terraform") || partition.Name == "runs" || partition.Name == "run-credentials" {
			stress = append(stress, partition.Name)
		}
	}
	// infraweave-lab matrix prints every partition of the catalogue, which
	// its golden file holds, and only a pull request's plan narrows it.
	if got := quality.Jobs["product-feature-acceptance"].Strategy.Matrix.Expression; got != "${{ fromJSON(needs.plan.outputs.parallel-job-partitions) }}" {
		t.Errorf("the required acceptance matrix is %q, not the plan job's", got)
	}
	if !slices.ContainsFunc(quality.Jobs["plan"].Steps, func(step partitionStep) bool {
		return step.ID == "plan" && strings.Contains(step.Run, `"$lab" plan --read "$plan" --format github-output | tee -a "$GITHUB_OUTPUT"`)
	}) {
		t.Error("the plan job does not print the acceptance matrix from the stored plan")
	}
	samePartitions(t, "worker stress", nightly.Jobs["stress"].Strategy.Matrix.Partition, stress)
	for _, gate := range []string{"gate", "coverage", "parity"} {
		if !slices.Contains(quality.Jobs[gate].Needs, "product-feature-acceptance") {
			t.Errorf("%s does not depend on every acceptance matrix job", gate)
		}
	}
	for _, artifact := range []struct {
		job, key, value string
	}{
		{"product-feature-acceptance", "name", "cover-local-machine-product-feature-acceptance-${{ matrix.parallelJobPartition }}"},
		{"product-feature-acceptance", "path", "cover/accept"},
		{"coverage", "pattern", "cover-*"},
		{"parity", "pattern", "cover-local-machine-product-feature-acceptance-*"},
	} {
		found := slices.ContainsFunc(quality.Jobs[artifact.job].Steps, func(step partitionStep) bool { return step.With[artifact.key] == artifact.value })
		if !found {
			t.Errorf("%s does not collect every partition artifact via %s=%q", artifact.job, artifact.key, artifact.value)
		}
	}
	if !slices.ContainsFunc(quality.Jobs["product-feature-acceptance"].Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `run --hosting-environment local-machine --capability-profile product-feature-acceptance \`+"\n") &&
			strings.Contains(step.Run, `--parallel-job-partition "$PARTITION" --directory "$RUNNER_TEMP/lab"`+"\n") &&
			step.Env["PARTITION"] == "${{ matrix.parallelJobPartition }}" && step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1"
	}) {
		t.Error("required acceptance does not run its whole parallel job partition or require Docker")
	}
	// "-features" matches --features and every flag that ends in it.
	for _, step := range quality.Jobs["product-feature-acceptance"].Steps {
		if strings.Contains(step.Run, "-features") || step.Env["FEATURES"] != "" ||
			strings.HasPrefix(step.With["name"], "features-") {
			t.Errorf("required acceptance narrows its parallel job partition to features or records a feature map: %+v", step)
		}
	}
}

func TestUnitCIGoAcceptancePackagesAreRequired(t *testing.T) {
	quality := workflowAt(t, "quality-gate.yml")
	if !slices.ContainsFunc(quality.Jobs["go-acceptance-packages"].Steps, func(step partitionStep) bool {
		run := `"$RUNNER_TEMP/bin/infraweave-lab" run --hosting-environment local-machine ` +
			`--capability-profile go-acceptance-packages --directory "$RUNNER_TEMP/lab"`
		return strings.Contains(step.Run, run) &&
			!strings.Contains(step.Run, "--plan") &&
			strings.Contains(step.Run, "INFRAWEAVE_TEST_READS") &&
			step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1"
	}) {
		t.Error("required native acceptance must run every non-feature TestAcc, record the queue's reads and require Docker")
	}
	for _, name := range []string{"gate", "coverage"} {
		if !slices.Contains(quality.Jobs[name].Needs, "go-acceptance-packages") {
			t.Errorf("%s can pass without go-acceptance-packages", name)
		}
	}
	for _, required := range []struct{ key, value string }{
		{"name", "cover-local-machine-go-acceptance-packages"},
		{"path", "cover/go-acceptance-packages"},
	} {
		if !slices.ContainsFunc(quality.Jobs["go-acceptance-packages"].Steps, func(step partitionStep) bool {
			return step.With[required.key] == required.value
		}) {
			t.Errorf("native coverage and capture reports are not retained via %s=%s", required.key, required.value)
		}
	}
	raw, err := repofiles.Read(t, "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	_, recipe, ok := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\naccept-go-packages:\n")
	if !ok {
		t.Fatal("missing go-acceptance-packages target")
	}
	recipe, _, _ = strings.Cut(recipe, "\n\n")
	if !strings.Contains(recipe, "$(LAB) run --hosting-environment local-machine --capability-profile go-acceptance-packages") {
		t.Errorf("accept-go-packages runs %q, not infraweave-lab's run of go-acceptance-packages", recipe)
	}
}

// postgres-next reports and never blocks a merge, so it runs nightly and
// not in the quality gate.
func TestUnitNextPostgresPreservesNativeAndIdentityCoverage(t *testing.T) {
	if _, ok := workflowAt(t, "quality-gate.yml").Jobs["postgres-next"]; ok {
		t.Error("the quality gate runs postgres-next, so an upstream PostgreSQL regression fails pull requests")
	}
	nightly := workflowAt(t, "nightly.yml")
	samePartitions(t, "next PostgreSQL", nightly.Jobs["postgres-next"].Strategy.Matrix.Partition, []string{"core", "identity", "native"})
	next := nightly.Jobs["postgres-next"]
	if !slices.ContainsFunc(next.Steps, func(step partitionStep) bool {
		return step.Env["INFRAWEAVE_POSTGRES"] == "next" && step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1" &&
			strings.Contains(step.Run, "make accept-go-packages") && strings.Contains(step.Run, "make accept PARALLEL_JOB_PARTITION=")
	}) {
		t.Error("next PostgreSQL omits an acceptance workload")
	}
}

// Nightly runs what pull requests never run: postgres-next and, on
// Saturdays, stress, after the change check that decides whether each has
// something to run. publish checks the maps, so no map drift job runs.
// Each failure, the change check's included, reaches the issue reporter.
func TestUnitNightlyRunsOnlyWhatPullRequestsDoNot(t *testing.T) {
	nightly := workflowAt(t, "nightly.yml")
	jobs := make([]string, 0, len(nightly.Jobs))
	for name := range nightly.Jobs {
		jobs = append(jobs, name)
	}
	samePartitions(t, "nightly jobs", jobs, []string{"changed", "postgres-next", "stress", "report", "timings"})
	samePartitions(t, "nightly issue reporter's needs", nightly.Jobs["report"].Needs, []string{"changed", "postgres-next", "stress"})
}

func TestUnitCIRecordsActualTestedRevision(t *testing.T) {
	quality, nightly := workflowAt(t, "quality-gate.yml"), workflowAt(t, "nightly.yml")
	jobs := map[string]partitionJob{"postgres-next": nightly.Jobs["postgres-next"]}
	for _, name := range []string{"unit", "product-feature-acceptance", "go-acceptance-packages", "fips-unit", "fips-tests"} {
		jobs[name] = quality.Jobs[name]
	}
	for name, job := range jobs {
		if !slices.ContainsFunc(job.Steps, func(step partitionStep) bool {
			return step.Shell == "bash" && (strings.Contains(step.Run, "git rev-parse HEAD") && strings.Contains(step.Run, "HEAD^{tree}") ||
				strings.Contains(step.Run, `"$RUNNER_TEMP/bin/infraweave-lab" fips-gate record`)) &&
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
	workflow := workflowAt(t, "quality-gate.yml")
	unit, suites, aggregate := workflow.Jobs["fips-unit"], workflow.Jobs["fips-tests"], workflow.Jobs["fips-only"]
	if !slices.ContainsFunc(workflow.Jobs["plan"].Steps, func(step partitionStep) bool {
		return step.ID == "plan" && strings.Contains(step.Run, `"$lab" plan --read "$plan" --format github-output | tee -a "$GITHUB_OUTPUT"`)
	}) || !slices.ContainsFunc(unit.Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, "make test FIPS=1\n")
	}) {
		t.Error("FIPS unit suite or catalogue producer is missing")
	}
	if suites.Strategy.Matrix.Expression != "${{ fromJSON(needs.plan.outputs.fips-parallel-job-partitions) }}" || suites.Strategy.FailFast {
		t.Error("FIPS matrix must execute every selected catalogue job without cancelling siblings")
	}
	samePartitions(t, "FIPS matrix prerequisites", suites.Needs, []string{"plan"})
	if unit.If != "needs.plan.outputs.fips == 'true'" || suites.If != "needs.plan.outputs.fips-parallel-job-partitions-any == 'true'" {
		t.Errorf("fips-unit runs under %q and the shards under %q, not as the plan's FIPS verdict selects", unit.If, suites.If)
	}
	if !slices.ContainsFunc(suites.Steps, func(step partitionStep) bool {
		return step.ID == "suite" && strings.Contains(step.Run, "args=(run --hosting-environment local-machine --capability-profile go-acceptance-packages --fips") &&
			strings.Contains(step.Run, `args=(run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition "$PARTITION"`) &&
			!strings.Contains(step.Run, "--features") && step.Env["FEATURES"] == "" &&
			step.Env["PARTITION"] == "${{ matrix.parallelJobPartition }}" && step.Env["SHARD"] == "${{ matrix.shard }}" &&
			step.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1" && step.Env["INFRAWEAVE_ACCEPT_PROGRESS"] == "1" &&
			strings.Contains(step.Run, `"$RUNNER_TEMP/bin/infraweave-lab" progress test/acceptance/out &`)
	}) {
		t.Error("FIPS matrix omits native/capture or whole parallel job partition selectors, Docker refusal or progress")
	}
	if aggregate.Name != "fips-only" || aggregate.If != "always()" {
		t.Error("FIPS aggregate must preserve its required name and run after failures/skips")
	}
	samePartitions(t, "FIPS aggregate dependencies", aggregate.Needs, []string{"plan", "fips-unit", "fips-tests"})
	if !slices.Contains(workflow.Jobs["gate"].Needs, "fips-only") || !slices.ContainsFunc(aggregate.Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `"$RUNNER_TEMP/bin/infraweave-lab" fips-gate check`) && step.Shell == "bash" &&
			strings.Contains(step.Run, `--unit="$FIPS_UNIT" --everything="$EVERYTHING"`) &&
			step.Env["FIPS_CHILDREN"] == "${{ toJSON(needs) }}" && step.Env["FIPS_MATRIX"] == "${{ needs.plan.outputs.fips-parallel-job-partitions }}" &&
			step.Env["FIPS_UNIT"] == "${{ needs.plan.outputs.fips }}" && step.Env["EVERYTHING"] == "${{ needs.plan.outputs.everything }}"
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
	for _, selector := range []string{
		"--parallel-job-partition $(PARALLEL_JOB_PARTITION) $(LAB_FIPS)", "$(LAB) matrix",
		"$(LAB) run --hosting-environment local-machine --capability-profile go-acceptance-packages $(LAB_FIPS)", "PACKAGES ?= ./...",
	} {
		if !strings.Contains(string(raw), selector) {
			t.Errorf("feature partitions can omit a newly registered catalogue entry or share an unbounded budget: missing %s", selector)
		}
	}
}

// A pull request whose parallel job partition or local-machine capability
// profile fails reruns each failed feature on its base, from the
// cucumber.json and result.json those jobs keep after any failure. A
// feature that fails there too is a confirmed miss: the report opens a
// selector-miss issue saying main is red and the selector is to be fixed,
// uploads no misses and reads no maps, stops when a newer push superseded the run, and never changes the run's
// result.
func TestUnitCIPullRequestReportsConfirmedMisses(t *testing.T) {
	workflow := workflowAt(t, "quality-gate.yml")
	for job, artifact := range map[string]string{
		"product-feature-acceptance":       "results-local-machine-product-feature-acceptance-${{ matrix.parallelJobPartition }}",
		"local-machine-capability-profile": "evidence-local-machine-${{ matrix.capabilityProfile }}",
		"deployed-server-journeys":         "evidence-local-machine-deployed-server-journeys",
	} {
		if !slices.ContainsFunc(workflow.Jobs[job].Steps, func(step partitionStep) bool {
			return step.With["name"] == artifact && (step.If == "always()" || step.If == "${{ !cancelled() }}") &&
				strings.Contains(step.With["path"], "result.json")
		}) {
			t.Errorf("%s does not keep its cucumber report and result.json after a failure as %s", job, artifact)
		}
	}
	misses := workflow.Jobs["misses"]
	samePartitions(t, "miss report's needs", misses.Needs, []string{"product-feature-acceptance", "local-machine-capability-profile", "deployed-server-journeys"})
	if slices.Contains(workflow.Jobs["gate"].Needs, "misses") {
		t.Error("the required check needs the miss report, which reports and never blocks")
	}
	for _, want := range []string{
		`gh api "repos/$GH_REPO/pulls/$NUMBER" --jq .head.sha`,
		"misses rerun --results",
		`git worktree add --detach "$base" "$BASE"`,
		`profile=$(jq -r '.capabilityProfile // empty' <<<"$rerun")`,
		`partition=$(jq -r '.parallelJobPartition // empty' <<<"$rerun")`,
		"The rerun names no capability profile; no rerun.",
		`args+=(--parallel-job-partition "$partition")`,
		`args=(run --hosting-environment "$hosting_environment" --capability-profile "$capability_profile"`,
		"misses --results",
		"--base-results",
		"--label selector-miss --label area:testing --label bug",
		"main is red, and no plan selected the feature for the change that broke it: fix the selector so that change selects it.",
	} {
		if !slices.ContainsFunc(misses.Steps, func(step partitionStep) bool { return strings.Contains(step.Run, want) }) {
			t.Errorf("the miss report lacks %s", want)
		}
	}
	for _, step := range misses.Steps {
		if strings.HasPrefix(step.With["name"], "selector-misses-") || strings.Contains(step.Run, "maps fetch") || strings.Contains(step.Run, "--maps") ||
			strings.Contains(step.Run, "since") || strings.Contains(step.Run, ".paths") {
			t.Errorf("the miss report uploads its misses, reads main's maps or names paths: %+v", step)
		}
	}
	if _, ok := misses.Permissions["actions"]; ok {
		t.Error("the miss report asks for actions permission, which only a maps fetch needs")
	}
	if !misses.ContinueOnError {
		t.Error("a failing miss report can fail the pull request's run")
	}
}

// Every testing workflow's last job writes each job's queue and run time
// to the run's summary, after every other job.
func TestUnitCIWorkflowsReportQueueAndRunTimes(t *testing.T) {
	for _, name := range []string{"quality-gate.yml", "nightly.yml"} {
		workflow := workflowAt(t, name)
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

// There is no merge queue: the ruleset requires a branch up to date with
// main, so a pull request's run tests the tree that lands and is the only
// gating run, and a push to main publishes what it recorded. The required
// check reports after any failure and passes a skipped job only when the
// plan selected nothing for it; coverage and maps run on every pull request
// whose jobs passed, and every other job but fips-only and the report-only
// ones runs as the plan selects.
func TestUnitCIPullRequestRunIsTheOnlyGate(t *testing.T) {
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
		t.Errorf("the quality gate runs on %v; want pull requests alone", slices.Sorted(maps.Keys(triggers.On)))
	}
	title, err := repofiles.Read(t, ".github/workflows/pr-title-validation.yml")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(title), "merge_group") {
		t.Error("the title check still reports to a merge queue")
	}
	workflow := workflowAt(t, "quality-gate.yml")
	gate := workflow.Jobs["gate"]
	if gate.Name != "Quality gate" || gate.If != "always()" {
		t.Errorf("the required check is %q with if %q; the ruleset requires %q reported after any failure", gate.Name, gate.If, "Quality gate")
	}
	passed := "${{ !cancelled() && !contains(needs.*.result, 'failure') }}"
	conditions := map[string]string{
		"coverage": passed,
		"maps":     passed,
		"misses":   "${{ !cancelled() && contains(needs.*.result, 'failure') }}",
		"timings":  "${{ !cancelled() }}",
	}
	for name, job := range workflow.Jobs {
		want, fixed := conditions[name]
		switch {
		case name == "gate" || name == "fips-only" || job.If == "":
		case fixed && job.If != want:
			t.Errorf("%s runs under %q, want %q", name, job.If, want)
		case !fixed && !strings.HasPrefix(job.If, "needs.plan.outputs."):
			t.Errorf("%s runs under %q, which the plan does not decide", name, job.If)
		}
	}
	for _, name := range []string{
		"plan", "unit", "product-feature-acceptance", "go-acceptance-packages", "local-machine-capability-profile",
		"deployed-server-journeys", "fips-only", "parity", "coverage", "maps", "images", "server-image",
	} {
		if !slices.Contains(gate.Needs, name) {
			t.Errorf("the required check passes without %s", name)
		}
	}
	if !slices.ContainsFunc(gate.Steps, func(step partitionStep) bool {
		return strings.Contains(step.If, "needs.coverage.result == 'success'") && strings.Contains(step.If, "needs.maps.result == 'success'") &&
			!strings.Contains(step.If, "needs.coverage.result == 'skipped'") && !strings.Contains(step.If, "needs.maps.result == 'skipped'") &&
			!strings.Contains(step.If, "event")
	}) {
		t.Error("the required check passes a skipped coverage or maps job, or a job the plan selected")
	}
	if !slices.ContainsFunc(workflow.Jobs["plan"].Steps, func(step partitionStep) bool {
		return step.ID == "plan" && strings.Contains(step.Run, `"$lab" plan --head "$GITHUB_SHA" > "$plan"`)
	}) {
		t.Error("the plan job does not plan the pull request's merge commit")
	}
	if !slices.ContainsFunc(workflow.Jobs["maps"].Steps, func(step partitionStep) bool {
		return step.With["name"] == "selection-maps-${{ github.sha }}" && step.With["retention-days"] == "90"
	}) {
		t.Error("a pull request's run does not keep its selection maps under its merge commit for main to publish")
	}
	coverage := workflow.Jobs["coverage"]
	for _, want := range []struct {
		what  string
		check func(partitionStep) bool
	}{
		{"checks out the whole history its baseline's entries are checked against", func(s partitionStep) bool {
			return strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["fetch-depth"] == "0"
		}},
		{"merges the run's coverage with the baseline main published beside the plan's maps", func(s partitionStep) bool {
			return strings.Contains(s.Run, `"$lab" baseline fetch -o "$RUNNER_TEMP/main-baseline" "$maps"`) &&
				strings.Contains(s.Run, `"$lab" baseline merge -o "$RUNNER_TEMP/coverage-baseline" --commit "$GITHUB_SHA" "${base[@]}"`) &&
				strings.Contains(s.Run, `--cover cover "$RUNNER_TEMP/run"`)
		}},
		{"enforces the gate over the merged coverage", func(s partitionStep) bool { return s.Run == "make cover" }},
		{"keeps the merged baseline under the merge commit for main to publish", func(s partitionStep) bool {
			return s.With["name"] == "coverage-baseline-${{ github.sha }}" && s.With["retention-days"] == "90"
		}},
	} {
		if !slices.ContainsFunc(coverage.Steps, want.check) {
			t.Errorf("the coverage job no longer %s", want.what)
		}
	}
	if !slices.Contains(coverage.Needs, "plan") {
		t.Error("the coverage job does not read the plan's maps commit")
	}
	publish := workflowAt(t, "selection-maps.yml")
	if !slices.ContainsFunc(publish.Jobs["maps"].Steps, func(step partitionStep) bool {
		return step.With["name"] == "selection-maps-${{ github.sha }}" && step.With["retention-days"] == "90"
	}) {
		t.Error("push to main does not re-publish the queue's selection maps")
	}
	if _, err := os.Stat("../../.github/workflows/auto-merge.yml"); !os.IsNotExist(err) {
		t.Error("auto-merge.yml merges a pull request no maintainer merged")
	}
}

// deployed-server-journeys runs when the plan selects it, on a job of its
// own that uploads its coverage, the server's included, for the coverage
// job to merge, and the required
// check passes without it only when the plan did not select it.
func TestUnitCIDeployedJobFeedsTheCoverageGateAndTheMaps(t *testing.T) {
	workflow := workflowAt(t, "quality-gate.yml")
	deployed := workflow.Jobs["deployed-server-journeys"]
	if deployed.If != "needs.plan.outputs.deployed-server-journeys == 'true'" || !slices.Equal(deployed.Needs, []string{"plan"}) {
		t.Errorf("the deployed job runs under %q after %v", deployed.If, deployed.Needs)
	}
	if !slices.ContainsFunc(deployed.Steps, func(s partitionStep) bool {
		return s.ID == "suite" && strings.Contains(s.Run, "run --hosting-environment local-machine --capability-profile deployed-server-journeys") &&
			strings.Contains(s.Run, `--fips --directory "$RUNNER_TEMP/infraweave-deployed"`)
	}) {
		t.Error("the deployed job does not run the deployed capability profile under FIPS")
	}
	for _, s := range deployed.Steps {
		if strings.Contains(s.Run, "-features") || strings.HasPrefix(s.With["name"], "features-") {
			t.Errorf("the deployed job records or uploads a feature map: %+v", s)
		}
	}
	if !slices.ContainsFunc(deployed.Steps, func(s partitionStep) bool {
		return s.If == "always()" && strings.Contains(s.Run, `down --directory "$RUNNER_TEMP/infraweave-deployed"`)
	}) {
		t.Error("the deployed job does not remove what a cancelled run left")
	}
	// The baseline resolves a cover- artifact's name exactly against the
	// capability profiles' IDs, so the artifact carries the deployed one's.
	for _, artifact := range []string{"cover-local-machine-deployed-server-journeys"} {
		if !slices.ContainsFunc(deployed.Steps, func(s partitionStep) bool {
			return s.With["name"] == artifact && s.If == "steps.suite.outcome == 'success'"
		}) {
			t.Errorf("the deployed job does not upload %s after a passing run", artifact)
		}
	}
	for _, job := range []string{"coverage", "maps", "gate"} {
		if !slices.Contains(workflow.Jobs[job].Needs, "deployed-server-journeys") {
			t.Errorf("%s does not wait for the deployed suite", job)
		}
	}
	if !slices.ContainsFunc(workflow.Jobs["gate"].Steps, func(s partitionStep) bool {
		return strings.Contains(s.If, "needs.deployed-server-journeys.result == 'skipped' && fromJSON(needs.plan.outputs.skippable || '{}')['deployed-server-journeys']")
	}) {
		t.Error("the required check passes a skipped deployed job the plan selected")
	}
	if !slices.ContainsFunc(workflow.Jobs["plan"].Steps, func(s partitionStep) bool {
		return s.ID == "plan" && strings.Contains(s.Run, `"$lab" plan --read "$plan" --format github-output | tee -a "$GITHUB_OUTPUT"`)
	}) {
		t.Error("the plan does not decide the deployed job from its capability profiles")
	}
}
