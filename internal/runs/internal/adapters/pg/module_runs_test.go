package pg_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core"
)

// vpcModule is the module terraform-aws-vpc of space as a module-owned
// run's request carries it, its runs waiting in pool.
func vpcModule(w *world, space kernel.ULID, pool *kernel.ULID) runsapi.Module {
	return runsapi.Module{
		ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", TerraformProvider: "aws",
		Space: space, Labels: []string{"a"}, Administrative: true, WorkerPool: pool,
		Repository: "terraform-aws-vpc", Branch: "main", TrackedCommit: moduleCommit(w),
	}
}

// moduleCommit is the commit a module's runs work on.
func moduleCommit(w *world) runsapi.Commit {
	return runsapi.Commit{
		Hash: "4f1c2d3", Branch: "main", Message: "bump", AuthorName: "Alice", Timestamp: w.now,
	}
}

// moduleRequest is a request for a run of typ of m, carrying REGION: a
// task runs echo hi without initializing the tool first.
func (w *world) moduleRequest(m runsapi.Module, typ kernel.RunType) runsapi.CreateRequest {
	in := runsapi.CreateRequest{
		Account: w.acct, Type: typ, Commit: moduleCommit(w), TriggeredBy: "alice",
		Mode: runsapi.None, Module: &m,
		ConfigElements: []runsapi.ConfigElement{{Name: "REGION", Value: []byte("eu-west-1")}},
	}
	if typ == kernel.RunTypeTask {
		in.Task = &kernel.Task{Command: "echo hi", SkipInitialization: true}
	}
	return in
}

// createThrough creates in through c in a transaction of its own.
func (w *world) createThrough(t *testing.T, c runsapi.Creator, in runsapi.CreateRequest) (runsapi.CreatedRun, error) {
	t.Helper()
	var made runsapi.CreatedRun
	err := w.in(t, func(ctx context.Context) error {
		var err error
		made, err = c.Create(ctx, in)
		return err
	})
	return made, err
}

// moduleRuns is the runs domain's port a module's domain reads and
// deletes its runs through.
func (w *world) moduleRuns() runsapi.ModuleRuns { return core.NewModuleRuns(w.store) }

// quiet runs f, failing the test when the fake stacks domain receives a
// call meanwhile.
func (w *world) quiet(t *testing.T, f func()) {
	t.Helper()
	w.stacks.mu.Lock()
	before := len(w.stacks.calls)
	w.stacks.mu.Unlock()
	f()
	w.stacks.mu.Lock()
	defer w.stacks.mu.Unlock()
	if calls := w.stacks.calls[before:]; len(calls) != 0 {
		t.Errorf("the stacks domain received %q", calls)
	}
}

// rawUpdates reads run's run_updated documents as stored, in sequence
// order.
func (w *world) rawUpdates(t *testing.T, run kernel.ULID) []string {
	t.Helper()
	rows, err := w.db.Query(t.Context(), `SELECT document::text FROM events
		WHERE account_id = $1 AND kind = $2 AND subject_kind = 'run' AND subject_id = $3
		ORDER BY sequence`, w.acct, runsapi.UpdatedKind, run.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			t.Fatal(err)
		}
		out = append(out, doc)
	}
	return out
}

// checkModuleUpdate checks that doc is a valid run_updated document of a
// module's run, with m in its stack slot and is_module true, and no
// module member.
func checkModuleUpdate(t *testing.T, doc string, m runsapi.Module) {
	t.Helper()
	kinds := outbox.NewKinds()
	if err := kinds.Register(runsapi.UpdatedKind, runsapi.UpdatedVersion, runsapi.UpdatedSchema); err != nil {
		t.Fatal(err)
	}
	if err := kinds.Validate(runsapi.UpdatedKind, runsapi.UpdatedVersion, []byte(doc)); err != nil {
		t.Errorf("the document is invalid: %v\n%s", err, doc)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &members); err != nil {
		t.Fatal(err)
	}
	var stack map[string]string
	if err := json.Unmarshal(members["stack"], &stack); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"id": "terraform-aws-vpc", "ulid": m.ID.String(), "name": "vpc"}
	if !reflect.DeepEqual(stack, want) || string(members["is_module"]) != "true" {
		t.Errorf("stack %v, is_module %s; want %v, true", stack, members["is_module"], want)
	}
	if _, ok := members["module"]; ok {
		t.Errorf("the document has a module member: %s", doc)
	}
}

// TestAccModuleRunCreation creates a TESTING and a TASK run that belong
// to a module and to no stack, stores the module as the request gave it,
// lists the module's unended runs, announces each with the module in the
// stack slot and is_module true on the module's space, and answers its
// check facts with the module; a stack's run keeps its document. It
// refuses every other owner, type and mode, and calls the stacks domain
// for none of the module's runs.
//
// ref: decision 0008 § "The state machine is the authority"
// ref: report 15 § 5.1
func TestAccModuleRunCreation(t *testing.T) {
	w := newWorld(t)
	c, _ := w.internalCreator()
	m := vpcModule(w, kernel.NewULID(), nil)
	in := w.moduleRequest(m, kernel.RunTypeTesting)

	var made runsapi.CreatedRun
	w.quiet(t, func() {
		var err error
		if made, err = w.createThrough(t, c, in); err != nil || !made.Created {
			t.Fatalf("Create = %+v, %v", made, err)
		}
	})
	var stored []byte
	if err := w.db.QueryRow(t.Context(), `SELECT module FROM runs WHERE account_id = $1 AND id = $2`,
		w.acct, made.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var module runsapi.Module
	if err := json.Unmarshal(stored, &module); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(module, m) {
		t.Errorf("stored module %+v, want %+v", module, m)
	}
	unended, err := w.moduleRuns().Unended(t.Context(), w.acct, m.ID)
	want := []runsapi.UnendedRun{{ID: made.ID, Type: kernel.RunTypeTesting, State: kernel.RunStateQueued}}
	if err != nil || !slices.Equal(unended, want) {
		t.Errorf("Unended = %+v, %v; want %+v", unended, err, want)
	}
	docs := w.rawUpdates(t, made.ID)
	if len(docs) != 1 {
		t.Fatalf("%d run_updated documents, want 1", len(docs))
	}
	checkModuleUpdate(t, docs[0], m)
	if evs := w.updates(t, made.ID); evs[0].Space != m.Space.String() {
		t.Errorf("the document is on space %s, want the module's %s", evs[0].Space, m.Space)
	}
	facts, err := w.store.CheckRun(t.Context(), w.acct, made.ID)
	if err != nil || facts.Module != m.ID || !facts.Stack.IsZero() {
		t.Errorf("CheckRun = %+v, %v; want module %s and no stack", facts, err, m.ID)
	}
	if on, err := w.store.CheckRunsOnCommit(t.Context(), w.acct,
		[]kernel.ULID{w.stack, m.ID, {}}, in.Commit.Hash); err != nil || len(on) != 0 {
		t.Errorf("OnCommit = %+v, %v; want no module-owned run", on, err)
	}

	task := w.moduleRequest(m, kernel.RunTypeTask)
	var taskRun runsapi.CreatedRun
	w.quiet(t, func() {
		if taskRun, err = w.createThrough(t, c, task); err != nil || !taskRun.Created {
			t.Fatalf("Create of a module's task = %+v, %v", taskRun, err)
		}
	})
	var typ string
	if err := w.db.QueryRow(t.Context(), `SELECT type FROM runs WHERE account_id = $1 AND id = $2`,
		w.acct, taskRun.ID).Scan(&typ); err != nil || typ != "TASK" {
		t.Errorf("the task's stored type is %q, %v; want TASK", typ, err)
	}
	taskDocs := w.rawUpdates(t, taskRun.ID)
	if len(taskDocs) != 1 {
		t.Fatalf("%d run_updated documents of the task, want 1", len(taskDocs))
	}
	checkModuleUpdate(t, taskDocs[0], m)

	stackTask := runsapi.CreateRequest{
		Account: w.acct, Stack: w.stack, Type: kernel.RunTypeTask, Commit: moduleCommit(w),
		TriggeredBy: "alice", Mode: runsapi.None,
		Task: &kernel.Task{Command: "echo hi", SkipInitialization: true},
	}
	stackRun, err := w.createThrough(t, c, stackTask)
	if err != nil {
		t.Fatal(err)
	}
	stackDocs := w.rawUpdates(t, stackRun.ID)
	ns := w.now.UnixNano()
	at := w.now.Truncate(1000).UnixNano()
	wantDoc := fmt.Sprintf(`{"run": {"id": "%s", "type": "TASK", "flags": [], "state": "QUEUED", `+
		`"commit": {"tag": "", "url": "", "hash": "4f1c2d3", "author": "Alice", "message": "bump", `+
		`"created_at": %d}, "created_at": %d, "updated_at": %d, "triggered_by": "alice", `+
		`"drift_detection": false}, "note": null, "stack": {"id": "network", "name": "Network", `+
		`"ulid": "%s"}, "state": "QUEUED", "username": "alice", "policy_receipts": [], `+
		`"plan_policy_decision": null}`, stackRun.ID, ns, at, at, w.stack)
	if len(stackDocs) != 1 || stackDocs[0] != wantDoc {
		t.Errorf("the stack's task's documents are\n%q\nwant\n%s", stackDocs, wantDoc)
	}
	if strings.Contains(stackDocs[0], "is_module") {
		t.Errorf("a stack's run's document has is_module: %s", stackDocs[0])
	}

	refused := map[string]runsapi.CreateRequest{}
	both := w.moduleRequest(m, kernel.RunTypeTesting)
	both.Stack = w.stack
	refused["a stack and a module"] = both
	tracked := w.moduleRequest(m, kernel.RunTypeTracked)
	refused["a module's tracked run"] = tracked
	once := w.moduleRequest(m, kernel.RunTypeTesting)
	once.Mode = runsapi.OncePerCommit
	refused["a module's run once per commit"] = once
	refused["a stack's test run"] = runsapi.CreateRequest{
		Account: w.acct, Stack: w.stack, Type: kernel.RunTypeTesting, Commit: moduleCommit(w),
		TriggeredBy: "alice", Mode: runsapi.None,
	}
	for name, req := range refused {
		w.quiet(t, func() {
			if _, err := w.createThrough(t, c, req); !errors.Is(err, runsapi.ErrCreationInput) {
				t.Errorf("Create of %s = %v, want ErrCreationInput", name, err)
			}
		})
	}
}
