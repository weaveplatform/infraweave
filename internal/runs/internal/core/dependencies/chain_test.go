package dependencies

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TestUnitFollowCreatesOneRunPerDependantInOrder follows a diamond and a
// chain below it from one root: each dependant gets one run, on its
// tracked commit, created after the runs it waits for, waiting for each
// upstream run of the chain, in the root's workflow.
func TestUnitFollowCreatesOneRunPerDependantInOrder(t *testing.T) {
	w := newWorld("base", "left", "right", "top", "edge", "alone")
	w.depend("left", "base", false)
	w.depend("right", "base", false)
	w.depend("top", "left", false)
	w.depend("top", "right", false)
	w.depend("edge", "top", false)
	root := w.root("base")
	root.Priority, root.ForceApply = kernel.RunPriorityHigh, ForceCascade
	if err := w.chain().Follow(t.Context(), []lifecycle.Run{root}); err != nil {
		t.Fatal(err)
	}
	if len(w.created) != 4 {
		t.Fatalf("created %d runs, want 4", len(w.created))
	}
	order := make([]string, len(w.created))
	for i, n := range w.created {
		st, _ := w.byID(n.Stack)
		order[i] = st.Slug
		if n.Commit.Hash != "head" || n.Commit.Branch != "main" || !n.Unchained || !n.AlwaysCreate ||
			n.Priority != kernel.RunPriorityHigh || n.ForceApply != ForceCascade || *n.Workflow != root.ID {
			t.Errorf("the run of %s = %+v", st.Slug, n)
		}
	}
	if !slices.Equal(order, []string{"left", "right", "top", "edge"}) {
		t.Errorf("created in the order %v", order)
	}
	top, _ := w.runOn("top")
	left, _ := w.runOn("left")
	right, _ := w.runOn("right")
	if got := w.links[top.ID]; len(got) != 2 || !slices.Contains(got, left.ID) || !slices.Contains(got, right.ID) {
		t.Errorf("top waits for %v, want left's and right's runs", got)
	}
	if !strings.HasPrefix(top.TriggeredBy, "dependencies/") || w.workflow[top.ID] != root.ID {
		t.Errorf("top's run is triggered by %q in workflow %s", top.TriggeredBy, w.workflow[top.ID])
	}
	if !strings.Contains(w.created[2].Note, "waits for run "+left.ID.String()+" of stack left, QUEUED") {
		t.Errorf("top's note = %q", w.created[2].Note)
	}
	if _, ok := w.runOn("alone"); ok || len(w.held) != 4 {
		t.Errorf("a stack outside the chain got a run, or held %d spaces", len(w.held))
	}
}

// TestUnitFollowSharesADependantAcrossRoots follows a batch's roots
// together: a dependant of both gets one run waiting for both, and a root
// that depends on another root waits for it in place of a new run.
func TestUnitFollowSharesADependantAcrossRoots(t *testing.T) {
	w := newWorld("a", "b", "shared", "c")
	w.depend("shared", "a", false)
	w.depend("shared", "b", false)
	w.depend("c", "a", false)
	a, b, c := w.root("a"), w.root("b"), w.root("c")
	b.Priority = kernel.RunPriorityHigh
	if err := w.chain().Follow(t.Context(), []lifecycle.Run{a, b, c}); err != nil {
		t.Fatal(err)
	}
	if len(w.created) != 1 || w.created[0].Priority != kernel.RunPriorityNormal || w.created[0].ForceApply != "" {
		t.Fatalf("created %+v, want one normal run for shared", w.created)
	}
	shared, _ := w.runOn("shared")
	if len(w.links[shared.ID]) != 2 || !slices.Equal(w.links[c.ID], []kernel.ULID{a.ID}) {
		t.Errorf("shared waits for %v and c for %v", w.links[shared.ID], w.links[c.ID])
	}
}

// TestUnitFollowSkipsStacksThatTakeNoRun leaves out a dependant that is
// disabled, deleting, locked or without a commit, and the stacks reached
// only through it; a run on the public pool takes normal priority.
func TestUnitFollowSkipsStacksThatTakeNoRun(t *testing.T) {
	for name, change := range map[string]func(*stacksapi.Settings){
		"disabled":  func(s *stacksapi.Settings) { s.Disabled = true },
		"deleting":  func(s *stacksapi.Settings) { s.Deleting = true },
		"locked":    func(s *stacksapi.Settings) { s.Lock = &stacksapi.Lock{Holder: "user:x", By: "x"} },
		"no commit": func(s *stacksapi.Settings) { s.TrackedCommit = nil },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld("up", "mid", "below", "public")
			w.depend("mid", "up", false)
			w.depend("below", "mid", false)
			w.depend("public", "up", false)
			mid := w.stacks["mid"]
			change(&mid)
			w.stacks["mid"] = mid
			pub := w.stacks["public"]
			pub.WorkerPool, pub.TrackedCommit, pub.TrackedBranchHead = nil, nil, &stacksapi.Commit{Hash: "branch"}
			w.stacks["public"] = pub
			root := w.root("up")
			root.Priority = kernel.RunPriorityHigh
			if err := w.chain().Follow(t.Context(), []lifecycle.Run{root}); err != nil {
				t.Fatal(err)
			}
			if len(w.created) != 1 || w.created[0].Stack != pub.ID || w.created[0].Priority != kernel.RunPriorityNormal ||
				w.created[0].Commit.Hash != "branch" {
				t.Errorf("created %+v, want the public stack's run alone", w.created)
			}
		})
	}
}

// TestUnitFollowIgnoresOtherTypesAndLonelyStacks creates nothing for a
// proposed root or a stack without dependants, and answers each failure.
func TestUnitFollowIgnoresOtherTypesAndLonelyStacks(t *testing.T) {
	w := newWorld("up", "down")
	proposed := w.root("up")
	proposed.Type = kernel.RunTypeProposed
	if err := w.chain().Follow(t.Context(), []lifecycle.Run{proposed}); err != nil || len(w.created) != 0 {
		t.Errorf("a proposed root created %v, %v", w.created, err)
	}
	if err := w.chain().Follow(t.Context(), []lifecycle.Run{w.root("up")}); err != nil || len(w.created) != 0 {
		t.Errorf("a stack without dependants created %v, %v", w.created, err)
	}
	w.depend("down", "up", false)
	for _, fail := range []string{"downstream", "get", "hold", "lock", "create", "link"} {
		w.fail = fail
		if err := w.chain().Follow(t.Context(), []lifecycle.Run{w.root("up")}); !errors.Is(err, errBroken) {
			t.Errorf("%s failing: %v", fail, err)
		}
	}
	w.fail = "link"
	up, down := w.root("up"), w.root("down")
	if err := w.chain().Follow(t.Context(), []lifecycle.Run{up, down}); !errors.Is(err, errBroken) {
		t.Errorf("linking a root failing: %v", err)
	}
}

// TestUnitWaitingListsTheStacksOfQueuedDependants lists each stack whose
// run still waits for the run once.
func TestUnitWaitingListsTheStacksOfQueuedDependants(t *testing.T) {
	w := newWorld()
	run := lifecycle.Run{Account: w.acct, ID: kernel.NewULID()}
	a, b := kernel.NewULID(), kernel.NewULID()
	w.down[run.ID] = []Link{
		{Stack: a, State: kernel.RunStateQueued},
		{Stack: a, State: kernel.RunStateQueued},
		{Stack: b, State: kernel.RunStateSkipped},
	}
	got, err := w.chain().Waiting(t.Context(), run)
	if err != nil || !slices.Equal(got, []kernel.ULID{a}) {
		t.Errorf("Waiting = %v, %v", got, err)
	}
	w.fail = "downstreams"
	if _, err := w.chain().Waiting(t.Context(), run); !errors.Is(err, errBroken) {
		t.Errorf("a failing read: %v", err)
	}
}

// TestUnitGatesReleaseOrSkipADependant decides each rule of the release:
// wait while an upstream runs, skip after one that did not finish, and
// after finished upstreams run on a forcing edge or reference or a changed
// or new referenced output, and skip otherwise.
func TestUnitGatesReleaseOrSkipADependant(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Hour)
	ref := func(output string, always bool, added time.Time) stacksapi.Reference {
		return stacksapi.Reference{
			ID: kernel.NewULID(), OutputName: output, InputName: "TF_VAR_" + output,
			TriggerAlways: always, AddedAt: added,
		}
	}
	for _, tc := range []struct {
		name     string
		edge     func(w *world)
		state    kernel.RunState
		changed  []string
		finished bool
		want     Gate
	}{
		{"upstream running", func(w *world) { w.depend("down", "up", false, ref("o", false, old)) }, kernel.RunStatePlanning, nil, true, Gate{Waiting: true}},
		{"upstream failed", func(w *world) { w.depend("down", "up", true) }, kernel.RunStateFailed, nil, true, Gate{Skip: "upstream run"}},
		{"edge triggers always", func(w *world) { w.depend("down", "up", true, ref("o", false, old)) }, kernel.RunStateFinished, nil, true, Gate{}},
		{"referenceless edge", func(w *world) { w.depend("down", "up", false) }, kernel.RunStateFinished, nil, true, Gate{}},
		{"reference triggers always", func(w *world) { w.depend("down", "up", false, ref("o", true, old)) }, kernel.RunStateFinished, nil, true, Gate{}},
		{"referenced output changed", func(w *world) { w.depend("down", "up", false, ref("o", false, old)) }, kernel.RunStateFinished, []string{"o"}, true, Gate{}},
		{"reference added since", func(w *world) { w.depend("down", "up", false, ref("o", false, now)) }, kernel.RunStateFinished, []string{"p"}, true, Gate{}},
		{"never finished", func(w *world) { w.depend("down", "up", false, ref("o", false, old)) }, kernel.RunStateFinished, nil, false, Gate{}},
		{"nothing changed", func(w *world) { w.depend("down", "up", false, ref("o", false, old)) }, kernel.RunStateFinished, []string{"p"}, true, Gate{Skip: "no output"}},
		{"edge deleted", func(*world) {}, kernel.RunStateFinished, nil, true, Gate{Skip: "no output"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld("up", "down")
			tc.edge(w)
			run := lifecycle.Run{Account: w.acct, ID: kernel.NewULID(), Stack: w.stack("down").ID, CreatedAt: now}
			w.upstream[run.ID] = []Link{{Run: kernel.NewULID(), Stack: w.stack("up").ID, State: tc.state, Changed: tc.changed}}
			if tc.finished {
				w.finished[run.Stack] = now.Add(-time.Minute)
			}
			gates, err := w.chain().Gates(t.Context(), w.acct, []lifecycle.Run{run, {ID: kernel.NewULID()}})
			if err != nil {
				t.Fatal(err)
			}
			got, ok := gates[run.ID]
			if !ok || got.Waiting != tc.want.Waiting || !strings.HasPrefix(got.Skip, tc.want.Skip) ||
				(tc.want.Skip == "") != (got.Skip == "") {
				t.Errorf("gate = %+v, want %+v", got, tc.want)
			}
			if len(gates) != 1 {
				t.Errorf("a run without upstreams has a gate: %v", gates)
			}
		})
	}
}

// TestUnitGatesNameEachFailure answers each port's failure, and names an
// upstream whose stack is gone by its ID.
func TestUnitGatesNameEachFailure(t *testing.T) {
	w := newWorld("up", "down")
	w.depend("down", "up", false, stacksapi.Reference{OutputName: "o"})
	run := lifecycle.Run{Account: w.acct, ID: kernel.NewULID(), Stack: w.stack("down").ID}
	gone := kernel.NewULID()
	w.upstream[run.ID] = []Link{{Run: kernel.NewULID(), Stack: gone, State: kernel.RunStateCanceled}}
	gates, err := w.chain().Gates(t.Context(), w.acct, []lifecycle.Run{run})
	if err != nil || !strings.Contains(gates[run.ID].Skip, gone.String()+" ended CANCELED") {
		t.Errorf("a gone upstream's gate = %+v, %v", gates[run.ID], err)
	}
	for _, fail := range []string{"upstreams", "get"} {
		w.fail = fail
		if _, err := w.chain().Gates(t.Context(), w.acct, []lifecycle.Run{run}); !errors.Is(err, errBroken) {
			t.Errorf("%s failing: %v", fail, err)
		}
	}
	w.upstream[run.ID] = []Link{{Run: kernel.NewULID(), Stack: w.stack("up").ID, State: kernel.RunStateFinished}}
	for _, fail := range []string{"dependsOn", "finished"} {
		w.fail = fail
		if _, err := w.chain().Gates(t.Context(), w.acct, []lifecycle.Run{run}); !errors.Is(err, errBroken) {
			t.Errorf("%s failing: %v", fail, err)
		}
	}
}
