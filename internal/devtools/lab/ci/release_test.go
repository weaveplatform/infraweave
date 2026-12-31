package ci

import (
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
)

// The release check runs on release-please's pull request alone, and the
// Quality gate waits for it.
func TestUnitTheReleaseCheckRunsOnlyOnAReleasePullRequest(t *testing.T) {
	wf := repositoryWorkflows(t).File("quality-gate.yml")
	if wf == nil {
		t.Fatal("no quality-gate.yml")
	}
	j, gate := wf.Job("release-check"), wf.Job("gate")
	if j == nil || gate == nil {
		t.Fatalf("quality-gate.yml has the jobs %v", wf.IDs())
	}
	if j.If != "needs.test-selection.outputs.release-pull-request == 'true'" {
		t.Errorf("it runs if %s", j.If)
	}
	if !slices.Contains(gate.Needs, "release-check") ||
		!slices.Contains(testselection.GateJobs, testselection.GateJob{Job: "release-check", Output: testselection.OutputReleasePullRequest}) {
		t.Errorf("the gate needs %v", gate.Needs)
	}
	if len(j.Permissions) != 2 || j.Permissions["contents"] != "read" || j.Permissions["statuses"] != "read" {
		t.Errorf("its permissions are %v", j.Permissions)
	}
	if _, s := step(t, j, " release-check "); !strings.Contains(s.Run, `--base "$BASE" --head "$HEAD" --head-ref "$HEAD_REF"`) {
		t.Errorf("it runs %s", s.Run)
	}
}
