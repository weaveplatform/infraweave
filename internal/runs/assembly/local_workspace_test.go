package assembly

import (
	"context"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// TestAccAModuleRunCarriesALocalWorkspace checks that a module's TESTING
// run keeps the local workspace it is created on, and that a local
// workspace on a stack's run or on a module's TASK run is refused with
// ErrLocalWorkspace and creates no run.
//
// ref: report 15 § 5.2
func TestAccAModuleRunCarriesALocalWorkspace(t *testing.T) {
	w := newTestRuns(t)
	key := w.acct.String() + "/" + w.module.ID.String() + "/" + kernel.NewULID().String()
	request := func(typ kernel.RunType) runsapi.CreateRequest {
		r := runsapi.CreateRequest{
			Account: w.acct, Type: typ, TriggeredBy: "alice", Mode: runsapi.None,
			Commit: runsapi.Commit{Hash: "4f1c2d3", Branch: "main", Timestamp: w.clock()},
			Module: &w.module, Title: "local", LocalWorkspace: key,
		}
		if typ == kernel.RunTypeTask {
			r.Task = &kernel.Task{Command: "ls"}
		}
		return r
	}
	var made runsapi.CreatedRun
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		made, err = w.domain.Creator().Create(ctx, request(kernel.RunTypeTesting))
		return err
	}); err != nil {
		t.Fatalf("Create = %v", err)
	}
	var got string
	if err := w.db.QueryRow(t.Context(), `SELECT local_workspace FROM runs WHERE account_id = $1 AND id = $2`,
		w.acct, made.ID).Scan(&got); err != nil || got != key {
		t.Errorf("the run's local workspace is %q, %v, want %q", got, err, key)
	}
	stack := request(kernel.RunTypeTesting)
	stack.Module, stack.Stack, stack.Title, stack.Type = nil, kernel.NewULID(), "", kernel.RunTypeTracked
	for name, r := range map[string]runsapi.CreateRequest{
		"a stack's run":   stack,
		"a module's task": request(kernel.RunTypeTask),
	} {
		var count int
		err := w.in(t, func(ctx context.Context) error {
			_, err := w.domain.Creator().Create(ctx, r)
			return err
		})
		_ = w.db.QueryRow(t.Context(), `SELECT count(*) FROM runs WHERE account_id = $1`, w.acct).Scan(&count)
		if !errors.Is(err, runsapi.ErrLocalWorkspace) || count != 1 {
			t.Errorf("%s: %v with %d runs, want ErrLocalWorkspace and one run", name, err, count)
		}
	}
}
