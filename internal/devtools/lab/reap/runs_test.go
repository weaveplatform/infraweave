package reap_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// Runs reads a workflow run's status through gh api in GH_REPO: completed
// has ended, every other status is active, a 404 is missing, and any
// other failure or an ID of a run started outside a workflow is an error,
// never a guess.
func TestUnitRunsReadsStatusThroughGH(t *testing.T) {
	t.Parallel()
	gh := &ghFake{statuses: map[string]string{
		"1": "completed", "2": "in_progress", "3": "queued", "4": "waiting", "5": notFound, "6": failing, "7": "",
	}}
	runs := reap.NewRuns(&router{gh: gh}, "gh", func(name string) string {
		return map[string]string{"GH_REPO": testRepository}[name]
	})
	for _, c := range []struct {
		name, id string
		want     reap.RunStatus
		err      bool
	}{
		{"completed", "1", reap.RunEnded, false},
		{"in_progress", "2", reap.RunActive, false},
		{"queued", "3", reap.RunActive, false},
		{"waiting", "4", reap.RunActive, false},
		{"not found", "5", reap.RunMissing, false},
		{"failure", "6", reap.RunActive, true},
		{"no status", "7", reap.RunActive, true},
		{"non-numeric ID", "local", reap.RunActive, true},
	} {
		got, err := runs.Status(t.Context(), c.id)
		if got != c.want || (err != nil) != c.err || err != nil && !errors.Is(err, reap.ErrRuns) {
			t.Errorf("%s: %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	if calls := gh.calls(); len(calls) != 7 {
		t.Errorf("gh was asked %d times, want once for each workflow run ID: %q", len(calls), calls)
	}
	unset := reap.NewRuns(&router{gh: gh}, "gh", func(string) string { return "" })
	if _, err := unset.Status(t.Context(), "1"); !errors.Is(err, reap.ErrRuns) {
		t.Errorf("without GH_REPO: %v", err)
	}
	for status, name := range map[reap.RunStatus]string{reap.RunActive: "active", reap.RunEnded: "ended", reap.RunMissing: "missing", 9: "RunStatus(9)"} {
		if status.String() != name {
			t.Errorf("%d is %q, want %q", int(status), status.String(), name)
		}
	}
}

// The workflow-run label holds $GITHUB_RUN_ID, all digits, or local for a
// run started outside a workflow.
func TestUnitInWorkflowIsTrueOnlyForAWorkflowRunID(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{"12345678901": true, "local": false, "": false, "123abc": false, "-1": false} {
		if got := reap.InWorkflow(id); got != want {
			t.Errorf("InWorkflow(%q) = %t, want %t", id, got, want)
		}
	}
}
