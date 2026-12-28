package changes_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

func TestUnitARunsCardIsItsCurrentState(t *testing.T) {
	w, s, p := newWorld(t)
	delta := &kernel.PlanDelta{Add: 1}
	w.run.Type, w.run.State, w.run.Version, w.run.DriftDetection = kernel.RunTypeTracked, kernel.RunStateUnconfirmed, 6, true
	w.run.Commit = stacksapi.Commit{Message: "Add a bucket", AuthorName: "Ada"}
	w.run.TriggeredBy, w.run.Delta = "grace", delta
	want := runsapi.RunCard{
		ID: w.run.ID, Stack: w.run.Stack, Type: kernel.RunTypeTracked, DriftDetection: true, State: kernel.RunStateUnconfirmed, Sequence: 6,
		CommitMessage: "Add a bucket", CommitAuthor: "Ada", TriggeredBy: "grace", Delta: delta,
	}
	if got, err := s.Card(t.Context(), p.AccountID, w.run.ID); err != nil || got != want {
		t.Errorf("a stack's run is %+v, %v\nwant %+v", got, err, want)
	}
	module := kernel.NewULID()
	w.run.Stack, w.run.Module, w.run.Title = kernel.ULID{}, &runsapi.Module{ID: module}, "examples/basic"
	want.Stack, want.IsModule, want.Title = module, true, "examples/basic"
	if got, err := s.Card(t.Context(), p.AccountID, w.run.ID); err != nil || got != want {
		t.Errorf("a module's run is %+v, %v\nwant %+v", got, err, want)
	}
	if _, err := s.Card(t.Context(), kernel.NewAccountID(), w.run.ID); !errors.Is(err, runsapi.ErrCheckRunNotFound) {
		t.Errorf("another account's run: %v", err)
	}
	w.getErr = errDown
	if _, err := s.Card(t.Context(), p.AccountID, w.run.ID); !errors.Is(err, errDown) {
		t.Errorf("without its store: %v", err)
	}
}

func TestUnitTheChangedResourcesAreCutAndCounted(t *testing.T) {
	_, all := recorded(t)
	w, s, p := newWorld(t)
	var want []runsapi.ResourceChange
	for _, c := range all {
		if c.Metadata.Type != plan.TypeNoop && c.Metadata.Type != plan.TypeRead {
			want = append(want, runsapi.ResourceChange{Address: c.Address, Action: string(c.Metadata.Type)})
		}
	}
	if len(want) == len(all) {
		t.Fatal("the recording changes every resource it lists")
	}
	for _, limit := range []int{3, 100} {
		got, err := s.ChangedResources(t.Context(), p.AccountID, w.run.ID, limit)
		if err != nil || !reflect.DeepEqual(got, runsapi.ChangedResources{Changes: want[:min(limit, len(want))], Total: len(want)}) {
			t.Errorf("at most %d: %+v, %v\nwant %+v", limit, got, err, want)
		}
	}
	for name, set := range map[string]func(*world){
		"no plan": func(w *world) { w.key = "" }, "an expired plan": func(w *world) { w.openErr = objectstore.ErrNotFound },
	} {
		w, s, p := newWorld(t)
		set(w)
		if got, err := s.ChangedResources(t.Context(), p.AccountID, w.run.ID, 3); err != nil || got.Total != 0 || !slices.Equal(got.Changes, nil) {
			t.Errorf("%s changes %+v, %v", name, got, err)
		}
	}
	if _, err := s.ChangedResources(t.Context(), kernel.NewAccountID(), w.run.ID, 3); !errors.Is(err, runsapi.ErrCheckRunNotFound) {
		t.Errorf("another account's run: %v", err)
	}
	w.openErr = errDown
	if _, err := s.ChangedResources(t.Context(), p.AccountID, w.run.ID, 3); !errors.Is(err, errDown) {
		t.Errorf("without its document: %v", err)
	}
}
