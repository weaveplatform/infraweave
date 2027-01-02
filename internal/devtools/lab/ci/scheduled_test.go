package ci

import (
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The tests in this file hold the workflows of the scheduled runs that the
// capability profile files declare, postgres-next, stress and
// vendors-upstream, to running and rerunning what the files name.

func repositoryWorkflows(t *testing.T) *Workflows {
	t.Helper()
	w, err := Load(repofiles.FS(t, ".github/workflows"))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// decides finds the changed job's step that runs infraweave-lab changed
// for job on schedule, returning its command, or "".
func decides(w *Workflow, job, schedule string) string {
	for _, s := range w.Job("changed").Steps {
		if strings.Contains(s.Run, `"$RUNNER_TEMP/bin/infraweave-lab" changed --workflow `+w.File+" --job "+job+" ") &&
			strings.Contains(s.Run, `--output "$GITHUB_OUTPUT" | tee -a "$GITHUB_STEP_SUMMARY"`) &&
			s.Env["GH_TOKEN"] != "" && (schedule == "" || s.If == "github.event.schedule == '"+schedule+"'") {
			return s.Run
		}
	}
	return ""
}

// printsMatrix reports whether the changed job always prints subcommand's
// matrix as its output of that name.
func printsMatrix(w *Workflow, output, subcommand string) bool {
	changed := w.Job("changed")
	return changed.Outputs[output] == "${{ steps."+output+".outputs."+output+" }}" && slices.ContainsFunc(changed.Steps, func(s Step) bool {
		return s.ID == output && s.If == "" &&
			strings.Contains(s.Run, `echo "`+output+`=$("$RUNNER_TEMP/bin/infraweave-lab" matrix `+subcommand+`)" >> "$GITHUB_OUTPUT"`)
	})
}

// fullHistory reports whether the changed job checks out every commit,
// which the diff from the last pass needs.
func fullHistory(w *Workflow) bool {
	return slices.ContainsFunc(w.Job("changed").Steps, func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["fetch-depth"] == "0"
	})
}

// postgres-next runs each night and stress each week only when something
// it covers changed since its last pass, and a dispatched run always runs
// what it asks for. Stress needs no approval, so it names no environment.
func TestUnitNightlyJobsRunOnlyWhenWhatTheyCoverChangedSinceTheirLastPass(t *testing.T) {
	nightly := repositoryWorkflows(t).File("nightly.yml")
	if !fullHistory(nightly) {
		t.Error("the change check lacks the history it diffs")
	}
	postgres := decides(nightly, "postgres=next", "41 3 * * *")
	if !strings.Contains(postgres, "--scheduled-run postgres-next ") {
		t.Errorf("postgres-next's change check does not read what postgresNext declares: %q", postgres)
	}
	if stress := decides(nightly, "stress=true", "17 5 * * 6"); !strings.Contains(stress, "--scheduled-run stress ") {
		t.Errorf("stress's change check does not read what the stress key declares: %q", stress)
	}
	outputs := nightly.Job("changed").Outputs
	for job, dispatch := range map[string]string{"postgres-next": "!inputs.stress", "stress": "inputs.stress"} {
		gated := nightly.Job(job)
		if !slices.Equal(gated.Needs, []string{"changed"}) || gated.If != "needs.changed.outputs."+job+" == 'true'" {
			t.Errorf("%s runs without the change check: needs %v, if %q", job, gated.Needs, gated.If)
		}
		if outputs[job] != "${{ (github.event_name == 'workflow_dispatch' && "+dispatch+") || steps."+job+".outputs.run == 'true' }}" {
			t.Errorf("%s's decision %q does not run every dispatch", job, outputs[job])
		}
	}
	if nightly.Job("stress").Environment.Kind != 0 {
		t.Errorf("stress waits for approval in environment %q", nightly.Job("stress").Environment.Value)
	}
}

// Nightly runs what pull requests never run: postgres-next and, on
// Saturdays, stress, after the change check that decides whether each has
// something to run. Each failure, the change check's included, reaches the
// issue reporter.
func TestUnitNightlyRunsOnlyWhatPullRequestsDoNot(t *testing.T) {
	w := repositoryWorkflows(t)
	if w.File("quality-gate.yml").Job("postgres-next") != nil {
		t.Error("the quality gate runs postgres-next, so an upstream PostgreSQL regression fails pull requests")
	}
	nightly := w.File("nightly.yml")
	if got := slices.Sorted(slices.Values(nightly.IDs())); !slices.Equal(got, []string{"changed", "postgres-next", "report", "stress", "timings"}) {
		t.Errorf("nightly runs %v", got)
	}
	if got := slices.Sorted(slices.Values(nightly.Job("report").Needs)); !slices.Equal(got, []string{"changed", "postgres-next", "stress"}) {
		t.Errorf("the nightly issue reporter needs %v", got)
	}
}

// postgres-next runs the parallel job partitions that reach the stores and
// the Go acceptance packages against the next PostgreSQL major, and keeps
// the revision it tested.
func TestUnitNextPostgresPreservesNativeAndIdentityCoverage(t *testing.T) {
	nightly := repositoryWorkflows(t).File("nightly.yml")
	next := nightly.Job("postgres-next")
	if got := next.MatrixExpression(); got != "${{ fromJSON(needs.changed.outputs.postgres-next-matrix) }}" {
		t.Errorf("next PostgreSQL's matrix is %q, not the one infraweave-lab matrix postgres-next prints", got)
	}
	if !printsMatrix(nightly, "postgres-next-matrix", "postgres-next") {
		t.Errorf("the changed job does not hand on the matrix infraweave-lab matrix postgres-next prints: %v", nightly.Job("changed").Outputs)
	}
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	jobs := testselection.PostgresNextMatrix(c)["include"]
	got := make([]string, 0, len(jobs))
	for _, j := range jobs {
		got = append(got, j.CapabilityProfile+"/"+j.ParallelJobPartition)
	}
	if want := []string{"go-acceptance-packages/", "product-feature-acceptance/core", "product-feature-acceptance/identity"}; !slices.Equal(got, want) {
		t.Errorf("next PostgreSQL runs capability profile and parallel job partition legs %v; want %v", got, want)
	}
	if !taxonomyJobName.MatchString(next.Name) || !strings.Contains(next.Name, " · postgres=next") {
		t.Errorf("next PostgreSQL job is named %q", next.Name)
	}
	if !slices.ContainsFunc(next.Steps, func(s Step) bool {
		return s.Env["INFRAWEAVE_POSTGRES"] == "next" && s.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1" &&
			strings.Contains(s.Run, "make accept-go-packages") && strings.Contains(s.Run, "make accept PARALLEL_JOB_PARTITION=")
	}) {
		t.Error("next PostgreSQL omits an acceptance workload")
	}
	if !slices.ContainsFunc(next.Steps, func(s Step) bool {
		return s.Shell == "bash" && revisionRecord.MatchString(s.Run) && s.Env["PR_HEAD"] != "" && s.Env["PR_BASE"] != ""
	}) || !slices.ContainsFunc(next.Uploads(), func(s Step) bool {
		return strings.HasPrefix(s.With["name"], "validation-") && strings.HasSuffix(s.With["path"], "/validation/revision.json")
	}) {
		t.Error("postgres-next does not keep the head, base, checkout and tree it tested")
	}
}

// Stress runs the parallel job partitions of the workers' Terraform and
// run paths.
func TestUnitStressRunsTheWorkerPartitions(t *testing.T) {
	nightly := repositoryWorkflows(t).File("nightly.yml")
	stress := nightly.Job("stress")
	if got := stress.MatrixExpression(); got != "${{ fromJSON(needs.changed.outputs.stress-matrix) }}" ||
		!printsMatrix(nightly, "stress-matrix", "stress") {
		t.Errorf("stress's matrix is %q, not the one infraweave-lab matrix stress prints", got)
	}
	if !taxonomyJobName.MatchString(stress.Name) || !strings.Contains(stress.Name, " · stress=true · ") {
		t.Errorf("stress job is named %q", stress.Name)
	}
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	jobs := testselection.StressMatrix(c)["include"]
	got := make([]string, 0, len(jobs))
	for _, j := range jobs {
		got = append(got, j.ParallelJobPartition)
	}
	var want []string
	for _, p := range c.Placement().ParallelJobPartitions {
		if strings.HasPrefix(p.Name, "terraform") || p.Name == "runs" || p.Name == "run-credentials" {
			want = append(want, p.Name)
		}
	}
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("stress runs parallel job partitions %v, not the workers' %v", got, want)
	}
}

// vendors-upstream runs each night only when a release index, as the
// fixtures trim it, or a reader changed since its last pass; each run
// keeps the indexes it fetched for the next to compare.
func TestUnitVendorsUpstreamRunsOnlyWhenAReleaseIndexChanged(t *testing.T) {
	vendors := repositoryWorkflows(t).File("vendors-upstream.yml")
	if !fullHistory(vendors) {
		t.Error("the change check lacks the history it diffs")
	}
	check := decides(vendors, "vendors=upstream", "")
	if !strings.Contains(check, `--inputs "$RUNNER_TEMP/inputs/indexes.json"`) || !strings.Contains(check, "--scheduled-run vendors-upstream ") {
		t.Errorf("the change check does not compare the indexes and their readers: %q", check)
	}
	changed := vendors.Job("changed")
	if !slices.ContainsFunc(changed.Steps, func(s Step) bool {
		return strings.Contains(s.Run, `go run ./tools/vendorsfixtures "$RUNNER_TEMP/indexes"`) && strings.Contains(s.Run, "del(.fetched)")
	}) || !slices.ContainsFunc(changed.Steps, func(s Step) bool {
		return s.With["name"] == "inputs-vendors=upstream" && s.With["path"] == "${{ runner.temp }}/inputs/indexes.json"
	}) {
		t.Error("the run does not keep the indexes it fetched as inputs-vendors=upstream")
	}
	contract := vendors.Job("contract")
	if got := contract.MatrixExpression(); got != "${{ fromJSON(needs.changed.outputs.matrix) }}" || !printsMatrix(vendors, "matrix", "vendors-upstream") ||
		!strings.Contains(contract.Name, " · vendors=upstream") {
		t.Errorf("the contract %q runs matrix %q, not the one infraweave-lab matrix vendors-upstream prints", contract.Name, got)
	}
	if !slices.ContainsFunc(contract.Steps, func(s Step) bool {
		return s.Env["PACKAGE"] == "${{ matrix.package }}" && s.Env["TEST"] == "${{ matrix.test }}" && strings.Contains(s.Run, `-run "^${TEST}\$" "$PACKAGE"`)
	}) {
		t.Error("the contract does not run the declared test of the declared package")
	}
	if !slices.Equal(contract.Needs, []string{"changed"}) || contract.If != "needs.changed.outputs.run == 'true'" ||
		changed.Outputs["run"] != "${{ github.event_name != 'schedule' || steps.fetch.outcome != 'success' || steps.changed.outputs.run == 'true' }}" {
		t.Errorf("the contract runs without the change check, or skips a dispatch or an unfetchable index: needs %v, if %q", contract.Needs, contract.If)
	}
}
