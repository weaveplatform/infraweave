package pg_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/control"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// TestAccPlaces answers a tracked run's neighbours, the tracked runs of its
// stack and branch, and none for a proposed run, for every run of a page, and marks the run that last
// changed the stack's state.
func TestAccPlaces(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	on := func(typ kernel.RunType, hash, branch string) lifecycle.Run {
		t.Helper()
		var run lifecycle.Run
		if err := w.in(t, func(ctx context.Context) error {
			var err error
			run, _, err = w.lc.Create(ctx, lifecycle.NewRun{
				Account: w.acct, Stack: w.stack, Type: typ, Actor: lifecycle.Actor{Login: "alice"},
				Commit: stacksapi.Commit{Hash: hash, Branch: branch, Timestamp: w.now},
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return run
	}
	first := on(kernel.RunTypeTracked, "a", "main")
	other := on(kernel.RunTypeTracked, "b", "elsewhere")
	proposed := on(kernel.RunTypeProposed, "c", "main")
	second := on(kernel.RunTypeTracked, "d", "main")
	another := on(kernel.RunTypeProposed, "e", "main")
	third := on(kernel.RunTypeTracked, "f", "main")
	w.takeLock(t, first)
	w.mustMove(t, first, kernel.RunStateReady, machine.DriverScheduler,
		machine.GuardStackLockFree, machine.GuardApproved, machine.GuardUpstreamFinished,
		machine.GuardExternalSettled, machine.GuardStackEnabled)

	page, err := w.reader(w.access()).StackRuns(ctx, w.alice(), "network", read.ListInRange,
		read.Query{Limit: 10, From: w.now.Add(-time.Hour), To: w.now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	same := func(got *kernel.ULID, want kernel.ULID) bool {
		return got == nil && want == kernel.ULID{} || got != nil && *got == want
	}
	none := kernel.ULID{}
	for run, want := range map[kernel.ULID][2]kernel.ULID{
		first.ID: {none, second.ID}, second.ID: {first.ID, third.ID}, third.ID: {second.ID, none},
		other.ID: {none, none}, proposed.ID: {none, none}, another.ID: {none, none},
	} {
		i := slices.IndexFunc(page.Views, func(v read.View) bool { return v.Run.ID == run })
		if i < 0 {
			t.Fatalf("no run %s in the page", run)
		}
		p := page.Views[i].Place
		if !same(p.Previous, want[0]) || !same(p.Next, want[1]) || p.MostRecent != (run == first.ID) {
			t.Errorf("place of run %s = %v, %v, most recent %v; want %v", run, p.Previous, p.Next, p.MostRecent, want)
		}
	}
}

// keptObjects holds the workspaces not expired, or err.
type keptObjects struct {
	kept map[string]bool
	err  error
	at   time.Time
}

func (o *keptObjects) AvailableBatch(_ context.Context, store objectstore.Name, keys []string, at time.Time) (map[string]bool, error) {
	o.at = at
	out := map[string]bool{}
	for _, k := range keys {
		out[k] = store == objectstore.Workspaces && o.kept[k]
	}
	return out, o.err
}

// TestAccExpiredPlan answers a run waiting for confirmation expired once
// the last workspace its worker saved expired: it names the lost plan as
// the blocker, offers no confirmation, and refuses one without moving the
// run, which can still be discarded and is no longer expired then.
func TestAccExpiredPlan(t *testing.T) {
	w := newWorld(t)
	ctx, p := t.Context(), w.alice()
	run := w.unconfirmed(t, "a")
	a := w.access()
	a.held = append(slices.Clone(writer), accessapi.ActionRunConfirm)
	objects := &keptObjects{kept: map[string]bool{"old": true, "saved": true}}
	views := read.New(read.Deps{
		DB: w.db, Store: w.store, Stacks: w.stacks, Spaces: a, Authz: a,
		Objects: objects, Now: func() time.Time { return w.now },
	})
	c := control.New(control.Deps{
		DB: w.db, Store: w.store, Stacks: w.stacks, Authz: a, Lifecycle: w.lc,
		Views: views, Now: func() time.Time { return w.now },
	})
	check := func(when string, expired bool) {
		t.Helper()
		v, err := views.Run(ctx, p, run.ID.String())
		if err != nil {
			t.Fatal(err)
		}
		if v.Expired != expired || (v.Guards.Confirm != "") != expired ||
			slices.Contains(v.Actions, accessapi.ActionRunConfirm) == expired {
			t.Errorf("%s: expired %v, blocker %q, actions %v; want expired %v",
				when, v.Expired, v.Guards.Confirm, v.Actions, expired)
		}
	}
	check("with no workspace saved", false)
	for i, key := range []string{"old", "saved"} {
		if err := w.store.Record(ctx, run, report.Artifact{
			Version: int64(3 + i), Kind: workersapi.UploadWorkspace, Name: "workspace.tar.gz", Key: key,
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("with the workspace saved", false)
	if !objects.at.Equal(w.now) {
		t.Errorf("the expiry was read at %s, want %s", objects.at, w.now)
	}
	delete(objects.kept, "saved")
	check("with the last workspace expired", true)

	_, err := c.Confirm(ctx, p, "network", run.ID.String(), "")
	if r, ok := errors.AsType[*control.Refused](err); !ok || r.State != kernel.RunStateUnconfirmed ||
		r.Needs != "a confirm needs the plan the run saved, which has expired" {
		t.Errorf("Confirm of an expired run = %v", err)
	}
	objects.err = errInjected
	if _, err := views.Run(ctx, p, run.ID.String()); !errors.Is(err, errInjected) {
		t.Errorf("a failed read of the objects = %v", err)
	}
	if _, err := c.Confirm(ctx, p, "network", run.ID.String(), ""); !errors.Is(err, errInjected) {
		t.Errorf("Confirm on a failed read of the objects = %v", err)
	}
	objects.err = nil
	v, err := c.Discard(ctx, p, "network", run.ID.String(), "")
	if err != nil || v.Run.State != kernel.RunStateDiscarded || v.Expired {
		t.Errorf("Discard = %s expired %v, %v", v.Run.State, v.Expired, err)
	}
}

// TestAccPlaceReadFailures reaches the caller with a failed read of the
// neighbours and of the saved workspaces.
func TestAccPlaceReadFailures(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	runs := []kernel.ULID{kernel.NewULID()}
	if _, err := w.store.Places(ctx, w.acct, runs); !errors.Is(err, context.Canceled) {
		t.Errorf("Places = %v", err)
	}
	if _, err := w.store.Workspaces(ctx, w.acct, runs); !errors.Is(err, context.Canceled) {
		t.Errorf("Workspaces = %v", err)
	}
	if _, err := w.store.Traces(ctx, w.acct, runs); !errors.Is(err, context.Canceled) {
		t.Errorf("Traces = %v", err)
	}
	for _, fail := range []string{"places", "workspaces"} {
		run := mustUnconfirmedOnce(t, w)
		reader := read.New(read.Deps{
			DB: w.db, Store: failingPlaces{Store: w.store, fail: fail}, Stacks: w.stacks,
			Spaces: w.access(), Authz: w.access(), Objects: &keptObjects{},
		})
		if _, err := reader.Run(t.Context(), w.alice(), run.String()); !errors.Is(err, errInjected) {
			t.Errorf("Run failing %s = %v", fail, err)
		}
	}
}

// mustUnconfirmedOnce is a run of w's that waits for confirmation, the
// one there is if there is one.
func mustUnconfirmedOnce(t *testing.T, w *world) kernel.ULID {
	t.Helper()
	if id, held, err := w.store.Holder(t.Context(), w.acct, w.stack); err != nil {
		t.Fatal(err)
	} else if held {
		return id
	}
	return w.unconfirmed(t, "a").ID
}

// failingPlaces is a store whose read fail names fails.
type failingPlaces struct {
	read.Store
	fail string
}

func (s failingPlaces) Places(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]read.Place, error) {
	if s.fail == "places" {
		return nil, errInjected
	}
	return s.Store.Places(ctx, acct, runs) //nolint:wrapcheck // the store's own error
}

func (s failingPlaces) Workspaces(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]string, error) {
	return nil, errInjected
}
