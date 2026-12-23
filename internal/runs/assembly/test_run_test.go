package assembly

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// TestMain migrates the platform stream, for the jobs and the keys, and
// the runs stream.
func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream(), Stream())) }

// heldSpaces is the access domain's spaces, holding every space.
type heldSpaces struct{ accessapi.Spaces }

func (heldSpaces) Hold(ctx context.Context, _ kernel.AccountID, _ kernel.ULID) error {
	if !tx.In(ctx) {
		return runsapi.ErrNoTransaction
	}
	return nil
}

func (heldSpaces) TryHold(context.Context, kernel.AccountID, kernel.ULID) (bool, error) {
	return true, nil
}

// noStacks is the stacks domain's claim fence, which has no stack.
type noStacks struct{}

func (noStacks) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

func (noStacks) TryLockForRun(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, bool, error) {
	return stacksapi.Settings{}, false, stacksapi.ErrNotFound
}

// updates is the outbox, keeping each run_updated document by its run.
type updates struct {
	mu   sync.Mutex
	docs map[kernel.ULID][]runsapi.Updated
}

func (u *updates) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	if ev.Kind != runsapi.UpdatedKind {
		return ev, nil
	}
	var doc runsapi.Updated
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		return ev, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.docs[doc.Run.ID] = append(u.docs[doc.Run.ID], doc)
	return ev, nil
}

// testRuns is the runs domain over a database, with one module whose
// test runs a worker of its private pool takes.
type testRuns struct {
	db      *pgxpool.Pool
	domain  *Domain
	acct    kernel.AccountID
	module  runsapi.Module
	updates *updates
	jobs    *queue.Queue
	keys    *crypt.Keyring

	mu  sync.Mutex
	now time.Time
}

func newTestRuns(t *testing.T, opts ...func(*Deps)) *testRuns {
	t.Helper()
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	p, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := crypt.Load(t.Context(), db, p)
	if err != nil {
		t.Fatal(err)
	}
	pool := kernel.NewULID()
	w := &testRuns{
		db: db, acct: kernel.NewAccountID(), jobs: queue.New(db), keys: keys,
		updates: &updates{docs: map[kernel.ULID][]runsapi.Updated{}},
		now:     time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
		module: runsapi.Module{
			ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", TerraformProvider: "aws",
			Space: kernel.NewULID(), WorkerPool: &pool, Repository: "terraform-aws-vpc",
			Branch: "main",
		},
	}
	deps := Deps{
		DB: db, Keys: keys, Spaces: heldSpaces{}, ClaimSpaces: heldSpaces{}, ClaimStacks: noStacks{},
		Events: w.updates, Jobs: w.jobs, Now: w.clock, Settings: DefaultSettings(),
	}
	for _, o := range opts {
		o(&deps)
	}
	w.domain = New(deps)
	return w
}

// clock is the domain's time.
func (w *testRuns) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

// in runs f in a transaction of its own.
func (w *testRuns) in(t *testing.T, f func(ctx context.Context) error) error {
	t.Helper()
	return tx.Do(t.Context(), w.db, tx.Options{}, f)
}

// create creates a test run of w's module.
func (w *testRuns) create(t *testing.T) kernel.ULID {
	t.Helper()
	var made runsapi.CreatedRun
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		made, err = w.domain.Creator().Create(ctx, runsapi.CreateRequest{
			Account: w.acct, Type: kernel.RunTypeTesting, TriggeredBy: "alice", Mode: runsapi.None,
			Commit: runsapi.Commit{
				Hash: "4f1c2d3", Branch: "main", Message: "bump", AuthorName: "Alice",
				Timestamp: w.clock(),
			},
			Module: &w.module, Title: "default",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return made.ID
}

// walk runs the run.schedule jobs waiting, which move w's queued runs to
// READY.
func (w *testRuns) walk(t *testing.T) {
	t.Helper()
	var handle queue.Handler
	for _, r := range w.domain.Jobs() {
		if r.Kind.Name == "run.schedule" {
			handle = r.Handler
		}
	}
	jobs, err := w.jobs.Claim(t.Context(), queue.Default, []string{"run.schedule"}, 100, time.Minute,
		"test")
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if err := handle(t.Context(), j); err != nil {
			t.Fatal(err)
		}
	}
}

// claim claims a READY run of w's module for worker, which it moves to
// PREPARING.
func (w *testRuns) claim(t *testing.T, worker kernel.ULID) workersapi.Assignment {
	t.Helper()
	var (
		a  workersapi.Assignment
		ok bool
	)
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		a, ok, err = w.domain.Scheduler().Claim(ctx, workersapi.Claim{
			Account: w.acct, Pool: *w.module.WorkerPool, Worker: worker, Preparing: 5 * time.Minute,
		})
		return err
	}); err != nil || !ok {
		t.Fatalf("Claim = %+v, %t, %v", a, ok, err)
	}
	return a
}

// report hands run's worker's report r to the domain.
func (w *testRuns) report(t *testing.T, run kernel.ULID, r workersapi.Report) (workersapi.Step, error) {
	t.Helper()
	var s workersapi.Step
	err := w.in(t, func(ctx context.Context) error {
		var err error
		s, err = w.domain.Reports().Report(ctx, run, r)
		return err
	})
	return s, err
}

// mustReport is report that fails the test on an error.
func (w *testRuns) mustReport(t *testing.T, run kernel.ULID, r workersapi.Report) workersapi.Step {
	t.Helper()
	s, err := w.report(t, run, r)
	if err != nil {
		t.Fatalf("Report %s %s = %v", r.State, r.Event, err)
	}
	return s
}

// claimed creates a test run of w's module and has a worker claim it,
// answering the run, its worker and the claim's step.
func (w *testRuns) claimed(t *testing.T) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	run := w.create(t)
	w.walk(t)
	worker := kernel.NewULID()
	a := w.claim(t, worker)
	if a.Run != run || a.State != kernel.RunStatePreparing {
		t.Fatalf("the claim took %+v, want %s PREPARING", a, run)
	}
	return run, worker, workersapi.Step{State: a.State, StateVersion: a.StateVersion}
}

// initializing reports a claimed test run started in INITIALIZING.
func (w *testRuns) initializing(t *testing.T) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	run, worker, s := w.claimed(t)
	s = w.mustReport(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStateInitializing, Event: workersapi.ReportStarted,
	})
	return run, worker, s
}

// planning reports a test run's initialization succeeded.
func (w *testRuns) planning(t *testing.T) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	run, worker, s := w.initializing(t)
	s = w.mustReport(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStateInitializing,
		Event: workersapi.ReportSucceeded,
	})
	return run, worker, s
}

// applying reports a test run's plan succeeded, which the plan decision
// moves on to APPLYING.
func (w *testRuns) applying(t *testing.T) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	run, worker, s := w.planning(t)
	s = w.mustReport(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded,
		Delta: &kernel.PlanDelta{Add: 1, Resources: 1},
	})
	if s.State != kernel.RunStateApplying {
		t.Fatalf("the plan decision answered %+v, want APPLYING", s)
	}
	return run, worker, s
}

// history reads run's states through version, oldest first.
func (w *testRuns) history(t *testing.T, run kernel.ULID, version int64) []kernel.RunState {
	t.Helper()
	h, err := w.domain.HistoryAt(t.Context(), w.acct, run, version)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]kernel.RunState, 0, len(h.Transitions))
	for _, s := range h.Transitions {
		out = append(out, s.State)
	}
	return out
}

// note is the note of the transition run's run_updated documents name
// as entering state, empty for none.
func (w *testRuns) note(run kernel.ULID, state kernel.RunState) string {
	w.updates.mu.Lock()
	defer w.updates.mu.Unlock()
	for _, d := range w.updates.docs[run] {
		if d.State == state && d.Note != nil {
			return *d.Note
		}
	}
	return ""
}

// TestAccATestRunWhoseApplyFailedStillDestroys reports a test run's apply
// failed: the run moves on to DESTROYING, whose note says it cleans up,
// and the worker is told to destroy.
//
// ref: report 15 § 5.1
func TestAccATestRunWhoseApplyFailedStillDestroys(t *testing.T) {
	w := newTestRuns(t)
	run, _, s := w.applying(t)
	s, err := w.report(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStateApplying, Event: workersapi.ReportFailed,
	})
	if err != nil {
		t.Fatalf("Report APPLYING failed = %v", err)
	}
	if s.Action != workersapi.ActionExecute || s.State != kernel.RunStateDestroying {
		t.Errorf("the step is %+v, want execute DESTROYING", s)
	}
	want := []kernel.RunState{
		kernel.RunStateQueued, kernel.RunStateReady, kernel.RunStatePreparing,
		kernel.RunStateInitializing, kernel.RunStatePlanning, kernel.RunStateApplying,
		kernel.RunStateDestroying,
	}
	if got := w.history(t, run, s.StateVersion); !slices.Equal(got, want) {
		t.Errorf("the history is %v, want %v", got, want)
	}
	if got, want := w.note(run, kernel.RunStateDestroying),
		"Applying failed, but cleaning up created resources if any"; got != want {
		t.Errorf("the note into DESTROYING is %q, want %q", got, want)
	}
}

// destroying reports a test run's apply as event, which moves it on to
// DESTROYING.
func (w *testRuns) destroying(t *testing.T, event workersapi.ReportEvent) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	run, worker, s := w.applying(t)
	s = w.mustReport(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStateApplying, Event: event,
	})
	if s.State != kernel.RunStateDestroying {
		t.Fatalf("the apply %s answered %+v, want DESTROYING", event, s)
	}
	return run, worker, s
}

// skipsDestroying reports a test run's apply as event, telling the server
// the run skips its destroy, which moves it on to DESTROYING.
func (w *testRuns) skipsDestroying(t *testing.T, event workersapi.ReportEvent) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	run, worker, s := w.applying(t)
	s = w.mustReport(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStateApplying, Event: event,
		SkipDestroying: true,
	})
	if s.State != kernel.RunStateDestroying {
		t.Fatalf("the apply %s answered %+v, want DESTROYING", event, s)
	}
	return run, worker, s
}

// TestAccATestRunWithDestroyingSkippedEndsFinished ends two test runs
// whose applying report says they skip their destroy: each passes through
// DESTROYING, whose note says it is skipped, and finishes, the one whose
// apply failed too.
//
// ref: report 15 § 5.1
func TestAccATestRunWithDestroyingSkippedEndsFinished(t *testing.T) {
	w := newTestRuns(t)
	for name, apply := range map[string]workersapi.ReportEvent{
		"the apply succeeded": workersapi.ReportSucceeded,
		"the apply failed":    workersapi.ReportFailed,
	} {
		t.Run(name, func(t *testing.T) {
			run, _, s := w.skipsDestroying(t, apply)
			if got, want := w.note(run, kernel.RunStateDestroying),
				"INFRAWEAVE_SKIP_DESTROYING set, step skipped"; got != want {
				t.Errorf("the note into DESTROYING is %q, want %q", got, want)
			}
			s = w.mustReport(t, run, workersapi.Report{
				StateVersion: s.StateVersion, State: kernel.RunStateDestroying,
				Event: workersapi.ReportSucceeded,
			})
			if s.State != kernel.RunStateFinished || s.Action != workersapi.ActionExit {
				t.Errorf("the step is %+v, want exit FINISHED", s)
			}
			got := w.history(t, run, s.StateVersion)
			want := []kernel.RunState{
				kernel.RunStateApplying, kernel.RunStateDestroying, kernel.RunStateFinished,
			}
			if len(got) < 3 || !slices.Equal(got[len(got)-3:], want) {
				t.Errorf("the history is %v, want it to end %v", got, want)
			}
		})
	}
}

// TestAccATestRunCreatedSkippedNeverRuns creates a test run with a skip
// note: it is QUEUED then SKIPPED with that note in the creating
// transaction.
//
// ref: decision 0008 § "The state machine is the authority", T6
// ref: Spacelift as observed, 2026-12-22 (C351): the dependant's history is QUEUED>SKIPPED
func TestAccATestRunCreatedSkippedNeverRuns(t *testing.T) {
	w := newTestRuns(t)
	const note = "run 01JBQ6Q4V2ZK5Y3W8N7M6P5R4T from module terraform-aws-vpc, which this module depends on, did not finish successfully or was skipped"
	var made runsapi.CreatedRun
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		made, err = w.domain.Creator().Create(ctx, runsapi.CreateRequest{
			Account: w.acct, Type: kernel.RunTypeTesting, TriggeredBy: "alice", Mode: runsapi.None,
			Commit: runsapi.Commit{Hash: "4f1c2d3", Branch: "main", Message: "bump", AuthorName: "Alice", Timestamp: w.clock()},
			Module: &w.module, Title: "dependant", SkipNote: note,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got, want := w.history(t, made.ID, 2), []kernel.RunState{kernel.RunStateQueued, kernel.RunStateSkipped}; !slices.Equal(got, want) {
		t.Errorf("the history is %v, want %v", got, want)
	}
	if got := w.note(made.ID, kernel.RunStateSkipped); got != note {
		t.Errorf("the SKIPPED note is %q, want %q", got, note)
	}
}

// TestAccATestRunEndsFailedWhenAnyPhaseFailed ends three test runs: one
// whose destroy succeeds after its apply failed fails, one whose every
// phase succeeded finishes, and one whose destroy failed after a good
// apply fails.
//
// ref: report 15 § 5.1
func TestAccATestRunEndsFailedWhenAnyPhaseFailed(t *testing.T) {
	w := newTestRuns(t)
	for _, c := range []struct {
		name         string
		apply, destr workersapi.ReportEvent
		want         kernel.RunState
	}{
		{"the apply failed", workersapi.ReportFailed, workersapi.ReportSucceeded, kernel.RunStateFailed},
		{
			"every phase succeeded", workersapi.ReportSucceeded, workersapi.ReportSucceeded,
			kernel.RunStateFinished,
		},
		{"the destroy failed", workersapi.ReportSucceeded, workersapi.ReportFailed, kernel.RunStateFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			run, _, s := w.destroying(t, c.apply)
			s = w.mustReport(t, run, workersapi.Report{
				StateVersion: s.StateVersion, State: kernel.RunStateDestroying, Event: c.destr,
			})
			if s.State != c.want || s.Action != workersapi.ActionExit {
				t.Errorf("the step is %+v, want exit %s", s, c.want)
			}
			got := w.history(t, run, s.StateVersion)
			want := []kernel.RunState{kernel.RunStateApplying, kernel.RunStateDestroying, c.want}
			if len(got) < 3 || !slices.Equal(got[len(got)-3:], want) {
				t.Errorf("the history is %v, want it to end %v", got, want)
			}
		})
	}
}

// testHook is the module's owner, keeping how each test run ended, and
// refusing each ending with err while it is set.
type testHook struct {
	mu    sync.Mutex
	ended []runsapi.TestEnded
	err   error
}

func (h *testHook) Ended(ctx context.Context, e runsapi.TestEnded) error {
	if !tx.In(ctx) {
		return runsapi.ErrNoTransaction
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return h.err
	}
	h.ended = append(h.ended, e)
	return nil
}

// refuse makes h refuse each ending with err, none when nil.
func (h *testHook) refuse(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.err = err
}

// of is what h heard of run.
func (h *testHook) of(run kernel.ULID) []runsapi.TestEnded {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []runsapi.TestEnded
	for _, e := range h.ended {
		if e.Run == run {
			out = append(out, e)
		}
	}
	return out
}

// count is how many endings h heard.
func (h *testHook) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.ended)
}

// ends reports run's state as event, from the step s.
func (w *testRuns) ends(t *testing.T, run kernel.ULID, s workersapi.Step, event workersapi.ReportEvent) {
	t.Helper()
	w.mustReport(t, run, workersapi.Report{StateVersion: s.StateVersion, State: s.State, Event: event})
}

// lose loses worker, which fails the run it holds.
func (w *testRuns) lose(t *testing.T, worker kernel.ULID) {
	t.Helper()
	if err := w.in(t, func(ctx context.Context) error {
		n, err := w.domain.Liveness().Lost(ctx, worker)
		if err == nil && n != 1 {
			t.Errorf("Lost failed %d runs, want 1", n)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// expire moves the clock past a test run's pickup timer, runs run.timers
// once, and moves the clock back.
func (w *testRuns) expire(t *testing.T) {
	t.Helper()
	w.mu.Lock()
	was := w.now
	w.now = w.now.Add(3 * 24 * time.Hour)
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.now = was
		w.mu.Unlock()
	}()
	for _, task := range w.domain.Cron(slog.New(slog.DiscardHandler)) {
		if err := task.Handler(t.Context(), queue.Job{}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAccAModulesTestHookHearsHowEachTestRunEnded ends a test run of a
// module in each way one can end, and checks that the module's owner
// hears each ending once, in its transaction, with the run's state, the
// phase that failed first and whether its destroy succeeded; a refused
// ending leaves the run as it was, and a run that moves on without
// ending, or a stack's run that ends, is heard of by none.
//
// ref: report 15 § 5.1
// ref: decision 0014 § "Module versions"
func TestAccAModulesTestHookHearsHowEachTestRunEnded(t *testing.T) {
	w := newTestRuns(t)
	hook := &testHook{}
	w.domain.BindTestHooks(hook)
	for _, c := range []struct {
		name string
		end  func(t *testing.T) kernel.ULID
		want runsapi.TestEnded
	}{
		{"every phase succeeded", func(t *testing.T) kernel.ULID {
			run, _, s := w.destroying(t, workersapi.ReportSucceeded)
			w.ends(t, run, s, workersapi.ReportSucceeded)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFinished, Destroyed: true}},
		{"the initialization failed", func(t *testing.T) kernel.ULID {
			run, _, s := w.initializing(t)
			w.ends(t, run, s, workersapi.ReportFailed)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFailed, FailedIn: kernel.RunStateInitializing}},
		{"the plan failed", func(t *testing.T) kernel.ULID {
			run, _, s := w.planning(t)
			w.ends(t, run, s, workersapi.ReportFailed)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFailed, FailedIn: kernel.RunStatePlanning}},
		{"the apply failed, the destroy succeeded", func(t *testing.T) kernel.ULID {
			run, _, s := w.destroying(t, workersapi.ReportFailed)
			w.ends(t, run, s, workersapi.ReportSucceeded)
			return run
		}, runsapi.TestEnded{
			State: kernel.RunStateFailed, FailedIn: kernel.RunStateApplying, Destroyed: true,
		}},
		{"the apply failed, the destroy failed", func(t *testing.T) kernel.ULID {
			run, _, s := w.destroying(t, workersapi.ReportFailed)
			w.ends(t, run, s, workersapi.ReportFailed)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFailed, FailedIn: kernel.RunStateApplying}},
		{"the worker was lost in APPLYING", func(t *testing.T) kernel.ULID {
			run, worker, _ := w.applying(t)
			w.lose(t, worker)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFailed, FailedIn: kernel.RunStateApplying}},
		{"the apply succeeded, the destroy failed", func(t *testing.T) kernel.ULID {
			run, _, s := w.destroying(t, workersapi.ReportSucceeded)
			w.ends(t, run, s, workersapi.ReportFailed)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFailed, FailedIn: kernel.RunStateDestroying}},
		{"canceled while QUEUED", func(t *testing.T) kernel.ULID {
			run := w.create(t)
			w.expire(t)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateCanceled}},
		{"stopped while INITIALIZING", func(t *testing.T) kernel.ULID {
			run, _, s := w.initializing(t)
			w.ends(t, run, s, workersapi.ReportStopped)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateStopped}},
		{"every phase succeeded with the destroy skipped", func(t *testing.T) kernel.ULID {
			run, _, s := w.skipsDestroying(t, workersapi.ReportSucceeded)
			w.ends(t, run, s, workersapi.ReportSucceeded)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFinished}},
		{"the apply failed with the destroy skipped", func(t *testing.T) kernel.ULID {
			run, _, s := w.skipsDestroying(t, workersapi.ReportFailed)
			w.ends(t, run, s, workersapi.ReportSucceeded)
			return run
		}, runsapi.TestEnded{State: kernel.RunStateFinished, FailedIn: kernel.RunStateApplying}},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := c.end(t)
			want := c.want
			want.Account, want.Module, want.Run = w.acct, w.module.ID, run
			if got := hook.of(run); len(got) != 1 || got[0] != want {
				t.Errorf("the hook heard %+v, want once %+v", got, want)
			}
		})
	}

	t.Run("a refused ending", func(t *testing.T) {
		run, _, s := w.destroying(t, workersapi.ReportSucceeded)
		if got := hook.of(run); len(got) != 0 {
			t.Errorf("the hook heard %+v of a run that has not ended", got)
		}
		refused := errors.New("the registry refuses")
		hook.refuse(refused)
		_, err := w.report(t, run, workersapi.Report{
			StateVersion: s.StateVersion, State: kernel.RunStateDestroying,
			Event: workersapi.ReportSucceeded,
		})
		hook.refuse(nil)
		if !errors.Is(err, refused) {
			t.Errorf("Report = %v, want the hook's error", err)
		}
		if _, err := w.domain.HistoryAt(t.Context(), w.acct, run,
			s.StateVersion+1); !errors.Is(err, runsapi.ErrHistoryNotFound) {
			t.Errorf("HistoryAt the refused ending = %v, want ErrHistoryNotFound", err)
		}
		if got := hook.of(run); len(got) != 0 {
			t.Errorf("the hook heard %+v of a refused ending", got)
		}
	})

	t.Run("a stack's tracked run", func(t *testing.T) {
		before := hook.count()
		w.finishStackRun(t, hook)
		if n := hook.count(); n != before {
			t.Errorf("the hook heard %d endings of a stack's run", n-before)
		}
	})
}

// oneStack is the stacks domain with one stack, which deploys
// automatically on w's module's pool.
type oneStack struct {
	stacksapi.Stacks
	settings stacksapi.Settings
}

func (s oneStack) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return s.settings.Stack, nil
}

func (s oneStack) Settings(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return s.settings, nil
}

func (s oneStack) LockForRun(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return s.settings, nil
}

func (s oneStack) TryLockForRun(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, bool, error) {
	return s.settings, true, nil
}

func (oneStack) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (oneStack) SetRunState(context.Context, kernel.AccountID, kernel.ULID, kernel.StackState, bool) error {
	return nil
}

// stackInitializing creates a tracked run of a stack of w's account, on a
// domain of w's that has the stack and that bind binds, until the test
// ends, and reports it started in INITIALIZING; it answers the run and
// its stack.
func (w *testRuns) stackInitializing(t *testing.T, bind func(*Domain)) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	return w.stackRunInitializing(t, kernel.RunTypeTracked, bind)
}

// stackRunInitializing is stackInitializing for a run of the type typ.
func (w *testRuns) stackRunInitializing(t *testing.T, typ kernel.RunType, bind func(*Domain)) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	stack := oneStack{settings: stacksapi.Settings{
		Stack: stacksapi.Stack{
			ID: kernel.NewULID(), Account: w.acct, Slug: "network", Name: "Network",
			Space: kernel.NewULID(),
		},
		WorkerPool: w.module.WorkerPool, Autodeploy: true,
	}}
	d := w.domain
	w.domain = New(Deps{
		DB: w.db, Keys: w.keys, Spaces: heldSpaces{}, ClaimSpaces: heldSpaces{},
		ClaimStacks: stack, Stacks: stack, Events: w.updates, Jobs: w.jobs, Now: w.clock,
		Settings: DefaultSettings(),
	})
	t.Cleanup(func() { w.domain = d })
	bind(w.domain)
	var made runsapi.CreatedRun
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		made, err = w.domain.Creator().Create(ctx, runsapi.CreateRequest{
			Account: w.acct, Stack: stack.settings.ID, Type: typ,
			TriggeredBy: "alice", Mode: runsapi.None,
			Commit: runsapi.Commit{Hash: "abc", Message: "m", AuthorName: "Alice", Timestamp: w.clock()},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.walk(t)
	a := w.claim(t, kernel.NewULID())
	if a.Run != made.ID {
		t.Fatalf("the claim took %+v, want the stack's run %s", a, made.ID)
	}
	s := w.mustReport(t, made.ID, workersapi.Report{
		StateVersion: a.StateVersion, State: kernel.RunStateInitializing, Event: workersapi.ReportStarted,
	})
	return made.ID, stack.settings.ID, s
}

// finishStackRun finishes a tracked run of a stack of w's account, with
// hooks bound, through a plan that changes nothing.
func (w *testRuns) finishStackRun(t *testing.T, hooks ...runsapi.TestHook) {
	t.Helper()
	run, _, s := w.stackInitializing(t, func(d *Domain) { d.BindTestHooks(hooks...) })
	s = w.mustReport(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStateInitializing, Event: workersapi.ReportSucceeded,
	})
	s = w.mustReport(t, run, workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded,
		Delta: &kernel.PlanDelta{},
	})
	if s.State != kernel.RunStateFinished {
		t.Fatalf("the stack's run is %s, want FINISHED", s.State)
	}
}
