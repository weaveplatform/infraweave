package read_test

import (
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

func TestUnitTraceStatus(t *testing.T) {
	waited := []lifecycle.Step{{State: kernel.RunStateQueued}, {State: kernel.RunStateReady}}
	worked := slices.Concat(waited, []lifecycle.Step{{State: kernel.RunStatePreparing}})
	for name, c := range map[string]struct {
		state   kernel.RunState
		history []lifecycle.Step
		stored  bool
		want    read.TraceStatus
	}{
		"waiting for a worker":       {kernel.RunStateReady, waited, false, read.TracesProcessing},
		"on a worker":                {kernel.RunStatePlanning, worked, false, read.TracesPartial},
		"waiting for confirmation":   {kernel.RunStateUnconfirmed, worked, true, read.TracesPartial},
		"canceled before any worker": {kernel.RunStateCanceled, waited, false, read.TracesNotEligible},
		"ended with its spans":       {kernel.RunStateFinished, worked, true, read.TracesAvailable},
		"ended without spans":        {kernel.RunStateFailed, worked, false, read.TracesUnavailable},
	} {
		if got := read.TraceStatusOf(lifecycle.Run{State: c.state}, c.history, c.stored); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
