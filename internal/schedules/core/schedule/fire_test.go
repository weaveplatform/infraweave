package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// firing is a world whose service fires through fake queue, runs and
// stacks ports, logging to logs.
type firing struct {
	*world
	jobs    *jobs
	creator *creator
	deletes *deletes
	logs    *bytes.Buffer
}

func newFiring() *firing {
	w := newWorld()
	f := &firing{world: w, jobs: &jobs{}, creator: &creator{}, deletes: &deletes{}, logs: &bytes.Buffer{}}
	pool := kernel.NewULID()
	w.st.pool, w.st.branch = &pool, "main"
	w.st.tracked = &stacksapi.Commit{Hash: "abc", Message: "seed"}
	w.svc = New(Deps{
		Store: w.store, Detections: w.store, DB: db{}, Stacks: w.st, States: w.states, Authz: w.authz,
		Runtime: w.rt, Ends: w.ends,
		Now: func() time.Time { return w.now }, Jobs: f.jobs, Creator: f.creator, Deletes: f.deletes,
		Log: slog.New(slog.NewTextHandler(f.logs, nil)),
	})
	return f
}

// put stores a schedule of kind on web, due at next.
func (f *firing) put(kind Kind, next time.Time, change func(*Schedule)) Schedule {
	sc := Schedule{
		Account: f.p.AccountID, ID: kernel.NewULID(), Stack: f.web.ID, Kind: kind, NextFire: &next,
	}
	switch kind {
	case Delete:
		sc.Timestamp = &next
	default:
		sc.Cron, sc.Timezone = []string{"*/10 * * * *"}, UTC
	}
	if kind == Task {
		sc.Command = "make plan"
	}
	if change != nil {
		change(&sc)
	}
	f.store.rows[sc.ID] = sc
	return sc
}

// job is the fire job the ticker enqueued for sc at at.
func (f *firing) job(sc Schedule, at time.Time) queue.Job {
	body, _ := json.Marshal(Fire{Schedule: sc.ID, At: at})
	return queue.Job{ID: 7, Kind: FireKind.Name, Payload: body, Account: sc.Account.ULID}
}

// TestUnitSourceFires checks the ticker's source: a cron schedule that
// missed several times fires once, at the time it was due, under a key of
// its ID and that time, and moves to its first time after now; a fired
// timestamp fires no more; a schedule not due stays; a cron expression
// that no longer parses stops its schedule, logged.
func TestUnitSourceFires(t *testing.T) {
	ctx := t.Context()
	f := newFiring()
	missed := f.put(Run, f.now.Add(-time.Hour), nil)
	once := f.put(Task, f.now.Add(-time.Minute), func(s *Schedule) {
		s.Cron, s.Timezone, s.Timestamp = nil, "", new(f.now.Add(-time.Minute))
	})
	later := f.put(Run, f.now.Add(time.Minute), nil)
	broken := f.put(Run, f.now.Add(-2*time.Hour), func(s *Schedule) { s.Cron = []string{"@daily"} })
	zoned := f.put(Run, f.now.Add(-3*time.Hour), func(s *Schedule) { s.Timezone = "Mars/Olympus" })
	src := f.svc.Source()
	if src.Name() != "scheduled_jobs" {
		t.Errorf("name %q", src.Name())
	}
	n, err := src.Fire(ctx, 10)
	if err != nil || n != 4 || len(f.jobs.enqueued) != 4 {
		t.Fatalf("fired %d, %v, enqueued %+v", n, err, f.jobs.enqueued)
	}
	got := map[kernel.ULID]Fire{}
	for _, e := range f.jobs.enqueued {
		if e.kind != FireKind || e.opts != 2 {
			t.Errorf("enqueued %+v", e)
		}
		got[e.payload.(Fire).Schedule] = e.payload.(Fire)
	}
	if !got[missed.ID].At.Equal(f.now.Add(-time.Hour)) || !got[once.ID].At.Equal(f.now.Add(-time.Minute)) {
		t.Errorf("fire times %+v", got)
	}
	if next := f.store.rows[missed.ID].NextFire; next == nil || !next.Equal(f.now.Add(10*time.Minute)) {
		t.Errorf("the missed schedule moves to %v", next)
	}
	for _, id := range []kernel.ULID{once.ID, broken.ID, zoned.ID} {
		if next := f.store.rows[id].NextFire; next != nil {
			t.Errorf("%s fires again at %v", id, next)
		}
	}
	if next := f.store.rows[later.ID].NextFire; !next.Equal(f.now.Add(time.Minute)) {
		t.Errorf("a schedule not due moved to %v", next)
	}
	if c := strings.Count(f.logs.String(), "schedule stopped"); c != 2 {
		t.Errorf("logged %d stops: %s", c, f.logs)
	}
	if k := fireKey(missed.ID, f.now.Add(-time.Hour)); k != missed.ID.String()+"@2026-12-01T09:00:00Z" {
		t.Errorf("key %q", k)
	}
	if n, err := src.Fire(ctx, 10); err != nil || n != 0 {
		t.Errorf("fired again: %d, %v", n, err)
	}
}

// TestUnitSourceFails checks that a store or queue failure fails the
// batch, so its transaction rolls back.
func TestUnitSourceFails(t *testing.T) {
	ctx := t.Context()
	boom := errors.New("boom")
	f := newFiring()
	f.put(Run, f.now.Add(-time.Hour), nil)
	f.store.err = boom
	if _, err := f.svc.Source().Fire(ctx, 10); !errors.Is(err, boom) {
		t.Errorf("due: %v", err)
	}
	f.store.err, f.jobs.err = nil, boom
	if _, err := f.svc.Source().Fire(ctx, 10); !errors.Is(err, boom) {
		t.Errorf("enqueue: %v", err)
	}
	f.jobs.err, f.store.advanceErr = nil, boom
	if _, err := f.svc.Source().Fire(ctx, 10); !errors.Is(err, boom) {
		t.Errorf("advance: %v", err)
	}
}

// TestUnitHandleFires checks each kind's fire: a run is a TRACKED run on
// the stack's tracked commit and branch with its runtime configuration,
// variables and name; a task a TASK of its command; a delete the stack's
// delete, destroying when asked; each triggered by the schedule, with the
// fire time recorded. The same job again fires nothing.
func TestUnitHandleFires(t *testing.T) {
	ctx := t.Context()
	f := newFiring()
	due := f.now.Add(-time.Minute)
	run := f.put(Run, due, func(s *Schedule) {
		s.Name, s.RuntimeConfig = "Nightly", json.RawMessage(`{"projectRoot":"infra"}`)
		s.Environment = []runsapi.Variable{{Name: "A", Value: "secret"}}
	})
	if err := f.svc.Handle(ctx, f.job(run, due)); err != nil {
		t.Fatal(err)
	}
	if len(f.creator.requests) != 1 || len(f.jobs.completed) != 1 {
		t.Fatalf("requests %+v, completed %v", f.creator.requests, f.jobs.completed)
	}
	r := f.creator.requests[0]
	if r.Type != kernel.RunTypeTracked || r.TriggeredBy != "schedule/"+run.ID.String() ||
		r.Mode != runsapi.None || r.Commit.Hash != "abc" || r.Commit.Branch != "main" ||
		string(r.RuntimeConfig) != `{"projectRoot":"infra"}` || len(r.Environment) != 1 ||
		r.Note != `Scheduled run "Nightly".` || r.Task != nil || r.Stack != f.web.ID {
		t.Errorf("request %+v", r)
	}
	if fired := f.store.rows[run.ID].FiredAt; fired == nil || !fired.Equal(due) {
		t.Errorf("fired at %v", fired)
	}
	if next := f.store.rows[run.ID].NextFire; !next.Equal(due) {
		t.Errorf("the run's next time moved to %v", next)
	}
	if err := f.svc.Handle(ctx, f.job(run, due)); err != nil || len(f.creator.requests) != 1 ||
		len(f.jobs.completed) != 2 {
		t.Errorf("again: %v, %d requests", err, len(f.creator.requests))
	}

	f.st.tracked, f.st.head = nil, &stacksapi.Commit{Hash: "head"}
	task := f.put(Task, due, nil)
	if err := f.svc.Handle(ctx, f.job(task, due)); err != nil {
		t.Fatal(err)
	}
	r = f.creator.requests[1]
	if r.Type != kernel.RunTypeTask || r.Task == nil || r.Task.Command != "make plan" ||
		r.Commit.Hash != "head" || r.RuntimeConfig != nil || r.Note != "" {
		t.Errorf("task request %+v", r)
	}

	keep := f.put(Delete, due, nil)
	destroy := f.put(Delete, due, func(s *Schedule) { s.DeleteResources = true })
	for _, sc := range []Schedule{keep, destroy} {
		if err := f.svc.Handle(ctx, f.job(sc, due)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.deletes.done) != 2 || f.deletes.done[0] != (deletion{f.web.ID, false, TriggeredBy(keep.ID)}) ||
		f.deletes.done[1] != (deletion{f.web.ID, true, TriggeredBy(destroy.ID)}) {
		t.Errorf("deletes %+v", f.deletes.done)
	}
}

// TestUnitHandleCreatesNothing checks the fires a stack refuses: on the
// public worker pool, a run, task or delete creates nothing; a cron
// schedule keeps its next time and a one-shot one moves Postpone on. A
// stack that refuses the run or the delete, or tracks no commit, does
// the same. Each is logged, and the job completes.
func TestUnitHandleCreatesNothing(t *testing.T) {
	ctx := t.Context()
	due := time.Date(2026, 12, 1, 9, 59, 0, 0, time.UTC)
	postponed := time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		kind    Kind
		oneShot bool
		set     func(*firing)
	}{
		{"public run", Run, false, func(f *firing) { f.st.pool = nil }},
		{"public one-shot task", Task, true, func(f *firing) { f.st.pool = nil }},
		{"public delete", Delete, true, func(f *firing) { f.st.pool = nil }},
		{"refused run", Run, true, func(f *firing) {
			f.creator.err = errors.Join(runsapi.ErrCreationRefused, errors.New("locked"))
		}},
		{"no commit", Task, false, func(f *firing) { f.st.tracked = nil }},
		{"protected delete", Delete, true, func(f *firing) { f.deletes.err = &kernel.Invalid{Detail: "protected"} }},
		{"undestroyable delete", Delete, true, func(f *firing) {
			f.deletes.err = &stacksapi.Undestroyable{Detail: "disabled"}
		}},
		{"deleting", Delete, true, func(f *firing) { f.deletes.err = stacksapi.ErrDeleting }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFiring()
			sc := f.put(tc.kind, due, func(s *Schedule) {
				if tc.oneShot && s.Cron != nil {
					s.Cron, s.Timezone, s.Timestamp = nil, "", new(due)
				}
			})
			tc.set(f)
			if err := f.svc.Handle(ctx, f.job(sc, due)); err != nil {
				t.Fatal(err)
			}
			if len(f.creator.requests) != 0 || len(f.deletes.done) != 0 || len(f.jobs.completed) != 1 {
				t.Errorf("created %+v, deleted %+v", f.creator.requests, f.deletes.done)
			}
			want := due
			if tc.oneShot {
				want = postponed
			}
			if got := f.store.rows[sc.ID]; !got.NextFire.Equal(want) || !got.FiredAt.Equal(due) {
				t.Errorf("next %v, fired %v, want next %v", got.NextFire, got.FiredAt, want)
			}
			if !strings.Contains(f.logs.String(), "scheduled fire created nothing") {
				t.Errorf("logged %s", f.logs)
			}
		})
	}
}

// TestUnitHandleSettles checks the jobs that complete with no effect, a
// schedule or stack deleted since, and those that fail: a payload that
// does not decode is dead at once, and a store, stacks, runs or queue
// failure is retried.
func TestUnitHandleSettles(t *testing.T) {
	ctx := t.Context()
	boom := errors.New("boom")
	due := time.Date(2026, 12, 1, 9, 59, 0, 0, time.UTC)

	f := newFiring()
	gone := f.job(Schedule{Account: f.p.AccountID, ID: kernel.NewULID()}, due)
	if err := f.svc.Handle(ctx, gone); err != nil || len(f.jobs.completed) != 1 {
		t.Errorf("a deleted schedule: %v", err)
	}
	sc := f.put(Run, due, nil)
	f.st.lockErr = stacksapi.ErrNotFound
	if err := f.svc.Handle(ctx, f.job(sc, due)); err != nil || len(f.jobs.completed) != 2 {
		t.Errorf("a deleted stack: %v", err)
	}
	f.st.lockErr, f.store.firingErr = nil, ErrNotFound
	if err := f.svc.Handle(ctx, f.job(sc, due)); err != nil || len(f.jobs.completed) != 3 ||
		len(f.creator.requests) != 0 {
		t.Errorf("a schedule deleted while its stack was locked: %v", err)
	}

	for _, body := range []string{`{`, `{"schedule":"` + sc.ID.String() + `"}`} {
		err := f.svc.Handle(ctx, queue.Job{Payload: json.RawMessage(body), Account: sc.Account.ULID})
		if err == nil || !strings.Contains(err.Error(), "does not decode") {
			t.Errorf("payload %s: %v", body, err)
		}
	}

	for _, tc := range []struct {
		name string
		set  func(*firing)
	}{
		{"read", func(f *firing) { f.store.err = boom }},
		{"lock", func(f *firing) { f.st.lockErr = boom }},
		{"firing", func(f *firing) { f.store.firingErr = boom }},
		{"fired", func(f *firing) { f.store.firedErr = boom }},
		{"create", func(f *firing) { f.creator.err = boom }},
		// The stack is readable when locked and gone when the admission
		// check reads it.
		{"settings", func(f *firing) { f.svc.stacks = &vanishing{f.st} }},
		{"delete", func(f *firing) { f.deletes.err = boom }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFiring()
			kind := Run
			if tc.name == "delete" {
				kind = Delete
			}
			sc := f.put(kind, due, nil)
			tc.set(f)
			if err := f.svc.Handle(ctx, f.job(sc, due)); err == nil {
				t.Error("no error")
			}
		})
	}
}

// vanishing is stacks whose Settings fails, as a stack's that is gone by
// the time a run's admission reads it.
type vanishing struct{ *stacks }

func (*vanishing) Settings(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return stacksapi.Settings{}, errors.New("gone")
}
