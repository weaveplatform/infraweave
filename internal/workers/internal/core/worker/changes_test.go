package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/worker"
)

// events keeps what is appended in a transaction, checked against the kind's
// schema, and fails with err.
type events struct {
	kinds    *outbox.Kinds
	appended []outbox.Event
	err      error
}

func newEvents(t *testing.T) *events {
	t.Helper()
	kinds := outbox.NewKinds()
	if err := kinds.Register(workersapi.WorkerUpdatedKind, workersapi.WorkerUpdatedVersion, workersapi.WorkerUpdatedSchema); err != nil {
		t.Fatal(err)
	}
	return &events{kinds: kinds}
}

func (e *events) Append(ctx context.Context, ev outbox.Event) (outbox.Event, error) {
	if !tx.In(ctx) {
		return ev, outbox.ErrNoTransaction
	}
	if err := e.kinds.Validate(ev.Kind, ev.SchemaVersion, ev.Document); err != nil {
		return ev, err //nolint:wrapcheck // the test reads it
	}
	if e.err != nil {
		return ev, e.err
	}
	e.appended = append(e.appended, ev)
	return ev, nil
}

// said is each event as "<change> <status>".
func (e *events) said(t *testing.T) []string {
	t.Helper()
	out := make([]string, 0, len(e.appended))
	for _, ev := range e.appended {
		var doc workersapi.WorkerUpdated
		if err := json.Unmarshal(ev.Document, &doc); err != nil {
			t.Fatal(err)
		}
		out = append(out, string(doc.Change)+" "+doc.Worker.Status)
	}
	return out
}

// TestUnitWorkerChangesAreTold checks that each change of a private worker is
// appended once, with its pool and the pool's space, and that a poll, a
// repeated drain and a public worker append nothing.
func TestUnitWorkerChangesAreTold(t *testing.T) {
	told := newEvents(t)
	now := time.Now()
	f := newFixture(t, worker.Deps{Events: told, Now: func() time.Time { return now }})
	reg, err := f.register(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := reg.Worker.String()
	bearer := accessapi.Bearer{ID: reg.Worker, WorkerSerial: f.pool.Serial, Expires: now.Add(24 * time.Hour)}
	for _, drain := range []bool{true, true} {
		if _, err := f.svc.DrainSet(t.Context(), by(f.pool.Account), f.pool.ID.String(), id, drain); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.register(t, func(p map[string]any) { p["worker"] = id }); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DrainSet(t.Context(), by(f.pool.Account), f.pool.ID.String(), id, false); err != nil {
		t.Fatal(err)
	}
	poll := worker.PollInput{Busy: true, Drained: true}
	now = now.Add(worker.DefaultOfflineAfter + time.Second)
	f.reap(t)
	for range 2 {
		if _, err := f.svc.Poll(t.Context(), bearer, poll); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.svc.Deregister(t.Context(), bearer); err != nil {
		t.Fatal(err)
	}
	if _, err := f.register(t, nil); err != nil {
		t.Fatal(err)
	}
	now = now.Add(worker.DefaultLostAfter + time.Second)
	f.reap(t)
	want := []string{
		"registered IDLE", "drained DRAINED", "registered DRAINED", "undrained IDLE", "offline OFFLINE", "online BUSY", "left BUSY",
		"registered IDLE", "offline OFFLINE", "left OFFLINE",
	}
	if got := told.said(t); !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
	first := told.appended[0]
	if first.Account != f.pool.Account.ULID || first.Space != f.pool.Space.String() || first.Subject != (outbox.Subject{Kind: "worker", ID: id}) || first.Sequence == 0 {
		t.Errorf("the event is %+v", first)
	}
	var doc workersapi.WorkerUpdated
	if err := json.Unmarshal(first.Document, &doc); err != nil || doc.WorkerPool != (workersapi.UpdatedWorkerPool{ID: f.pool.ID}) || doc.Worker.ID != reg.Worker {
		t.Errorf("the document is %+v, %v", doc, err)
	}

	told.appended = nil
	w, _ := f.add()
	w.Public, w.LastSeenAt = true, now.Add(-worker.DefaultOfflineAfter-time.Second)
	f.store.workers[w.ID] = w
	gone, _ := f.add()
	gone.Pool, gone.LastSeenAt = kernel.NewULID(), w.LastSeenAt
	f.store.workers[gone.ID] = gone
	if r := f.reap(t); r.Offline != 2 || len(told.appended) != 0 {
		t.Errorf("a public worker's reap %+v told %q", r, told.said(t))
	}
}

// TestUnitWorkerChangesFailWithTheirEvent checks that no change is made when
// its event cannot be appended, or its pool cannot be read for it.
func TestUnitWorkerChangesFailWithTheirEvent(t *testing.T) {
	for name, failure := range map[string]func(*fixture, *events){
		"the outbox": func(_ *fixture, e *events) { e.err = errDown },
		"the pool":   func(f *fixture, _ *events) { f.store.fail = "Get" },
	} {
		told := newEvents(t)
		now := time.Now()
		f := newFixture(t, worker.Deps{Events: told, Now: func() time.Time { return now }})
		w, bearer := f.add()
		away, awayBearer := f.add()
		away.Offline, away.LastSeenAt = true, now
		f.store.workers[away.ID] = away
		failure(f, told)
		_, registering := f.register(t, nil)
		_, resuming := f.register(t, func(p map[string]any) { p["worker"] = w.ID.String() })
		_, draining := f.svc.DrainSet(t.Context(), by(f.pool.Account), f.pool.ID.String(), w.ID.String(), true)
		_, polling := f.svc.Poll(t.Context(), awayBearer, worker.PollInput{Busy: true})
		leaving := f.svc.Deregister(t.Context(), bearer)
		away.LastSeenAt = now.Add(-2 * worker.DefaultLostAfter)
		f.store.workers[away.ID] = away
		_, losing := f.svc.Reap(t.Context())
		away.Offline = false
		f.store.workers[away.ID] = away
		_, reaping := f.svc.Reap(t.Context())
		for change, err := range map[string]error{
			"registering": registering, "resuming": resuming, "draining": draining, "polling": polling,
			"leaving": leaving, "losing": losing, "reaping": reaping,
		} {
			if !errors.Is(err, errDown) {
				t.Errorf("%s failing: %s: %v", name, change, err)
			}
		}
	}
}
