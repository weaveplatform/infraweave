package intake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

type preparedDispatch struct {
	commit func(context.Context) error
}

func (p preparedDispatch) Commit(ctx context.Context) error { return p.commit(ctx) }

type dispatcher struct {
	prepare func(context.Context, Delivery, []vcsapi.Event) (DispatchPlan, error)
}

func (d dispatcher) Prepare(ctx context.Context, delivery Delivery, events []vcsapi.Event) (DispatchPlan, error) {
	return d.prepare(ctx, delivery, events)
}

func TestUnitDispatchFenceAndPreparation(t *testing.T) {
	for _, fault := range []string{"ok", "lost claim", "commit", "prepare", "last prepare"} {
		t.Run(fault, func(t *testing.T) {
			f := newFixture(t)
			if _, err := f.receive(t, []byte(`{"type":"push"}`)); err != nil {
				t.Fatal(err)
			}
			prepared, committed := 0, 0
			f.svc.d.Dispatcher = dispatcher{prepare: func(ctx context.Context, delivery Delivery, events []vcsapi.Event) (DispatchPlan, error) {
				prepared++
				if tx.In(ctx) || len(events) != 1 || events[0].Type != "push" || delivery.ID != f.store.d.ID {
					t.Fatal("preparation held a transaction or lost normalized delivery")
				}
				if fault == "prepare" || fault == "last prepare" {
					return nil, errors.New("current-secret provider body")
				}
				return preparedDispatch{commit: func(ctx context.Context) error {
					committed++
					if !tx.In(ctx) || f.jobs.held != 1 || f.jobs.complete != 0 || f.store.d.State != Received {
						t.Fatal("prepared child effects escaped the completion fence/order")
					}
					if fault == "commit" {
						return errDown
					}
					return nil
				}}, nil
			}}
			j := f.job()
			if fault == "last prepare" {
				j.Attempt = j.MaxAttempts
			}
			if fault == "lost claim" {
				f.jobs.hold = queue.ErrLeaseLost
			}
			err := f.svc.Processed(t.Context(), j)
			if prepared != 1 || (err != nil) != (fault != "ok") {
				t.Fatal("dispatch lost preparation/failure", prepared, err)
			}
			if fault == "lost claim" && committed != 0 {
				t.Fatal("stale worker committed prepared children")
			}
			if fault == "ok" && (committed != 1 || f.store.d.State != Dispatched || f.jobs.complete != 1) {
				t.Fatal("prepared work did not share dispatch completion")
			}
			if fault == "prepare" || fault == "last prepare" {
				if err == nil || strings.Contains(err.Error(), "current-secret") || !strings.HasPrefix(f.store.d.LastError, errDispatch.Error()+" (push): ") || committed != 0 {
					t.Fatal("unsafe preparation failure escaped", err)
				}
			}
		})
	}
}

// sqlState is a database's error with its code.
type sqlState string

func (sqlState) Error() string      { return "current-secret" }
func (s sqlState) SQLState() string { return string(s) }

// TestUnitPreparationFailureReason checks that a failed preparation names the
// events it was for and its cause, and nothing else of the error.
func TestUnitPreparationFailureReason(t *testing.T) {
	refused := &kernel.ProviderFailure{Provider: "GitHub", Status: 403, Message: "Resource not accessible by integration"}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"a refusal":          {fmt.Errorf("%w: %w: current-secret", port.ErrCredential, refused), "GitHub answered 403: Resource not accessible by integration"},
		"a missing ref":      {fmt.Errorf("%w: current-secret", port.ErrNotFound), "the provider has no such repository or commit"},
		"another repository": {fmt.Errorf("%w: current-secret", port.ErrRepositoryIdentity), "vcs: repository identity or path changed"},
		"a slow provider":    {fmt.Errorf("current-secret: %w", context.DeadlineExceeded), "the preparation ran out of time"},
		"a database error":   {fmt.Errorf("current-secret: %w", sqlState("40P01")), "the database answered SQLSTATE 40P01"},
		"its own refusal": {
			fmt.Errorf("current-secret: %w", fmt.Errorf("%w: provider resolved another push commit", kernel.ErrUnavailable)),
			"unavailable: provider resolved another push commit",
		},
		"another error": {errors.New("current-secret"), "an internal error (*errors.errorString)"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if _, err := f.receive(t, []byte(`{"type":"push"}`)); err != nil {
				t.Fatal(err)
			}
			f.svc.d.Dispatcher = dispatcher{prepare: func(context.Context, Delivery, []vcsapi.Event) (DispatchPlan, error) {
				return nil, tc.err
			}}
			want := errDispatch.Error() + " (push): " + tc.want
			err := f.svc.Processed(t.Context(), f.job())
			if err == nil || err.Error() != want || f.store.d.LastError != want || !errors.Is(err, errDispatch) {
				t.Errorf("got %v, kept %q, want %q", err, f.store.d.LastError, want)
			}
		})
	}
}

func TestUnitPreparationDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		if _, err := f.receive(t, []byte(`{"type":"push"}`)); err != nil {
			t.Fatal(err)
		}
		f.svc.d.Dispatcher = dispatcher{prepare: func(context.Context, Delivery, []vcsapi.Event) (DispatchPlan, error) {
			time.Sleep(11 * time.Minute) //nolint:forbidigo // synctest advances virtual time, never the wall clock
			return preparedDispatch{commit: func(context.Context) error {
				t.Error("expired preparation enqueued children")
				return nil
			}}, nil
		}}
		if err := f.svc.Processed(t.Context(), f.job()); err != nil || f.store.d.State != Expired || f.jobs.complete != 1 {
			t.Fatal("expired prepared delivery did not settle", err)
		}
	})
}

func TestUnitPreparationRateLimit(t *testing.T) {
	f := newFixture(t)
	if _, err := f.receive(t, []byte(`{"type":"push"}`)); err != nil {
		t.Fatal(err)
	}
	f.svc.d.Dispatcher = dispatcher{prepare: func(context.Context, Delivery, []vcsapi.Event) (DispatchPlan, error) {
		return nil, &port.RateLimited{Reset: time.Now().Add(time.Minute)}
	}}
	err := f.svc.Processed(t.Context(), f.job())
	if err == nil || !strings.HasPrefix(err.Error(), "snoozed for ") || f.store.d.State != Received || f.store.d.LastError != "" || f.jobs.complete != 0 {
		t.Fatal("provider rate limit was lost or recorded as a failed parse", err)
	}
}
