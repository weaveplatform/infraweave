package pg_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// createWith creates a run of w's stack of typ on commit hash carrying the
// external dependencies ids, in a transaction of its own.
func (w *world) createWith(t *testing.T, stack kernel.ULID, typ kernel.RunType, hash string, ids ...string) lifecycle.Run {
	t.Helper()
	var run lifecycle.Run
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		run, _, err = w.lc.Create(ctx, lifecycle.NewRun{
			Account: w.acct, Stack: stack, Type: typ, Commit: stacksapi.Commit{Hash: hash},
			Actor: lifecycle.Actor{Login: "vcs/commit"}, Task: taskOf(typ),
			ExternalDependencies: ids,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return run
}

// walk claims w's run.schedule jobs and runs each through s. A walk that
// ends a run enqueues its stack's scheduling again, so the job it ran is
// pending once more rather than succeeded.
func (w *world) walk(t *testing.T, s *schedule.Scheduler) {
	t.Helper()
	for _, j := range w.claim(t, lifecycle.ScheduleKind) {
		if err := s.Handle(t.Context(), j); err != nil {
			t.Fatal(err)
		}
	}
}

// scheduling counts w's run.schedule jobs, one for each stack, deleting
// them after when clear is set.
func (w *world) scheduling(t *testing.T, clear bool) int {
	t.Helper()
	var n int
	if err := w.db.QueryRow(t.Context(), `SELECT count(*) FROM jobs
		WHERE account_id = $1 AND kind = $2`, w.acct, lifecycle.ScheduleKind.Name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if clear {
		if _, err := w.db.Exec(t.Context(), `DELETE FROM jobs WHERE account_id = $1 AND kind = $2`,
			w.acct, lifecycle.ScheduleKind.Name); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

// marker is a marking service of w's over a.
func (w *world) marker(a *fakeAccess) *external.Service {
	return external.New(external.Deps{
		DB: w.db, Store: w.store, Stacks: w.stacks, Authz: a, Jobs: w.jobs,
		Now: func() time.Time { return w.now },
	})
}

// writerAccess is w's access domain holding SPACE_WRITE everywhere.
func (w *world) writerAccess() *fakeAccess {
	a := w.access()
	a.held = append(a.held, accessapi.ActionSpaceWrite)
	return a
}

// mark marks id with status as alice through m.
func (w *world) mark(t *testing.T, m *external.Service, id string, status external.Status) (external.Result, error) {
	t.Helper()
	return m.Mark(t.Context(), w.alice(), id, status)
}

// externals reads run's external dependencies.
func (w *world) externals(t *testing.T, run lifecycle.Run) []external.Dependency {
	t.Helper()
	got, err := w.store.ExternalDependencies(t.Context(), w.acct, []kernel.ULID{run.ID})
	if err != nil {
		t.Fatal(err)
	}
	return got[run.ID]
}

// lastNote reads the note of run's last transition.
func (w *world) lastNote(t *testing.T, run lifecycle.Run) string {
	t.Helper()
	var note *string
	if err := w.db.QueryRow(t.Context(), `SELECT note FROM run_state_transitions
		WHERE account_id = $1 AND run_id = $2 ORDER BY sequence DESC LIMIT 1`,
		w.acct, run.ID).Scan(&note); err != nil {
		t.Fatal(err)
	}
	if note == nil {
		return ""
	}
	return *note
}

// TestAccExternalDependenciesHold holds a run on its external dependencies
// until each is FINISHED or SKIPPED; a blocking run held keeps a later
// blocking run behind it while a proposed run passes, and the run's view
// answers each dependency with its status and completion.
func TestAccExternalDependenciesHold(t *testing.T) {
	w := newWorld(t)
	s := w.scheduler(w.store)
	m := w.marker(w.writerAccess())
	held := w.createWith(t, w.stack, kernel.RunTypeTracked, "a", "ci-b", "ci-a", "ci-a")
	behind := w.createWith(t, w.stack, kernel.RunTypeTracked, "b")
	proposed := w.createWith(t, w.stack, kernel.RunTypeProposed, "c")
	if got := w.externals(t, held); len(got) != 2 || got[0].ID != "ci-a" || got[1].ID != "ci-b" ||
		got[0].Status != external.Pending || got[0].CompletedAt != nil || !got[0].CreatedAt.Equal(held.CreatedAt) {
		t.Fatalf("attached %+v", got)
	}
	w.handle(t, s)
	for run, want := range map[*lifecycle.Run]kernel.RunState{
		&held: kernel.RunStateQueued, &behind: kernel.RunStateQueued, &proposed: kernel.RunStateReady,
	} {
		if got := w.state(t, *run); got != want {
			t.Errorf("%s run %s is %s, want %s", run.Type, run.Commit.Hash, got, want)
		}
	}

	w.now = w.now.Add(time.Minute)
	if got, err := w.mark(t, m, "ci-a", external.Finished); err != nil || got.Phantom || got.Status != external.Finished {
		t.Fatalf("mark ci-a = %+v, %v", got, err)
	}
	w.handle(t, s)
	if got := w.state(t, held); got != kernel.RunStateQueued {
		t.Errorf("held run with one dependency pending is %s", got)
	}
	if got, err := w.mark(t, m, "ci-b", external.Skipped); err != nil || got.Phantom {
		t.Fatalf("mark ci-b = %+v, %v", got, err)
	}
	w.handle(t, s)
	if got := w.state(t, held); got != kernel.RunStateReady {
		t.Errorf("held run with its dependencies done is %s, want READY", got)
	}
	if got := w.state(t, behind); got != kernel.RunStateQueued {
		t.Errorf("the later blocking run is %s, want QUEUED behind the lock", got)
	}
	v, err := w.reader(w.access()).Run(t.Context(), w.alice(), held.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(v.External) != 2 || v.External[0].Status != external.Finished ||
		v.External[1].Status != external.Skipped || v.External[0].CompletedAt == nil ||
		!v.External[0].CompletedAt.Equal(w.now.Truncate(time.Microsecond)) {
		t.Errorf("view's external dependencies = %+v", v.External)
	}
}

// TestAccExternalDependencyFailed fails a queued run once one of its
// external dependencies is FAILED, with a note naming it, and a run
// created later with the ID starts FAILED.
func TestAccExternalDependencyFailed(t *testing.T) {
	w := newWorld(t)
	s := w.scheduler(w.store)
	m := w.marker(w.writerAccess())
	run := w.createWith(t, w.stack, kernel.RunTypeTracked, "a", "build", "tests")
	w.handle(t, s)
	if _, err := w.mark(t, m, "tests", external.Failed); err != nil {
		t.Fatal(err)
	}
	w.walk(t, s)
	if got := w.state(t, run); got != kernel.RunStateFailed {
		t.Fatalf("run is %s, want FAILED", got)
	}
	if note := w.lastNote(t, run); note != `external dependency "tests" failed` {
		t.Errorf("note = %q", note)
	}
	later := w.createWith(t, w.stack, kernel.RunTypeProposed, "b", "tests")
	if got := w.externals(t, later); len(got) != 1 || got[0].Status != external.Failed || got[0].CompletedAt == nil {
		t.Errorf("a later run's dependency = %+v", got)
	}
	w.walk(t, s)
	if got := w.state(t, later); got != kernel.RunStateFailed {
		t.Errorf("a later run with a failed dependency is %s", got)
	}
}

// TestAccExternalDependencyMarks marks an ID no run carries, answering
// phantom and keeping the mark; refuses every later mark of a completed
// ID; takes FINISHED after a first PENDING; and refuses an ID or a status
// the operation does not take.
func TestAccExternalDependencyMarks(t *testing.T) {
	w := newWorld(t)
	m := w.marker(w.writerAccess())
	if got, err := w.mark(t, m, "unknown", external.Finished); err != nil || !got.Phantom || got.Status != external.Finished {
		t.Fatalf("first mark = %+v, %v", got, err)
	}
	for _, status := range []external.Status{external.Finished, external.Failed, external.Pending, external.Skipped} {
		if _, err := w.mark(t, m, "unknown", status); !errors.Is(err, external.ErrCompleted) {
			t.Errorf("re-mark %s = %v, want ErrCompleted", status, err)
		}
	}
	if got, err := w.mark(t, m, "pending", external.Pending); err != nil || !got.Phantom || got.Status != external.Pending {
		t.Fatalf("PENDING mark = %+v, %v", got, err)
	}
	if got, err := w.mark(t, m, "pending", external.Finished); err != nil || got.Status != external.Finished {
		t.Fatalf("FINISHED after PENDING = %+v, %v", got, err)
	}
	run := w.createWith(t, w.stack, kernel.RunTypeTracked, "a", "pending")
	if got := w.externals(t, run); len(got) != 1 || got[0].Status != external.Finished {
		t.Errorf("a run created with a pre-marked ID carries %+v", got)
	}
	for _, c := range []struct {
		id     string
		status external.Status
	}{{"", external.Finished}, {string(make([]rune, external.MaxID+1)), external.Finished}, {"x", "DONE"}} {
		var inv *kernel.Invalid
		if _, err := w.mark(t, m, c.id, c.status); !errors.As(err, &inv) {
			t.Errorf("mark %q %s = %v, want invalid", c.id, c.status, err)
		}
	}
	if _, err := w.mark(t, m, string([]rune{'é'}), external.Pending); err != nil {
		t.Errorf("a one-character ID = %v", err)
	}
}

// TestAccExternalDependencyScope marks every run that carries an ID across
// stacks in one transaction, scheduling each stack with one still queued,
// and refuses a caller without SPACE_WRITE in one of their spaces,
// changing nothing.
func TestAccExternalDependencyScope(t *testing.T) {
	w := newWorld(t)
	other := kernel.NewULID()
	otherSpace := kernel.NewULID()
	w.stacks.settings[other] = stacksapi.Settings{Stack: stacksapi.Stack{
		ID: other, Account: w.acct, Slug: "other", Name: "Other", Space: otherSpace,
	}}
	gone := kernel.NewULID()
	first := w.createWith(t, w.stack, kernel.RunTypeTracked, "a", "shared")
	second := w.createWith(t, other, kernel.RunTypeProposed, "b", "shared")
	w.createWith(t, w.stack, kernel.RunTypeTracked, "c", "shared")
	w.scheduling(t, true)

	denied := w.writerAccess()
	denied.withheld = map[kernel.ULID][]accessapi.Action{otherSpace: {accessapi.ActionSpaceWrite}}
	_, err := w.mark(t, w.marker(denied), "shared", external.Finished)
	if d, ok := errors.AsType[*external.Denied](err); !ok || d.Action != accessapi.ActionSpaceWrite {
		t.Fatalf("mark without write on one space = %v", err)
	}
	if w.scheduling(t, false) != 0 {
		t.Error("a refused mark enqueued scheduling")
	}
	for _, run := range []lifecycle.Run{first, second} {
		if got := w.externals(t, run); got[0].Status != external.Pending {
			t.Errorf("a refused mark changed %+v", got)
		}
	}
	if _, err := w.mark(t, w.marker(w.writerAccess()), "shared", external.Pending); err != nil {
		t.Fatalf("PENDING after a refusal = %v", err)
	}
	if w.scheduling(t, false) != 0 {
		t.Error("a PENDING mark enqueued scheduling")
	}

	// A run whose stack is gone has nothing left to authorize.
	w.stacks.settings[gone] = stacksapi.Settings{Stack: stacksapi.Stack{ID: gone, Account: w.acct, Slug: "gone", Name: "Gone", Space: kernel.NewULID()}}
	w.createWith(t, gone, kernel.RunTypeProposed, "d", "shared")
	delete(w.stacks.settings, gone)
	w.scheduling(t, true)
	stacks := &goneStacks{fakeStacks: w.stacks, gone: gone}
	m := external.New(external.Deps{DB: w.db, Store: w.store, Stacks: stacks, Authz: w.writerAccess(), Jobs: w.jobs})
	got, err := m.Mark(t.Context(), w.alice(), "shared", external.Finished)
	if err != nil || got.Phantom {
		t.Fatalf("mark = %+v, %v", got, err)
	}
	for _, run := range []lifecycle.Run{first, second} {
		if got := w.externals(t, run); got[0].Status != external.Finished || got[0].CompletedAt == nil {
			t.Errorf("run %s carries %+v after the mark", run.ID, got)
		}
	}
	if n := w.scheduling(t, false); n != 3 {
		t.Errorf("%d run.schedule jobs, want one for each stack with a queued carrier", n)
	}

	stacks.err = errInjected
	if _, err := m.Mark(t.Context(), w.alice(), "fresh", external.Finished); err != nil {
		t.Errorf("a phantom mark reads no stack: %v", err)
	}
	w.createWith(t, w.stack, kernel.RunTypeTracked, "e", "broken")
	if _, err := m.Mark(t.Context(), w.alice(), "broken", external.Finished); !errors.Is(err, errInjected) {
		t.Errorf("mark with the stack read failing = %v", err)
	}
	a := w.writerAccess()
	a.err["Authorize"] = errInjected
	if _, err := w.mark(t, w.marker(a), "broken", external.Finished); !errors.Is(err, errInjected) {
		t.Errorf("mark with the decision failing = %v", err)
	}
}

// goneStacks answers its gone stack as one the account lacks, and fails
// every read with err once it is set.
type goneStacks struct {
	*fakeStacks
	gone kernel.ULID
	err  error
}

func (g *goneStacks) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if g.err != nil {
		return stacksapi.Stack{}, g.err
	}
	if id == g.gone {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return g.fakeStacks.Get(ctx, acct, id)
}

// TestAccExternalDependencyConcurrentMarks lets exactly one of several
// concurrent marks of an ID complete it, every carrier taking its status,
// and makes a mark wait for a creation that holds the ID, then reach its
// run.
func TestAccExternalDependencyConcurrentMarks(t *testing.T) {
	w := newWorld(t)
	m := w.marker(w.writerAccess())
	run := w.createWith(t, w.stack, kernel.RunTypeTracked, "a", "race")
	statuses := []external.Status{external.Finished, external.Failed, external.Skipped, external.Finished}
	errs := make([]error, len(statuses))
	var wg sync.WaitGroup
	for i, status := range statuses {
		wg.Go(func() { _, errs[i] = m.Mark(t.Context(), w.alice(), "race", status) })
	}
	wg.Wait()
	var won external.Status
	for i, err := range errs {
		switch {
		case err == nil && won == "":
			won = statuses[i]
		case errors.Is(err, external.ErrCompleted):
		default:
			t.Errorf("mark %d = %v", i, err)
		}
	}
	if got := w.externals(t, run); won == "" || got[0].Status != won {
		t.Errorf("winner %s, run carries %+v", won, got)
	}

	created := make(chan struct{})
	release := make(chan struct{})
	var late lifecycle.Run
	go func() {
		_ = tx.Do(context.WithoutCancel(t.Context()), w.db, tx.Options{}, func(ctx context.Context) error {
			var err error
			late, _, err = w.lc.Create(ctx, lifecycle.NewRun{
				Account: w.acct, Stack: w.stack, Type: kernel.RunTypeProposed,
				Commit: stacksapi.Commit{Hash: "late"}, ExternalDependencies: []string{"held"},
			})
			close(created)
			<-release
			return err
		})
	}()
	<-created
	marked := make(chan error, 1)
	go func() { _, err := m.Mark(t.Context(), w.alice(), "held", external.Finished); marked <- err }()
	select {
	case err := <-marked:
		t.Fatalf("the mark passed a creation holding the ID: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if err := <-marked; err != nil {
		t.Fatal(err)
	}
	if got := w.externals(t, late); len(got) != 1 || got[0].Status != external.Finished {
		t.Errorf("the concurrently created run carries %+v", got)
	}
}

// TestAccExternalDependencyPurge purges an account's external
// dependencies with its runs, and every store read and write reaches a
// closed pool's failure.
func TestAccExternalDependencyPurge(t *testing.T) {
	w := newWorld(t)
	w.createWith(t, w.stack, kernel.RunTypeTracked, "a", "x", "y")
	if _, err := w.mark(t, w.marker(w.writerAccess()), "phantom", external.Finished); err != nil {
		t.Fatal(err)
	}
	for {
		done, err := w.store.Purge(t.Context(), w.acct, 100)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	for _, table := range []string{"run_external_dependencies", "external_dependencies"} {
		if n := count(t, w.db, table, w.acct); n != 0 {
			t.Errorf("%s keeps %d rows", table, n)
		}
	}

	db := pool(t)
	closed := pg.New(db, nil)
	db.Close()
	ctx := t.Context()
	if _, err := closed.ExternalDependencies(ctx, w.acct, nil); err == nil {
		t.Error("ExternalDependencies on a closed pool passed")
	}
	if _, err := closed.Mark(ctx, w.acct, "x", external.Finished, w.now); err == nil {
		t.Error("Mark on a closed pool passed")
	}
	if _, err := closed.Carriers(ctx, w.acct, "x"); err == nil {
		t.Error("Carriers on a closed pool passed")
	}
	if err := closed.Resolve(ctx, w.acct, "x", external.Finished, w.now); err == nil {
		t.Error("Resolve on a closed pool passed")
	}
	if err := closed.AttachExternal(ctx, lifecycle.Run{Account: w.acct}, []string{"x"}); err == nil {
		t.Error("AttachExternal on a closed pool passed")
	}
}
