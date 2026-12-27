package calling_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// records is a log of attempts, newest first.
type records struct {
	*world
	log    []calling.Attempt
	before time.Time
}

func (r *records) ListAttempts(_ context.Context, _ kernel.AccountID, _ kernel.ULID, _ *kernel.Cursor[time.Time], limit int) ([]calling.Attempt, error) {
	return r.log[:min(limit, len(r.log))], r.at("list")
}

func (r *records) ReadAttempt(_ context.Context, _ kernel.AccountID, _, id kernel.ULID) (calling.Attempt, error) {
	for _, a := range r.log {
		if a.ID == id {
			return a, r.at("read")
		}
	}
	return calling.Attempt{}, calling.ErrNoAttempt
}

func (r *records) take(limit int) ([]calling.Attempt, error) {
	n := min(limit, len(r.log))
	out := r.log[:n]
	r.log = r.log[n:]
	return out, r.at("remove")
}

func (r *records) PruneAttempts(_ context.Context, before time.Time, limit int) ([]calling.Attempt, error) {
	r.before = before
	return r.take(limit)
}

func (r *records) PurgeAttempts(_ context.Context, _ kernel.AccountID, limit int) ([]calling.Attempt, error) {
	return r.take(limit)
}

func newLog(t *testing.T, attempts int) (*records, *calling.Log) {
	t.Helper()
	r := &records{world: newWorld(t)}
	for range attempts {
		r.log = append(r.log, calling.Attempt{ID: kernel.NewULID(), Account: r.account, Webhook: r.endpoint.ID, RequestKept: true, ResponseKept: true})
	}
	atomic := func(ctx context.Context, f func(context.Context) error) error { return f(ctx) }
	return r, calling.NewLog(r, r, atomic, func() time.Time { return now })
}

func TestUnitTheLogIsReadAPageAtATime(t *testing.T) {
	r, l := newLog(t, calling.PageSize+1)
	got, more, err := l.List(t.Context(), r.account, r.endpoint.ID, nil)
	if err != nil || len(got) != calling.PageSize || !more {
		t.Errorf("read %d, more %v, %v", len(got), more, err)
	}
	r.log = r.log[:1]
	if got, more, err = l.List(t.Context(), r.account, r.endpoint.ID, nil); err != nil || len(got) != 1 || more {
		t.Errorf("read %d, more %v, %v", len(got), more, err)
	}
	r.fail = "list"
	if _, _, err := l.List(t.Context(), r.account, r.endpoint.ID, nil); !errors.Is(err, errStop) {
		t.Error(err)
	}
}

func TestUnitAnAttemptIsReadWithItsBodies(t *testing.T) {
	r, l := newLog(t, 1)
	a := r.log[0]
	request, response := calling.BodyKeys(a)
	r.kept[request], r.kept[response] = "asked", "answered"
	d, err := l.Read(t.Context(), r.account, r.endpoint.ID, a.ID)
	if err != nil || d.RequestBody != "asked" || d.ResponseBody != "answered" || d.ID != a.ID {
		t.Errorf("read %+v, %v", d, err)
	}
	delete(r.kept, response)
	r.log[0].RequestKept = false
	if d, err = l.Read(t.Context(), r.account, r.endpoint.ID, a.ID); err != nil || d.RequestBody != "" || d.ResponseBody != "" {
		t.Errorf("read %+v, %v", d, err)
	}
	if _, err := l.Read(t.Context(), r.account, r.endpoint.ID, kernel.NewULID()); !errors.Is(err, calling.ErrNoAttempt) {
		t.Error(err)
	}
	r.kept[response], r.log[0].RequestKept = "answered", true
	for _, step := range []string{"read", "open"} {
		r.kept[request] = "asked"
		r.fail = step
		if _, err := l.Read(t.Context(), r.account, r.endpoint.ID, a.ID); !errors.Is(err, errStop) {
			t.Errorf("%s: %v", step, err)
		}
	}
}

func TestUnitAttemptsGoWithTheirBodies(t *testing.T) {
	r, l := newLog(t, calling.Batch+1)
	r.log[0].ResponseKept = false
	request, response := calling.BodyKeys(r.log[0])
	if err := l.Prune(t.Context(), time.Hour); err != nil || len(r.log) != 0 || !r.before.Equal(now.Add(-time.Hour)) {
		t.Errorf("left %d older than %s, %v", len(r.log), r.before, err)
	}
	if len(r.deleted) != 2*calling.Batch+1 || !slices.Contains(r.deleted, request) || slices.Contains(r.deleted, response) {
		t.Errorf("deleted %d bodies", len(r.deleted))
	}
	r, l = newLog(t, 3)
	if err := l.Purge(t.Context(), r.account); err != nil || len(r.log) != 0 || len(r.deleted) != 6 {
		t.Errorf("left %d, deleted %d bodies, %v", len(r.log), len(r.deleted), err)
	}
	for _, step := range []string{"remove", "delete"} {
		r, l = newLog(t, 1)
		r.fail = step
		if err := l.Purge(t.Context(), r.account); !errors.Is(err, errStop) {
			t.Errorf("%s: %v", step, err)
		}
	}
}
