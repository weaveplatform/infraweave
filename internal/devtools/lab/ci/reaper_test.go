package ci

import (
	"strconv"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// reaperWorkflow runs infraweave-lab reap every second hour.
const reaperWorkflow = "cloud-resource-reaper.yml"

// The reaper's job holds one owner's whole default bound, so a teardown
// of the longest chain is never killed with the job, and ends inside the
// two hours between scheduled reaps, so two reaps never queue.
func TestUnitTheReaperJobHoldsOneOwnersBoundWithinItsPeriod(t *testing.T) {
	wf := repositoryWorkflows(t).File(reaperWorkflow)
	if wf == nil {
		t.Fatalf("%s does not exist", reaperWorkflow)
	}
	j := wf.Job("reap")
	if j == nil {
		t.Fatal("no reap job")
	}
	minutes, err := strconv.Atoi(j.TimeoutMinutes)
	if err != nil {
		t.Fatalf("the reap job's timeout-minutes %q: %v", j.TimeoutMinutes, err)
	}
	timeout := time.Duration(minutes) * time.Minute
	if timeout <= reap.DefaultBound || timeout >= 2*time.Hour {
		t.Errorf("the reap job's %s timeout does not hold the default bound %s inside the two-hour period", timeout, reap.DefaultBound)
	}
}
