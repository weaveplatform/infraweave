package acceptance

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// scheduledWorkflow is what the scheduled-run tests read of a workflow:
// each job's gate, its environment and its steps.
type scheduledWorkflow struct {
	Jobs map[string]struct {
		If          string            `yaml:"if"`
		Needs       []string          `yaml:"needs"`
		Environment any               `yaml:"environment"`
		Outputs     map[string]string `yaml:"outputs"`
		Strategy    struct {
			Matrix struct {
				Partition []string `yaml:"partition"`
			} `yaml:"matrix"`
		} `yaml:"strategy"`
		Steps []partitionStep `yaml:"steps"`
	} `yaml:"jobs"`
}

func scheduledWorkflowAt(t *testing.T, name string) scheduledWorkflow {
	t.Helper()
	raw, err := repofiles.Read(t, ".github/workflows/"+name)
	if err != nil {
		t.Fatal(err)
	}
	var w scheduledWorkflow
	if err := yaml.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

// decides finds the changed job's step that runs infraweave-lab changed
// for job on schedule, returning its command, or "".
func decides(w scheduledWorkflow, workflow, job, schedule string) string {
	for _, step := range w.Jobs["changed"].Steps {
		if strings.Contains(step.Run, `"$RUNNER_TEMP/bin/infraweave-lab" changed --workflow `+workflow+" --job "+job+" ") &&
			strings.Contains(step.Run, `--output "$GITHUB_OUTPUT" | tee -a "$GITHUB_STEP_SUMMARY"`) &&
			step.Env["GH_TOKEN"] != "" && (schedule == "" || step.If == "github.event.schedule == '"+schedule+"'") {
			return step.Run
		}
	}
	return ""
}

// fullHistory reports whether the changed job checks out every commit,
// which the diff from the last pass needs.
func fullHistory(w scheduledWorkflow) bool {
	return slices.ContainsFunc(w.Jobs["changed"].Steps, func(step partitionStep) bool {
		return strings.HasPrefix(step.Uses, "actions/checkout@") && step.With["fetch-depth"] == "0"
	})
}

// postgres-next runs each night and stress each week only when something
// it covers changed since its last pass, and a dispatched run always runs
// what it asks for. Stress needs no approval, so it names no environment.
func TestUnitNightlyJobsRunOnlyWhenWhatTheyCoverChangedSinceTheirLastPass(t *testing.T) {
	nightly := scheduledWorkflowAt(t, "nightly.yml")
	if !fullHistory(nightly) {
		t.Error("the change check lacks the history it diffs")
	}
	postgres := decides(nightly, "nightly.yml", "postgres-next", "41 3 * * *")
	if !strings.Contains(postgres, "--packages ./internal/.../pg") || !strings.Contains(postgres, "--paths test/deps/images.go") {
		t.Errorf("postgres-next's change check does not cover the store packages and the next major's image: %q", postgres)
	}
	stress := decides(nightly, "nightly.yml", "stress", "17 5 * * 6")
	partitions := nightly.Jobs["stress"].Strategy.Matrix.Partition
	if len(partitions) == 0 || !strings.Contains(stress, "--parallel-job-partitions "+strings.Join(partitions, ",")+" ") {
		t.Errorf("stress's change check does not cover its partitions %v: %q", partitions, stress)
	}
	outputs := nightly.Jobs["changed"].Outputs
	for job, dispatch := range map[string]string{"postgres-next": "!inputs.stress", "stress": "inputs.stress"} {
		gated := nightly.Jobs[job]
		if !slices.Equal(gated.Needs, []string{"changed"}) || gated.If != "needs.changed.outputs."+job+" == 'true'" {
			t.Errorf("%s runs without the change check: needs %v, if %q", job, gated.Needs, gated.If)
		}
		if outputs[job] != "${{ (github.event_name == 'workflow_dispatch' && "+dispatch+") || steps."+job+".outputs.run == 'true' }}" {
			t.Errorf("%s's decision %q does not run every dispatch", job, outputs[job])
		}
	}
	if nightly.Jobs["stress"].Environment != nil {
		t.Errorf("stress waits for approval in environment %v", nightly.Jobs["stress"].Environment)
	}
}

// vendors-upstream runs each night only when a release index, as the
// fixtures trim it, or a reader changed since its last pass; each run
// keeps the indexes it fetched for the next to compare.
func TestUnitVendorsUpstreamRunsOnlyWhenAReleaseIndexChanged(t *testing.T) {
	vendors := scheduledWorkflowAt(t, "vendors-upstream.yml")
	if !fullHistory(vendors) {
		t.Error("the change check lacks the history it diffs")
	}
	check := decides(vendors, "vendors-upstream.yml", "vendors-upstream", "")
	if !strings.Contains(check, `--inputs "$RUNNER_TEMP/inputs/indexes.json"`) || !strings.Contains(check, "--packages ./internal/vendors/internal/index/...") {
		t.Errorf("the change check does not compare the indexes and their readers: %q", check)
	}
	if !slices.ContainsFunc(vendors.Jobs["changed"].Steps, func(step partitionStep) bool {
		return strings.Contains(step.Run, `go run ./tools/vendorsfixtures "$RUNNER_TEMP/indexes"`) && strings.Contains(step.Run, "del(.fetched)")
	}) || !slices.ContainsFunc(vendors.Jobs["changed"].Steps, func(step partitionStep) bool {
		return step.With["name"] == "inputs-vendors-upstream" && step.With["path"] == "${{ runner.temp }}/inputs/indexes.json"
	}) {
		t.Error("the run does not keep the indexes it fetched as inputs-vendors-upstream")
	}
	contract := vendors.Jobs["contract"]
	if !slices.Equal(contract.Needs, []string{"changed"}) || contract.If != "needs.changed.outputs.run == 'true'" ||
		vendors.Jobs["changed"].Outputs["run"] != "${{ github.event_name != 'schedule' || steps.fetch.outcome != 'success' || steps.changed.outputs.run == 'true' }}" {
		t.Errorf("the contract runs without the change check, or skips a dispatch or an unfetchable index: needs %v, if %q", contract.Needs, contract.If)
	}
}

// A schedule runs only what pull requests never run: a workflow that runs
// on the pull requests that touch it reruns unchanged code on a schedule.
func TestUnitNoScheduleRerunsAPullRequestsWorkflow(t *testing.T) {
	workflows := repofiles.FS(t, ".github/workflows")
	names, err := fs.Glob(workflows, "*.yml")
	if err != nil || len(names) == 0 {
		t.Fatalf("workflows %v: %v", names, err)
	}
	for _, name := range names {
		raw, err := fs.ReadFile(workflows, name)
		if err != nil {
			t.Fatal(err)
		}
		var w struct {
			On yaml.Node `yaml:"on"`
		}
		if err := yaml.Unmarshal(raw, &w); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if events := triggers(w.On); events["pull_request"] && events["schedule"] {
			t.Errorf("%s runs on pull requests and on a schedule", name)
		}
	}
}

// triggers are the events of a workflow's on, which names one event, lists
// several or maps each to its settings.
func triggers(on yaml.Node) map[string]bool {
	events := map[string]bool{}
	switch on.Kind {
	case yaml.ScalarNode:
		events[on.Value] = true
	case yaml.SequenceNode:
		for _, e := range on.Content {
			events[e.Value] = true
		}
	case yaml.MappingNode:
		for i := 0; i < len(on.Content); i += 2 {
			events[on.Content[i].Value] = true
		}
	case yaml.DocumentNode, yaml.AliasNode:
	}
	return events
}
