package postgres_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// TestAccModuleParseRunCreation creates a module's PARSE run, which is
// QUEUED with no command, titled by its commit's message, by the caller,
// unended and announced as a module's; a PARSE request that names a
// stack, or no owner at all, is refused.
//
// ref: capture C360
func TestAccModuleParseRunCreation(t *testing.T) {
	w := newWorld(t)
	c, _ := w.internalCreator()
	m := vpcModule(w, kernel.NewULID(), nil)
	m.RunnerImage = "registry.example/runner:1"
	commit := moduleCommit(w)
	commit.Message = "Add the subnet module"
	in := runsapi.CreateRequest{
		Account: w.acct, Type: kernel.RunTypeParse, Commit: commit, TriggeredBy: "alice",
		Mode: runsapi.None, Module: &m,
	}

	var made runsapi.CreatedRun
	w.quiet(t, func() {
		var err error
		if made, err = w.createThrough(t, c, in); err != nil || !made.Created {
			t.Fatalf("Create = %+v, %v", made, err)
		}
	})
	stored, err := w.store.Get(t.Context(), w.acct, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Type != kernel.RunTypeParse || stored.State != kernel.RunStateQueued || stored.Task != nil ||
		stored.Title != "" || stored.Commit.Message != "Add the subnet module" || stored.TriggeredBy != "alice" {
		t.Errorf("the run is %s in %s, task %+v, title %q over %q, by %q; want PARSE in QUEUED, no command, titled by the commit's message, by alice",
			stored.Type, stored.State, stored.Task, stored.Title, stored.Commit.Message, stored.TriggeredBy)
	}
	if stored.Module == nil || stored.Module.RunnerImage != m.RunnerImage {
		t.Errorf("the run's module is %+v, want the module with its runner image", stored.Module)
	}
	unended, err := w.moduleRuns().Unended(t.Context(), w.acct, m.ID)
	want := []runsapi.UnendedRun{{ID: made.ID, Type: kernel.RunTypeParse, State: kernel.RunStateQueued}}
	if err != nil || !slices.Equal(unended, want) {
		t.Errorf("Unended = %+v, %v; want %+v", unended, err, want)
	}
	docs := w.rawUpdates(t, made.ID)
	if len(docs) != 1 {
		t.Fatalf("%d run_updated documents, want 1", len(docs))
	}
	checkModuleUpdate(t, docs[0], m)

	onStack := in
	onStack.Module, onStack.Stack = nil, w.stack
	if _, err := w.createThrough(t, c, onStack); !errors.Is(err, runsapi.ErrCreationInput) {
		t.Errorf("a stack's PARSE run: %v, want ErrCreationInput", err)
	}
	ownerless := in
	ownerless.Module = nil
	if _, err := w.createThrough(t, c, ownerless); !errors.Is(err, runsapi.ErrCreationInput) {
		t.Errorf("a PARSE run of no owner: %v, want ErrCreationInput", err)
	}
}
