package pg_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/handover"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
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
		`"ulid": "%s"}, "state": "QUEUED", "username": "alice", "worker_pool": {"public": true}, "policy_receipts": [], `+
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
	refused["a stack's run with a title"] = runsapi.CreateRequest{
		Account: w.acct, Stack: w.stack, Type: kernel.RunTypeTask, Commit: moduleCommit(w),
		TriggeredBy: "alice", Mode: runsapi.None, Title: "default",
		Task: &kernel.Task{Command: "echo hi", SkipInitialization: true},
	}
	titled := w.moduleRequest(m, kernel.RunTypeTesting)
	titled.Title = "default"
	if got := w.read(t, w.mustCreateThrough(t, c, titled)); got.Title != "default" {
		t.Errorf("a module's run created with the title default reads %q", got.Title)
	}
	if got := w.read(t, w.mustCreateThrough(t, c, titled)); got.ExpectFailure != nil {
		t.Errorf("a module's run that is no test case expects failure %v, want nil", *got.ExpectFailure)
	}
	negative := w.moduleRequest(m, kernel.RunTypeTesting)
	expect := true
	negative.ExpectFailure = &expect
	if got := w.read(t, w.mustCreateThrough(t, c, negative)); got.ExpectFailure == nil || !*got.ExpectFailure {
		t.Errorf("a negative test case's run expects failure %v, want true", got.ExpectFailure)
	}
	for name, req := range refused {
		w.quiet(t, func() {
			if _, err := w.createThrough(t, c, req); !errors.Is(err, runsapi.ErrCreationInput) {
				t.Errorf("Create of %s = %v, want ErrCreationInput", name, err)
			}
		})
	}
}

// mustCreateThrough is createThrough that fails the test on an error.
func (w *world) mustCreateThrough(t *testing.T, c runsapi.Creator, in runsapi.CreateRequest) kernel.ULID {
	t.Helper()
	made, err := w.createThrough(t, c, in)
	if err != nil {
		t.Fatal(err)
	}
	return made.ID
}

// read reads run as the lifecycle moves it.
func (w *world) read(t *testing.T, run kernel.ULID) lifecycle.Run {
	t.Helper()
	var r lifecycle.Run
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		r, err = w.store.Lock(ctx, w.acct, run)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

// stateOf reads run's state.
func (w *world) stateOf(t *testing.T, run kernel.ULID) kernel.RunState {
	t.Helper()
	return w.read(t, run).State
}

// strayCalls are the calls the fake stacks domain received that name no
// stack it holds.
func (w *world) strayCalls() []string {
	w.stacks.mu.Lock()
	defer w.stacks.mu.Unlock()
	var out []string
	for _, call := range w.stacks.calls {
		_, id, _ := strings.Cut(call, " ")
		known := false
		for stack, st := range w.stacks.settings {
			known = known || id == stack.String() || id == st.Slug
		}
		if !known {
			out = append(out, call)
		}
	}
	return out
}

// claimSpaces is the access domain's claim fence over spaces, none of
// which is held elsewhere; a deleted space is held by no claim.
type claimSpaces struct {
	mu      sync.Mutex
	deleted map[kernel.ULID]bool
}

func (s *claimSpaces) TryHold(_ context.Context, _ kernel.AccountID, space kernel.ULID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.deleted[space], nil
}

// claimStacks is the stacks domain's claim fence, which records each
// call and holds no stack.
type claimStacks struct {
	mu    sync.Mutex
	calls []string
}

func (s *claimStacks) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, "Get "+id.String())
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

func (s *claimStacks) TryLockForRun(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Settings, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, "TryLockForRun "+id.String())
	return stacksapi.Settings{}, false, stacksapi.ErrNotFound
}

// readyModuleRun creates a run of typ of m and walks it to READY.
func (w *world) readyModuleRun(t *testing.T, m runsapi.Module, typ kernel.RunType) kernel.ULID {
	t.Helper()
	c, _ := w.internalCreator()
	id := w.mustCreateThrough(t, c, w.moduleRequest(m, typ))
	w.walk(t, w.scheduler(w.store))
	if st := w.stateOf(t, id); st != kernel.RunStateReady {
		t.Fatalf("the module's %s run is %s, want READY", typ, st)
	}
	return id
}

// TestAccModuleRunClaim claims a module's test run and task for a worker
// of the module's pool alone, through the owner fence, which holds the
// module's space and no stack: a run whose module's space is gone is
// claimed by none.
func TestAccModuleRunClaim(t *testing.T) {
	w := newWorld(t)
	pool, other := kernel.NewULID(), kernel.NewULID()
	spaces := &claimSpaces{deleted: map[kernel.ULID]bool{}}
	stacks := &claimStacks{}
	c := schedule.NewClaims(w.store, w.lc,
		schedule.OwnerFence{Spaces: spaces, Stacks: stacks, Modules: w.store})

	gone := vpcModule(w, kernel.NewULID(), &pool)
	spaces.deleted[gone.Space] = true
	w.readyModuleRun(t, gone, kernel.RunTypeTesting)
	if a, ok, err := w.take(t, c, pool, kernel.NewULID(), nil); err != nil || ok {
		t.Errorf("a claim took %+v, %t, %v of a module whose space is gone", a, ok, err)
	}
	delete(spaces.deleted, gone.Space)
	if _, err := w.db.Exec(t.Context(), `DELETE FROM runs WHERE account_id = $1`, w.acct); err != nil {
		t.Fatal(err)
	}

	m := vpcModule(w, kernel.NewULID(), &pool)
	for _, typ := range []kernel.RunType{kernel.RunTypeTesting, kernel.RunTypeTask} {
		run := w.readyModuleRun(t, m, typ)
		if a, ok, err := w.take(t, c, other, kernel.NewULID(), nil); err != nil || ok {
			t.Errorf("a worker of another pool took %+v, %t, %v", a, ok, err)
		}
		a, ok, err := w.take(t, c, pool, kernel.NewULID(), nil)
		if err != nil || !ok || a.Run != run || a.State != kernel.RunStatePreparing {
			t.Errorf("the module's pool took %+v, %t, %v; want %s PREPARING", a, ok, err, run)
		}
	}
	stacks.mu.Lock()
	defer stacks.mu.Unlock()
	if len(stacks.calls) != 0 {
		t.Errorf("the claim fenced stacks %q", stacks.calls)
	}
}

// TestAccModuleRunsScheduleInParallel walks a module's queued runs: its
// test runs become ready side by side and take no lock, while its tasks
// take the module's lock one at a time, as a stack's tasks take their
// stack's, and another module's task goes ready beside them. A stack's
// tracked run queued at the same time takes its stack's lock as before,
// and no module's run calls the stacks domain.
//
// ref: report 15 § 5.1
// ref: decision 0008 § "From QUEUED to READY"
func TestAccModuleRunsScheduleInParallel(t *testing.T) {
	w := newWorld(t)
	c, _ := w.internalCreator()
	s := w.scheduler(w.store)
	m := vpcModule(w, kernel.NewULID(), nil)
	first := w.mustCreateThrough(t, c, w.moduleRequest(m, kernel.RunTypeTesting))
	second := w.mustCreateThrough(t, c, w.moduleRequest(m, kernel.RunTypeTesting))
	tracked := mustCreate(t, w, kernel.RunTypeTracked, "abc123")
	w.walk(t, s)
	got, err := w.moduleRuns().Unended(t.Context(), w.acct, m.ID)
	want := []runsapi.UnendedRun{
		{ID: first, Type: kernel.RunTypeTesting, State: kernel.RunStateReady},
		{ID: second, Type: kernel.RunTypeTesting, State: kernel.RunStateReady},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Unended = %+v, %v; want %+v", got, err, want)
	}
	if st := w.state(t, tracked); st != kernel.RunStateReady {
		t.Errorf("the stack's tracked run is %s, want READY", st)
	}
	if stray := w.strayCalls(); len(stray) != 0 {
		t.Errorf("the module's runs called the stacks domain: %q", stray)
	}

	n := vpcModule(w, m.Space, nil)
	n.Slug, n.Name = "terraform-aws-subnet", "subnet"
	taskM1 := w.mustCreateThrough(t, c, w.moduleRequest(m, kernel.RunTypeTask))
	taskM2 := w.mustCreateThrough(t, c, w.moduleRequest(m, kernel.RunTypeTask))
	taskN := w.mustCreateThrough(t, c, w.moduleRequest(n, kernel.RunTypeTask))
	w.walk(t, s)
	for run, want := range map[kernel.ULID]kernel.RunState{
		taskM1: kernel.RunStateReady, taskM2: kernel.RunStateQueued, taskN: kernel.RunStateReady,
	} {
		if got := w.stateOf(t, run); got != want {
			t.Errorf("task %s is %s after the walk, want %s", run, got, want)
		}
	}
	r := w.mustMove(t, w.read(t, taskM1), kernel.RunStatePreparing, machine.DriverWorkerClaim)
	r = w.mustMove(t, r, kernel.RunStateInitializing, machine.DriverWorkerReport)
	r = w.mustMove(t, r, kernel.RunStatePerforming, machine.DriverWorkerReport)
	testRun := w.mustCreateThrough(t, c, w.moduleRequest(m, kernel.RunTypeTesting))
	w.walk(t, s)
	if got := w.stateOf(t, taskM2); got != kernel.RunStateQueued {
		t.Errorf("the second task is %s while the first performs, want QUEUED", got)
	}
	if got := w.stateOf(t, testRun); got != kernel.RunStateReady {
		t.Errorf("a test run is %s while the module's task performs, want READY", got)
	}
	w.mustMove(t, r, kernel.RunStateFinished, machine.DriverWorkerReport)
	w.walk(t, s)
	if got := w.stateOf(t, taskM2); got != kernel.RunStateReady {
		t.Errorf("the second task is %s once the first finished, want READY", got)
	}
	if stray := w.strayCalls(); len(stray) != 0 {
		t.Errorf("the module's runs called the stacks domain: %q", stray)
	}
	w.stacks.mu.Lock()
	defer w.stacks.mu.Unlock()
	for stack := range w.stacks.written {
		if stack != w.stack {
			t.Errorf("a projection was written of %s", stack)
		}
	}
}

// handoverSpaces answers the account's space slugs.
type handoverSpaces struct {
	accessapi.Spaces
	slugs map[kernel.ULID]string
}

func (s handoverSpaces) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	return s.slugs, nil
}

// handoverAccounts answers every account's slug as acme.
type handoverAccounts struct{}

func (handoverAccounts) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", nil }

// handoverEnvironment is the configuration domain, which records each
// resolution asked of it.
type handoverEnvironment struct {
	configapi.Environment
	calls []string
}

func (e *handoverEnvironment) Resolve(_ context.Context, _ kernel.AccountID, id kernel.ULID) (configapi.Resolved, error) {
	e.calls = append(e.calls, "Resolve "+id.String())
	return configapi.Resolved{}, nil
}

func (e *handoverEnvironment) ResolveWithHooks(_ context.Context, _ kernel.AccountID, id kernel.ULID, _ map[string][]string) (configapi.Resolved, error) {
	e.calls = append(e.calls, "ResolveWithHooks "+id.String())
	return configapi.Resolved{}, nil
}

// handoverTokens mints tokens, recording each request.
type handoverTokens struct {
	inRun      []accessapi.InRunRequest
	federation []accessapi.FederationRequest
}

func (h *handoverTokens) InRunToken(_ context.Context, r accessapi.InRunRequest) (accessapi.Token, error) {
	h.inRun = append(h.inRun, r)
	return accessapi.Token{Raw: "in-run"}, nil
}

func (h *handoverTokens) FederationToken(_ context.Context, r accessapi.FederationRequest) (accessapi.Token, error) {
	if r.RunType == kernel.RunTypeParse {
		// The access domain mints no federation token for a PARSE run.
		return accessapi.Token{}, errors.New("no federation token for a PARSE run")
	}
	h.federation = append(h.federation, r)
	return accessapi.Token{Raw: "oidc"}, nil
}

// handoverCredentials is the cloud domain, which records each request and
// answers phase.
type handoverCredentials struct {
	calls []cloudapi.PhaseRequest
	phase cloudapi.Phase
}

func (c *handoverCredentials) ForPhase(_ context.Context, r cloudapi.PhaseRequest) (cloudapi.Phase, error) {
	c.calls = append(c.calls, r)
	return c.phase, nil
}

// allFeatures allows every feature to every account.
type allFeatures struct{}

func (allFeatures) AllowAccount(context.Context, kernel.OrganizationID, kernel.AccountID, string) error {
	return nil
}

// moduleSources answers every module's source as an archive, recording
// each request.
type moduleSources struct{ calls []string }

func (s *moduleSources) Source(_ context.Context, _ kernel.AccountID, module, run kernel.ULID, req runsapi.SourceRequest) (runsapi.Source, error) {
	s.calls = append(s.calls, module.String()+" "+run.String()+" "+req.Commit)
	return runsapi.Source{Archive: "acct/" + run.String()}, nil
}

// sourceSigner signs a GET of any object as a URL naming its store and
// key.
type sourceSigner struct{}

func (sourceSigner) SignGet(_ context.Context, store objectstore.Name, key string) (objectstore.Signed, error) {
	return objectstore.Signed{URL: "https://store.test/" + string(store) + "/" + key}, nil
}

// moduleCatalog lists one release of each tool a module's run mounts.
type moduleCatalog struct{}

func (moduleCatalog) Versions(_ context.Context, v vendorsapi.Vendor) ([]string, error) {
	return []string{map[vendorsapi.Vendor]string{vendorsapi.Terraform: "1.5.7", vendorsapi.OpenTofu: "1.10.0"}[v]}, nil
}

func (moduleCatalog) Effective(_ context.Context, _ vendorsapi.Vendor, constraints string) (string, error) {
	return constraints, nil
}

// moduleHandover is a module's run's handover and the fakes it reads.
type moduleHandover struct {
	service     *handover.Service
	environment *handoverEnvironment
	tokens      *handoverTokens
	credentials *handoverCredentials
	sources     *moduleSources
}

// moduleHandover is a handover service of w's whose spaces have slugs.
func (w *world) moduleHandover(slugs map[kernel.ULID]string, bound bool) moduleHandover {
	h := moduleHandover{
		environment: &handoverEnvironment{}, tokens: &handoverTokens{},
		credentials: &handoverCredentials{}, sources: &moduleSources{},
	}
	org := kernel.OrganizationID{ULID: kernel.NewULID()}
	h.service = handover.New(handover.Deps{
		Store: w.store, Stacks: w.stacks, Spaces: handoverSpaces{slugs: slugs},
		Accounts: handoverAccounts{}, Environment: h.environment, Tokens: h.tokens,
		Features: allFeatures{}, Objects: sourceSigner{}, MaxSourceArchive: 2 << 30,
		Catalog: moduleCatalog{},
		Organization: func(context.Context, kernel.AccountID) (kernel.OrganizationID, error) {
			return org, nil
		},
	})
	h.service.BindCredentials(h.credentials)
	h.service.BindSources(w.sources)
	if bound {
		h.service.BindModuleSources(h.sources)
	}
	return h
}

// handOver hands run over through h in a transaction of its own.
func (w *world) handOver(t *testing.T, h moduleHandover, run kernel.ULID) (workersapi.Handover, error) {
	t.Helper()
	var out workersapi.Handover
	err := w.in(t, func(ctx context.Context) error {
		var err error
		out, err = h.service.Handover(ctx, run)
		return err
	})
	return out, err
}

// claimed creates in's run, walks it to READY and claims it for a worker
// of pool.
func (w *world) claimed(t *testing.T, in runsapi.CreateRequest, pool kernel.ULID) kernel.ULID {
	t.Helper()
	c, _ := w.internalCreator()
	id := w.mustCreateThrough(t, c, in)
	w.walk(t, w.scheduler(w.store))
	claims := schedule.NewClaims(w.store, w.lc, schedule.OwnerFence{
		Spaces: &claimSpaces{deleted: map[kernel.ULID]bool{}}, Stacks: &claimStacks{}, Modules: w.store,
	})
	if a, ok, err := w.take(t, claims, pool, kernel.NewULID(), nil); err != nil || !ok || a.Run != id {
		t.Fatalf("the claim took %+v, %t, %v; want %s", a, ok, err, id)
	}
	return id
}

// TestAccModuleRunHandover hands over a module's claimed test run and task
// with a specification built from the module as the run's creation
// carried it: its stack slot names the module, its environment is the
// request's configuration elements, it has no state backend, and its
// source is the archive of the module's own tree, with no credential,
// and its project root is the test case's, relative to that tree. The in-run token's slug
// and the federation token's caller are the module's, neither the
// stacks nor the configuration domain is asked anything, and the cloud
// domain is asked for the test run alone, a task using no cloud
// credentials. A PARSE run, which runs no command, is handed over with
// no federation token and downloads no tool.
//
// ref: decision 0006 § "In-run API token"
// ref: decision 0006 § "OIDC federation token"
// ref: report 15 § 2.2
func TestAccModuleRunHandover(t *testing.T) {
	w := newWorld(t)
	pool, space := kernel.NewULID(), kernel.NewULID()
	m := vpcModule(w, space, &pool)
	mode := "0600"
	elements := []runsapi.ConfigElement{
		{Name: "REGION", Value: []byte("eu-west-1")},
		{Name: "TOKEN", WriteOnly: true, Value: []byte("s3cret")},
		{
			Name: "/mnt/workspace/settings.json", FileMount: true, FileMode: &mode, Checksum: "abc",
			Value: []byte(`{"a":1}`),
		},
	}
	region := "eu-west-1"
	wantEnv := []workersapi.Variable{{Name: "REGION", Value: &region}, {Name: "TOKEN", WriteOnly: true}}
	wantFiles := []workersapi.File{{
		Path: "/mnt/workspace/settings.json", Mode: &mode, Checksum: "abc",
		Content: []byte(`{"a":1}`),
	}}
	h := w.moduleHandover(map[kernel.ULID]string{space: "team"}, true)

	for _, typ := range []kernel.RunType{kernel.RunTypeTesting, kernel.RunTypeTask, kernel.RunTypeParse} {
		in := w.moduleRequest(m, typ)
		in.ConfigElements = elements
		var root *string
		var hooks map[string][]string
		vendorConfig := json.RawMessage(nil)
		wantTool := &workersapi.SpecTool{Name: "terraform", Version: "1.5.7", Download: true}
		if typ == kernel.RunTypeTesting {
			caseRoot := "examples/basic"
			in.RuntimeConfig, root = json.RawMessage(
				`{"projectRoot":"examples/basic","workflowTool":"OPEN_TOFU","hooks":{"after_run":["echo done"]}}`), &caseRoot
			hooks = map[string][]string{"after_run": {"echo done"}}
			vendorConfig = json.RawMessage(`{"workflowTool":"OPEN_TOFU"}`)
			wantTool = &workersapi.SpecTool{Name: "tofu", Version: "1.10.0", Download: true}
		}
		asked, minted := len(h.credentials.calls), len(h.tokens.federation)
		run := w.claimed(t, in, pool)
		var got workersapi.Handover
		w.quiet(t, func() {
			var err error
			if got, err = w.handOver(t, h, run); err != nil {
				t.Fatalf("Handover of the module's %s run = %v", typ, err)
			}
		})
		spec := got.Spec
		wantStack := workersapi.SpecStack{
			ID: m.ID, Slug: "terraform-aws-vpc", Name: "vpc", Space: "team", Labels: []string{"a"},
			Repository: "terraform-aws-vpc", Branch: "main", ProjectRoot: root,
			Vendor: "terraform", VendorConfig: vendorConfig,
		}
		if !reflect.DeepEqual(spec.Stack, wantStack) {
			t.Errorf("%s stack %+v, want %+v", typ, spec.Stack, wantStack)
		}
		if typ == kernel.RunTypeParse {
			wantTool.Download = false
		}
		if spec.Tool == nil || spec.Tool.Name != wantTool.Name || spec.Tool.Version != wantTool.Version ||
			spec.Tool.Download != wantTool.Download || !reflect.DeepEqual(spec.Hooks, hooks) {
			t.Errorf("%s tool %+v, hooks %v; want %+v, %v", typ, spec.Tool, spec.Hooks, wantTool, hooks)
		}
		wantSource := workersapi.SpecSource{
			Kind: workersapi.SourceArchive, URL: "https://store.test/sources/acct/" + run.String(),
			SparsePaths: spec.Source.SparsePaths,
		}
		if !reflect.DeepEqual(spec.Source, wantSource) {
			t.Errorf("%s source %+v, want %+v", typ, spec.Source, wantSource)
		}
		if strings.Contains(strings.ToLower(string(got.Secrets.Reveal())), "credential") {
			t.Errorf("%s secrets carry a source credential", typ)
		}
		if !reflect.DeepEqual(spec.Environment, wantEnv) || !reflect.DeepEqual(spec.Files, wantFiles) {
			t.Errorf("%s environment %+v, files %+v", typ, spec.Environment, spec.Files)
		}
		if !strings.Contains(string(got.Secrets.Reveal()), `"TOKEN":"s3cret"`) {
			t.Errorf("%s secrets lack the write-only element", typ)
		}
		if spec.StateBackend != nil {
			t.Errorf("%s state backend %+v, want none", typ, spec.StateBackend)
		}
		wantTask := (*kernel.Task)(nil)
		if typ == kernel.RunTypeTask {
			wantTask = &kernel.Task{Command: "echo hi", SkipInitialization: true}
		}
		if !reflect.DeepEqual(spec.Task, wantTask) {
			t.Errorf("%s task %+v, want %+v", typ, spec.Task, wantTask)
		}
		if want := m.ID.String() + " " + run.String() + " " + in.Commit.Hash; len(h.sources.calls) == 0 ||
			h.sources.calls[len(h.sources.calls)-1] != want {
			t.Errorf("%s sources %q, want %q last", typ, h.sources.calls, want)
		}
		tok := h.tokens.inRun[len(h.tokens.inRun)-1]
		if typ == kernel.RunTypeParse {
			if tok.Slug != "terraform-aws-vpc" || tok.Run != run || len(h.tokens.federation) != minted {
				t.Errorf("PARSE in-run %+v, %d federation tokens", tok, len(h.tokens.federation)-minted)
			}
			continue
		}
		fed := h.tokens.federation[len(h.tokens.federation)-1]
		if tok.Slug != "terraform-aws-vpc" || tok.Run != run || fed.CallerType != accessapi.FederationModule ||
			fed.Caller != "terraform-aws-vpc" || fed.RunType != typ || fed.Run != run {
			t.Errorf("%s in-run %+v, federation %+v", typ, tok, fed)
		}
		if scope := handover.Scope(fed.RunType, fed.Phase, fed.Autodeploy); scope != cloudapi.ScopeWrite {
			t.Errorf("%s federation scope %s, want write", typ, scope)
		}
		if wantAsked := asked + map[kernel.RunType]int{kernel.RunTypeTesting: 1}[typ]; len(h.credentials.calls) != wantAsked {
			t.Errorf("%s asked the cloud domain %d times, want %d", typ, len(h.credentials.calls)-asked, wantAsked-asked)
		}
	}
	if len(h.environment.calls) != 0 {
		t.Errorf("the configuration domain received %q", h.environment.calls)
	}

	unbound := w.moduleHandover(map[kernel.ULID]string{space: "team"}, false)
	run := w.claimed(t, w.moduleRequest(m, kernel.RunTypeTesting), pool)
	if _, err := w.handOver(t, unbound, run); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Handover with no module sources = %v, want ErrUnavailable", err)
	}
}

// recordingEvaluator is the policies domain, attaching no policy to any
// target and recording each evaluation asked of it.
type recordingEvaluator struct {
	mu       sync.Mutex
	requests []policyapi.EvaluationRequest
}

func (e *recordingEvaluator) Evaluate(_ context.Context, req policyapi.EvaluationRequest) (policyapi.Evaluation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, req)
	return policyapi.Evaluation{Type: req.Type, Outcome: policyapi.NoPolicies}, nil
}

// report sends run's worker's report of event in state through s, at the
// run's current state version.
func (w *world) report(t *testing.T, s *report.Service, run kernel.ULID, state kernel.RunState, event workersapi.ReportEvent, delta *kernel.PlanDelta) {
	t.Helper()
	version := w.read(t, run).Version
	if err := w.in(t, func(ctx context.Context) error {
		_, err := s.Report(ctx, run, workersapi.Report{
			StateVersion: version, State: state, Event: event, Delta: delta,
		})
		return err
	}); err != nil {
		t.Fatalf("report of %s %s: %v", state, event, err)
	}
}

// stepStates are the states of run's transitions in order.
func (w *world) stepStates(t *testing.T, run kernel.ULID) []string {
	t.Helper()
	steps := w.steps(t, run)
	out := make([]string, 0, len(steps))
	for _, s := range steps {
		out = append(out, s.State)
	}
	return out
}

// TestAccModuleRunLifecycle reports a module's test runs and tasks through
// their phases: a test run plans, applies and destroys with no
// confirmation, a failed initialization or plan ends it FAILED with no
// destroy, and a task performs its command; none is evaluated against a
// stack, projects a stack's state or ends a stack's deletion, and each
// left READY is canceled by its pickup timer.
//
// ref: report 15 § 5.1
// ref: decision 0008 § "Timeouts and timers"
func TestAccModuleRunLifecycle(t *testing.T) {
	w := newWorld(t)
	pool := kernel.NewULID()
	m := vpcModule(w, kernel.NewULID(), &pool)
	policies := &recordingEvaluator{}
	s := report.New(report.Deps{
		DB: w.db, Store: w.store, Objects: keptLogs{}, Lifecycle: w.lc, Stacks: w.stacks, Policies: policies,
		Spaces: &creationSpaces{account: w.acct},
	})
	started, succeeded, failed := workersapi.ReportStarted, workersapi.ReportSucceeded, workersapi.ReportFailed
	initializing := kernel.RunStateInitializing
	planning, applying := kernel.RunStatePlanning, kernel.RunStateApplying
	before := []string{"QUEUED", "READY", "PREPARING", "INITIALIZING"}

	finished := w.claimed(t, w.moduleRequest(m, kernel.RunTypeTesting), pool)
	w.report(t, s, finished, initializing, started, nil)
	w.report(t, s, finished, initializing, succeeded, nil)
	w.report(t, s, finished, planning, succeeded, &kernel.PlanDelta{Add: 1})
	w.report(t, s, finished, applying, succeeded, nil)
	w.report(t, s, finished, kernel.RunStateDestroying, succeeded, nil)
	if got, want := w.stepStates(t, finished),
		append(slices.Clone(before), "PLANNING", "APPLYING", "DESTROYING", "FINISHED"); !slices.Equal(got, want) {
		t.Errorf("a test run's steps %v, want %v", got, want)
	}

	planFailed := w.claimed(t, w.moduleRequest(m, kernel.RunTypeTesting), pool)
	w.report(t, s, planFailed, initializing, started, nil)
	w.report(t, s, planFailed, initializing, succeeded, nil)
	w.report(t, s, planFailed, planning, failed, nil)
	if got, want := w.stepStates(t, planFailed), append(slices.Clone(before), "PLANNING", "FAILED"); !slices.Equal(got, want) {
		t.Errorf("a failed plan's steps %v, want %v", got, want)
	}
	initFailed := w.claimed(t, w.moduleRequest(m, kernel.RunTypeTesting), pool)
	w.report(t, s, initFailed, initializing, started, nil)
	w.report(t, s, initFailed, initializing, failed, nil)
	if got, want := w.stepStates(t, initFailed), append(slices.Clone(before), "FAILED"); !slices.Equal(got, want) {
		t.Errorf("a failed initialization's steps %v, want %v", got, want)
	}

	performed := w.claimed(t, w.moduleRequest(m, kernel.RunTypeTask), pool)
	w.report(t, s, performed, initializing, started, nil)
	w.report(t, s, performed, initializing, succeeded, nil)
	w.report(t, s, performed, kernel.RunStatePerforming, succeeded, nil)
	if got, want := w.stepStates(t, performed),
		append(slices.Clone(before), "PERFORMING", "FINISHED"); !slices.Equal(got, want) {
		t.Errorf("a task's steps %v, want %v", got, want)
	}
	commandFailed := w.claimed(t, w.moduleRequest(m, kernel.RunTypeTask), pool)
	w.report(t, s, commandFailed, initializing, started, nil)
	w.report(t, s, commandFailed, initializing, succeeded, nil)
	w.report(t, s, commandFailed, kernel.RunStatePerforming, failed, nil)
	if got, want := w.stepStates(t, commandFailed),
		append(slices.Clone(before), "PERFORMING", "FAILED"); !slices.Equal(got, want) {
		t.Errorf("a failed command's steps %v, want %v", got, want)
	}

	if stray := w.strayCalls(); len(stray) != 0 {
		t.Errorf("the module's runs called the stacks domain: %q", stray)
	}
	if len(w.stacks.written) != 0 || len(w.stacks.destroyed) != 0 {
		t.Errorf("projections %v, destroyed %v", w.stacks.written, w.stacks.destroyed)
	}
	for _, req := range policies.requests {
		if req.Target.Kind == policyapi.StackTarget || req.Type == policyapi.Task {
			t.Errorf("a module's run was evaluated as %+v", req)
		}
	}

	c, _ := w.internalCreator()
	now := w.now.Truncate(time.Microsecond)
	idle := map[kernel.ULID]time.Duration{}
	for typ, age := range map[kernel.RunType]time.Duration{
		kernel.RunTypeTesting: 2 * 24 * time.Hour, kernel.RunTypeTask: 7 * 24 * time.Hour,
	} {
		other := vpcModule(w, m.Space, nil)
		id := w.mustCreateThrough(t, c, w.moduleRequest(other, typ))
		w.walk(t, w.scheduler(w.store))
		idle[id] = age
	}
	for id, age := range idle {
		if _, err := w.db.Exec(t.Context(), `UPDATE runs SET state_changed_at = $2 WHERE id = $1`,
			id, now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.timers().Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id := range idle {
		if st := w.stateOf(t, id); st != kernel.RunStateCanceled {
			t.Errorf("a module's run left READY past its pickup timer is %s, want CANCELED", st)
		}
	}
}

// setState puts run in state, as its transitions would.
func (w *world) setState(t *testing.T, run kernel.ULID, state kernel.RunState) {
	t.Helper()
	if _, err := w.db.Exec(t.Context(), `UPDATE runs SET state = $2 WHERE id = $1`, run, string(state)); err != nil {
		t.Fatal(err)
	}
}

// TestAccModuleRunAccess answers a module's run's space, liveness and
// state grant without a stack: its in-run token is live in the states a
// stack's run's is, the run's space is its module's, and on any stack's
// state it reads at most, as a run on another stack does, never locking
// or writing.
//
// ref: decision 0006 § "In-run API token"
// ref: decision 0010 § "Who may call what"
// ref: report 15 § 2
func TestAccModuleRunAccess(t *testing.T) {
	w := newWorld(t)
	c, _ := w.internalCreator()
	m := vpcModule(w, kernel.NewULID(), nil)
	reader := w.reader(w.access())
	states := core.New(w.store)
	stackRun := mustCreate(t, w, kernel.RunTypeTracked, "abc123").ID
	other := kernel.NewULID()
	for _, typ := range []kernel.RunType{kernel.RunTypeTesting, kernel.RunTypeTask} {
		run := w.mustCreateThrough(t, c, w.moduleRequest(m, typ))
		for _, state := range kernel.RunStates() {
			w.setState(t, run, state)
			w.setState(t, stackRun, state)
			got, err := reader.RunAccess(t.Context(), w.acct, run)
			theirs, _ := reader.RunAccess(t.Context(), w.acct, stackRun)
			want := accessapi.RunAccess{Space: m.Space, Live: theirs.Live}
			if err != nil || got != want {
				t.Errorf("%s %s RunAccess = %+v, %v; want %+v", typ, state, got, err, want)
			}
			stackGrant, _ := states.Access(t.Context(), stackRun, other)
			for _, stack := range []kernel.ULID{w.stack, other, {}} {
				g, err := states.Access(t.Context(), run, stack)
				if err != nil || g.Read != stackGrant.Read || g.Lock != runsapi.StateLockNone || g.Write {
					t.Errorf("%s %s Access on %s = %+v, %v; want Read %t alone", typ, state, stack, g, err,
						stackGrant.Read)
				}
			}
		}
		w.setState(t, run, kernel.RunStatePerforming)
		if got, _ := reader.RunAccess(t.Context(), w.acct, run); typ == kernel.RunTypeTask && !got.Live {
			t.Errorf("a module's task is not live while it performs")
		}
		w.setState(t, run, kernel.RunStateFinished)
		if got, _ := reader.RunAccess(t.Context(), w.acct, run); got.Live {
			t.Errorf("a module's %s run is live once it finished", typ)
		}
		if space, err := reader.SpaceOf(t.Context(), w.acct, run.String()); err != nil || space != m.Space {
			t.Errorf("SpaceOf = %s, %v; want the module's %s", space, err, m.Space)
		}
	}
}

// TestAccModuleRunsDeleted deletes a module's runs in its deletion's
// transaction once none is under way, leaving another module's, and an
// account's purge deletes the rest.
func TestAccModuleRunsDeleted(t *testing.T) {
	w := newWorld(t)
	c, _ := w.internalCreator()
	s := w.scheduler(w.store)
	m, n := vpcModule(w, kernel.NewULID(), nil), vpcModule(w, kernel.NewULID(), nil)
	ended := w.mustCreateThrough(t, c, w.moduleRequest(m, kernel.RunTypeTesting))
	w.mustMove(t, w.read(t, ended), kernel.RunStateCanceled, machine.DriverAPI)
	ready := w.mustCreateThrough(t, c, w.moduleRequest(m, kernel.RunTypeTesting))
	theirs := w.mustCreateThrough(t, c, w.moduleRequest(n, kernel.RunTypeTesting))
	w.walk(t, s)
	deleting := func() error {
		return w.in(t, func(ctx context.Context) error { return w.moduleRuns().Deleting(ctx, w.acct, m.ID) })
	}
	if err := deleting(); !errors.Is(err, runsapi.ErrModuleRunsActive) {
		t.Errorf("Deleting with a READY run = %v, want ErrModuleRunsActive", err)
	}
	w.mustMove(t, w.read(t, ready), kernel.RunStateCanceled, machine.DriverAPI)
	if err := deleting(); err != nil {
		t.Fatalf("Deleting = %v", err)
	}
	if got, err := w.moduleRuns().Unended(t.Context(), w.acct, m.ID); err != nil || len(got) != 0 {
		t.Errorf("Unended of the deleted module = %+v, %v", got, err)
	}
	if got, err := w.moduleRuns().Unended(t.Context(), w.acct, n.ID); err != nil || len(got) != 1 || got[0].ID != theirs {
		t.Errorf("Unended of another module = %+v, %v; want %s", got, err, theirs)
	}
	reader := w.reader(w.access())
	for _, run := range []kernel.ULID{ended, ready} {
		if _, err := reader.SpaceOf(t.Context(), w.acct, run.String()); !errors.Is(err, accessapi.ErrNoSubject) {
			t.Errorf("SpaceOf a deleted run = %v, want ErrNoSubject", err)
		}
	}
	for done := false; !done; {
		var err error
		if done, err = w.store.Purge(t.Context(), w.acct, 100); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := w.moduleRuns().Unended(t.Context(), w.acct, n.ID); err != nil || len(got) != 0 {
		t.Errorf("Unended after the account's purge = %+v, %v", got, err)
	}
}

// TestAccModuleRunCloudCredentials hands over a module's claimed test run
// with the cloud domain bound: the handover asks it once for the write
// side of the module's attachments, naming the module and no stack, and
// the specification carries the phase's variables, the roles its worker
// assumes and the Entra exchange it makes, as a stack's run carries them.
//
// ref: decision 0006 "AWS external ID and session name"
func TestAccModuleRunCloudCredentials(t *testing.T) {
	w := newWorld(t)
	pool, space := kernel.NewULID(), kernel.NewULID()
	m := vpcModule(w, space, &pool)
	h := w.moduleHandover(map[kernel.ULID]string{space: "team"}, true)
	deploy, azure := kernel.NewULID(), kernel.NewULID()
	h.credentials.phase = cloudapi.Phase{
		Environment: []cloudapi.Variable{
			{Name: cloudapi.AWSAccessKeyID, Value: "ASIA1", Secret: true},
			{Name: cloudapi.ARMClientID, Value: "app"},
		},
		WorkerAssumptions: []cloudapi.Assumption{{
			Integration: deploy, IntegrationName: "deploy", AssumeWith: cloudapi.AssumeWithWorkerCredentials,
			RoleARN: "arn:aws:iam::222222222222:role/deploy", ExternalID: "acme@deploy@terraform-aws-vpc@write",
			SessionName: "run@terraform-aws-vpc@acme", DurationSeconds: 3600,
			Tags: map[string]string{"stack": "terraform-aws-vpc"},
		}},
		AzureExchange: &cloudapi.AzureExchange{
			Integration: azure, IntegrationName: "prod", TenantID: "tenant", ClientID: "app",
			Provider: cloudapi.IdentityAzureManaged,
		},
	}
	run := w.claimed(t, w.moduleRequest(m, kernel.RunTypeTesting), pool)
	var got workersapi.Handover
	w.quiet(t, func() {
		var err error
		if got, err = w.handOver(t, h, run); err != nil {
			t.Fatalf("Handover of the module's test run = %v", err)
		}
	})
	want := []cloudapi.PhaseRequest{{Account: w.acct, Module: &m.ID, Run: run, Scope: cloudapi.ScopeWrite}}
	if !reflect.DeepEqual(h.credentials.calls, want) {
		t.Fatalf("the cloud domain received %+v, want %+v", h.credentials.calls, want)
	}
	spec := got.Spec
	region, app := "eu-west-1", "app"
	wantEnv := []workersapi.Variable{
		{Name: cloudapi.ARMClientID, Value: &app},
		{Name: cloudapi.AWSAccessKeyID, WriteOnly: true},
		{Name: "REGION", Value: &region},
	}
	if !reflect.DeepEqual(spec.Environment, wantEnv) {
		t.Errorf("environment %+v, want %+v", spec.Environment, wantEnv)
	}
	if !strings.Contains(string(got.Secrets.Reveal()), `"`+cloudapi.AWSAccessKeyID+`":"ASIA1"`) {
		t.Error("the secrets lack the phase's secret variable")
	}
	wantAssumptions := []workersapi.CloudAssumption{{
		Integration: deploy, IntegrationName: "deploy", AssumeWith: string(cloudapi.AssumeWithWorkerCredentials),
		RoleARN: "arn:aws:iam::222222222222:role/deploy", ExternalID: "acme@deploy@terraform-aws-vpc@write",
		SessionName: "run@terraform-aws-vpc@acme", DurationSeconds: 3600,
		Tags: map[string]string{"stack": "terraform-aws-vpc"},
	}}
	if !reflect.DeepEqual(spec.CloudAssumptions, wantAssumptions) {
		t.Errorf("assumptions %+v, want %+v", spec.CloudAssumptions, wantAssumptions)
	}
	wantExchange := &workersapi.AzureExchange{
		Integration: azure, IntegrationName: "prod", TenantID: "tenant", ClientID: "app",
		Provider: workersapi.IdentityProvider(cloudapi.IdentityAzureManaged),
	}
	if !reflect.DeepEqual(spec.AzureExchange, wantExchange) {
		t.Errorf("exchange %+v, want %+v", spec.AzureExchange, wantExchange)
	}
}
