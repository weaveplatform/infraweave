package stages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func (r *run) destroy(t *testing.T, st Stage, d Destroy) (terraform.Destroyed, error) {
	t.Helper()
	if d.Bound == 0 {
		d.Bound = time.Minute
	}
	return r.engine.Destroy(t.Context(), st, d)
}

// An applied stage is destroyed after its credentials are renewed and its
// root initialized, its state reads back empty, and the state after the
// destroy is what the store keeps.
func TestUnitDestroyRemovesAnAppliedStageAndSavesItsState(t *testing.T) {
	r := newRun(t, "east")
	st := clusterStage("east")
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	before := len(r.events.all())
	got, err := r.destroy(t, st, Destroy{})
	if err != nil || got != (terraform.Destroyed{State: Destroyed, EmptyState: true}) {
		t.Fatalf("Destroy = %+v, %v", got, err)
	}
	events := r.events.all()[before:]
	if refresh, init, destroy := slices.Index(
		events,
		"refresh east",
	), slices.Index(
		events,
		"cluster init",
	), slices.Index(
		events,
		"cluster destroy",
	); refresh < 0 || refresh > init ||
		init > destroy {
		t.Errorf("events %v, want the refresh, then init, then the destroy", events)
	}
	if left, err := r.cloud.List(); err != nil || len(left) != 0 {
		t.Errorf("the destroy left %v %v", left, err)
	}
	local, err := repofiles.Read(t, filepath.Join(st.Directory(r.engine.Directory), terraform.StateFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.stored(t, path.Join(st.Key(owner), terraform.StateFile)), local) {
		t.Error("the store keeps a state other than the one the destroy left")
	}
	if again, err := r.destroy(t, st, Destroy{}); err != nil || again.State != Empty || !again.EmptyState {
		t.Errorf("a second Destroy = %+v, %v; want empty", again, err)
	}
}

// A stage no apply reached is never applied: Terraform never runs for a
// local stage without a state file, and a pending stage whose state on a
// remote backend lists nothing is never applied too, while an applied
// one's empty state is empty.
func TestUnitDestroySkipsAStageThatWasNeverApplied(t *testing.T) {
	r := newRun(t, "east")
	got, err := r.destroy(t, clusterStage("east"), Destroy{Pending: true})
	if err != nil || got != (terraform.Destroyed{State: NeverApplied, EmptyState: true}) {
		t.Fatalf("Destroy = %+v, %v", got, err)
	}
	if ran := r.terraform.Ran(); len(ran) != 0 {
		t.Errorf("Terraform ran %v for a stage never applied", ran)
	}

	remote := newRun(t, "east")
	remote.store.backend = func(key, _ string) []string { return []string{"key=" + key + "/terraform.tfstate"} }
	remote.terraform.DeclareBackend(fake.RootCluster, runstate.BackendType)
	for _, tc := range []struct {
		pending bool
		want    string
	}{{true, NeverApplied}, {false, Empty}} {
		got, err := remote.destroy(t, clusterStage("east"), Destroy{Pending: tc.pending})
		if err != nil || got.State != tc.want {
			t.Errorf("pending %t: Destroy = %+v, %v; want %s", tc.pending, got, err, tc.want)
		}
	}
	if ran := remote.terraform.Ran(); !slices.Equal(ran, []string{"cluster init", "cluster state list", "cluster init", "cluster state list"}) {
		t.Errorf("Terraform ran %v on the remote backend", ran)
	}
}

// A fresh process's directory has the stage's variables and state but no
// data directory: Destroy initializes the root before it lists the state.
func TestUnitDestroyInitializesAStageRebuiltFromTheStore(t *testing.T) {
	r := newRun(t, "east")
	st := clusterStage("east")
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(st.Directory(r.engine.Directory), terraform.DataDirectory)); err != nil {
		t.Fatal(err)
	}
	if got, err := r.destroy(t, st, Destroy{}); err != nil || got.State != Destroyed {
		t.Fatalf("Destroy = %+v, %v", got, err)
	}
}

// Before runs once the state holds resources and before the destroy; its
// error stops the destroy, and an empty state never calls it.
func TestUnitBeforeRunsOnlyForAStateWithResources(t *testing.T) {
	r := newRun(t, "east")
	st := clusterStage("east")
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	errBefore := errors.New("not yet")
	calls := 0
	before := func(context.Context) error {
		calls++
		r.events.add("before")
		return errBefore
	}
	if _, err := r.destroy(t, st, Destroy{Before: before}); !errors.Is(err, errBefore) {
		t.Fatalf("Destroy = %v, want Before's error", err)
	}
	if left, _ := r.cloud.List(); len(left) != 1 {
		t.Errorf("a refused Before still destroyed: %v", left)
	}
	before = func(context.Context) error { calls++; r.events.add("before"); return nil }
	if _, err := r.destroy(t, st, Destroy{Before: before}); err != nil {
		t.Fatal(err)
	}
	events := r.events.all()
	if last := slices.Index(events, "cluster destroy"); last < 0 || slices.Index(events, "before") > last {
		t.Errorf("events %v, want Before before the destroy", events)
	}
	if _, err := r.destroy(t, st, Destroy{Before: before}); err != nil || calls != 2 {
		t.Errorf("an empty state called Before: %d calls, %v", calls, err)
	}
}

// Before runs within the destroy's bound, not beside it: its context ends
// with the bound, and a Before still waiting then stops the destroy with
// nothing destroyed.
func TestUnitBeforeRunsWithinTheDestroysBound(t *testing.T) {
	r := newRun(t, "east")
	st := clusterStage("east")
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	const bound = 40 * time.Minute
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		var left time.Duration
		waiting := func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok {
				return errors.New("no deadline")
			}
			left = deadline.Sub(started)
			<-ctx.Done()
			return ctx.Err()
		}
		_, err := r.engine.Destroy(t.Context(), st, Destroy{Bound: bound, Before: waiting})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Destroy with a Before that never returns = %v, want the bound's deadline", err)
		}
		if left != bound || time.Since(started) != bound {
			t.Errorf("Before had %s and the destroy returned after %s, want both %s", left, time.Since(started), bound)
		}
		spending := func(context.Context) error { <-time.After(bound); return nil }
		if _, err := r.engine.Destroy(t.Context(), st, Destroy{Bound: bound, Before: spending}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Destroy after a Before that spent the bound = %v, want the bound's deadline", err)
		}
	})
	if left, _ := r.cloud.List(); len(left) != 1 {
		t.Errorf("a Before past the bound still destroyed: %v", left)
	}
}

// A stage whose variables name another owner is refused by Check, before
// anything is destroyed, and by Destroy; one never applied or empty
// passes Check.
func TestUnitAForeignStageIsRefusedBeforeItIsDestroyed(t *testing.T) {
	r := newRun(t, "east")
	st := clusterStage("east")
	if err := r.engine.Check(t.Context(), st); err != nil {
		t.Fatalf("a stage never applied failed its check: %v", err)
	}
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if err := r.engine.Check(t.Context(), st); err != nil {
		t.Fatalf("the run's own stage failed its check: %v", err)
	}
	file := filepath.Join(st.Directory(r.engine.Directory), terraform.VariablesFile)
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	v["ownership"] = journal.Ownership{Owner: "iw-lab-another", Labels: map[string]string{}}
	if err := journal.WriteJSON(file, v); err != nil {
		t.Fatal(err)
	}
	if err := r.engine.Check(t.Context(), st); !errors.Is(err, terraform.ErrOwner) {
		t.Errorf("Check = %v, want ErrOwner", err)
	}
	if _, err := r.destroy(t, st, Destroy{}); !errors.Is(err, terraform.ErrOwner) {
		t.Errorf("Destroy = %v, want ErrOwner", err)
	}
	if left, _ := r.cloud.List(); len(left) != 1 {
		t.Errorf("a foreign stage was destroyed: %v", left)
	}
}

// Check and Destroy fail, naming the stage, when the stage cannot be
// opened or its state cannot be read.
func TestUnitCheckAndDestroyNameTheStageTheyCannotRead(t *testing.T) {
	r := newRun(t, "east")
	st := clusterStage("east")
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	r.providers["east"].Unavailable("Refresh")
	if err := r.engine.Check(t.Context(), st); err == nil || !bytes.Contains([]byte(err.Error()), []byte("east worker-cluster")) {
		t.Errorf("Check with credentials that cannot be renewed = %v", err)
	}
	r.providers["east"].Unavailable("Refresh")
	if _, err := r.destroy(t, st, Destroy{}); err == nil {
		t.Error("Destroy with credentials that cannot be renewed passed")
	}
	r.engine.Store = nil
	if err := r.engine.Check(t.Context(), st); !errors.Is(err, ErrNoStore) {
		t.Errorf("Check without a store = %v", err)
	}
	if _, err := r.destroy(t, st, Destroy{}); !errors.Is(err, ErrNoStore) {
		t.Errorf("Destroy without a store = %v", err)
	}
}
