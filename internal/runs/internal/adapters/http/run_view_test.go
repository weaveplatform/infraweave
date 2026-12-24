package http

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// TestUnitRunViewPlace renders where a run stands among its stack's runs,
// why it cannot be confirmed, and what became of its plan and its stack;
// a run with no neighbour and no blocker leaves theirs out.
func TestUnitRunViewPlace(t *testing.T) {
	previous, next := kernel.NewULID(), kernel.NewULID()
	run := lifecycle.Run{ID: kernel.NewULID(), Type: kernel.RunTypeDestroy, State: kernel.RunStateUnconfirmed}
	got := runOf(read.View{
		Run: run, Place: read.Place{Previous: &previous, Next: &next, MostRecent: true},
		Guards: read.Guards{Confirm: "a confirm needs a plan"}, Expired: true, DeletesStack: true, DetailedResources: true,
	})
	if got.Previous == nil || got.Previous.Id != previous.String() || got.Next == nil || got.Next.Id != next.String() {
		t.Errorf("previous %v, next %v; want %s and %s", got.Previous, got.Next, previous, next)
	}
	if !got.IsMostRecent || !got.Expired || !got.DeletesStack || !got.SupportsDetailedResources {
		t.Errorf("isMostRecent %v, expired %v, deletesStack %v, supportsDetailedResources %v; want all true",
			got.IsMostRecent, got.Expired, got.DeletesStack, got.SupportsDetailedResources)
	}
	if got.CanConfirm || got.ConfirmBlocker == nil || *got.ConfirmBlocker != "a confirm needs a plan" {
		t.Errorf("canConfirm %v, confirmBlocker %v", got.CanConfirm, got.ConfirmBlocker)
	}
	if got := runOf(read.View{Run: run}); got.Previous != nil || got.Next != nil || got.ConfirmBlocker != nil || !got.CanConfirm {
		t.Errorf("an unblocked run alone: previous %v, next %v, confirmBlocker %v, canConfirm %v",
			got.Previous, got.Next, got.ConfirmBlocker, got.CanConfirm)
	}
}
