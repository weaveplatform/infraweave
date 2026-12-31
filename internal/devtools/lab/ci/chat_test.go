package ci

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/status"
)

const chatWorkflow = "chat-service-integration.yml"

// chatStatus is the commit status of a chat service, by the workflow's
// variable that names it.
const chatStatus = "local-machine/chat-service-integration/$"

func chatJobs(t *testing.T) (wf *Workflow, changed, leg *Job) {
	t.Helper()
	wf = repositoryWorkflows(t).File(chatWorkflow)
	if wf == nil {
		t.Fatalf("no %s", chatWorkflow)
	}
	changed, leg = wf.Job("changed"), wf.Job("chat-service-integration")
	if changed == nil || leg == nil {
		t.Fatalf("%s has the jobs %v", chatWorkflow, wf.IDs())
	}
	return wf, changed, leg
}

// step is j's step whose command holds run.
func step(t *testing.T, j *Job, run string) (int, Step) {
	t.Helper()
	i := slices.IndexFunc(j.Steps, func(s Step) bool { return strings.Contains(s.Run, run) })
	if i < 0 {
		t.Fatalf("%s has no step that runs %s", j.ID, run)
	}
	return i, j.Steps[i]
}

// Each night decides every chat service from that service's own last pass,
// with the services from the registry, and a pull request starts none.
func TestUnitEachChatServiceIsScheduledByItsOwnStatus(t *testing.T) {
	wf, changed, leg := chatJobs(t)
	if !wf.Triggers["schedule"] || !wf.Triggers["workflow_dispatch"] || len(wf.Triggers) != 2 {
		t.Errorf("the workflow runs on %v", wf.Triggers)
	}
	if !fullHistory(wf) || changed.If != "${{ github.ref == 'refs/heads/main' }}" || changed.Permissions["statuses"] != "read" {
		t.Errorf("the changed job is %+v", changed)
	}
	_, decide := step(t, changed, " changed ")
	for _, want := range []string{
		"matrix chat-services", "--hosting-environment local-machine --capability-profile chat-service-integration",
		`--status-context "` + chatStatus + `service"`, `[ "$EVENT" = schedule ]`,
	} {
		if !strings.Contains(decide.Run, want) {
			t.Errorf("the changed job's step lacks %s: %s", want, decide.Run)
		}
	}
	for _, name := range lab.ChatServices() {
		if strings.Contains(decide.Run, name) {
			t.Errorf("the changed job's step lists %s by hand", name)
		}
	}
	if leg.If != "needs.changed.outputs.run == 'true'" || leg.Matrix.Value != "${{ fromJSON(needs.changed.outputs.services) }}" || leg.Environment.Value != "hosted-chat-services" {
		t.Errorf("the leg runs if %q over %q in %q", leg.If, leg.Matrix.Value, leg.Environment.Value)
	}
}

// One run at a time uses a channel, and none starts in the hour of another
// workflow that reaches a live service through a tunnel.
func TestUnitChatRunsHaveTheChannelAndTheHourToThemselves(t *testing.T) {
	wf, _, _ := chatJobs(t)
	if wf.Concurrency.Group != "chat-service-integration" || wf.Concurrency.CancelInProgress != "false" {
		t.Errorf("the workflow's concurrency is %+v", wf.Concurrency)
	}
	cron := regexp.MustCompile(`- cron: '(\d+) (\d+) `)
	hours := func(w *Workflow) []string {
		found := cron.FindAllStringSubmatch(w.Raw, -1)
		out := make([]string, len(found))
		for i, m := range found {
			out[i] = m[2]
		}
		return out
	}
	mine := hours(wf)
	if len(mine) != 1 {
		t.Fatalf("the workflow starts at %v", mine)
	}
	for _, file := range []string{"vcs-provider-integration.yml", cloudWorkflow} {
		if other := hours(repositoryWorkflows(t).File(file)); len(other) == 0 || slices.Contains(other, mine[0]) {
			t.Errorf("%s starts at %v, and %s at %v", file, other, chatWorkflow, mine)
		}
	}
}

// A leg reports its service's status after its cleanup, and only as a step
// after which nothing failed and when it passed: a skipped leg posts none, so
// the next night asks again. The status command says success of a passed result
// alone.
func TestUnitOnlyAPassedChatServicePostsItsStatus(t *testing.T) {
	_, _, leg := chatJobs(t)
	run, _ := step(t, leg, " run ")
	down, remove := step(t, leg, " down ")
	post, report := step(t, leg, " status ")
	if run > down || down > post || !strings.HasPrefix(remove.If, "always() && ") {
		t.Errorf("the leg runs at step %d, removes at %d under %q and reports at %d", run, down, remove.If, post)
	}
	if report.If != "success() && steps.run.outputs.passed == 'true' && github.ref == 'refs/heads/main'" || !strings.Contains(report.Run, `--context "`+chatStatus+`SERVICE"`) ||
		report.Env["SERVICE"] != "${{ matrix.chatService }}" || leg.Permissions["statuses"] != "write" {
		t.Errorf("the leg reports as %+v with %v", report, leg.Permissions)
	}
	// A skipped leg passes its job, so the job's result does not tell it from a
	// passed one: the leg says that it passed by its result file alone.
	if _, runs := step(t, leg, " run "); !strings.Contains(runs.Run, `jq -e .passed "$RUN_DIRECTORY/result.json"`) {
		t.Errorf("the leg says that it passed by %s", runs.Run)
	}
	for _, s := range leg.Steps {
		if s.ContinueOnError != "" {
			t.Errorf("the step %q hides its failure", s.Name)
		}
	}
	clean := json.RawMessage(`{"passed":true}`)
	for outcome, r := range map[string]journal.Result{
		"passed":  {Passed: true, Cleanup: &clean},
		"failed":  {Error: "a step failed", Cleanup: &clean},
		"skipped": {Skipped: "nothing to run", Cleanup: &clean},
		"unclean": {Passed: true, Cleanup: &clean, CleanupError: "messages remain"},
	} {
		file := filepath.Join(t.TempDir(), "result.json")
		r.CapabilityProfile, r.ChatService = "local-machine/chat-service-integration", "slack"
		if err := journal.WriteJSON(file, r); err != nil {
			t.Fatal(err)
		}
		got, err := status.Plan(status.Settings{Result: file, Context: "local-machine/chat-service-integration/slack", Commit: "c"})
		if err != nil || len(got) != 1 || (got[0].State == status.StateSuccess) != (outcome == "passed") {
			t.Errorf("a %s leg reports %+v, %v", outcome, got, err)
		}
	}
}
