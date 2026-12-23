package testcase

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// TestUnitModuleTestCaseOutcome checks the outcome rule: a plain case
// passes when its run reaches FINISHED, and a negative case when its run
// ends FAILED, whichever phase failed and whether its destroy ran.
//
// ref: decision 0014 § "Module versions", "Test outcome"
// ref: Spacelift as observed, 2026-12-19
func TestUnitModuleTestCaseOutcome(t *testing.T) {
	const (
		finished = kernel.RunStateFinished
		failed   = kernel.RunStateFailed
	)
	for name, c := range map[string]struct {
		negative bool
		e        runsapi.TestEnded
		want     bool
	}{
		"plain finished":                   {false, runsapi.TestEnded{State: finished, Destroyed: true}, true},
		"plain failed in initializing":     {false, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStateInitializing}, false},
		"plain failed in planning":         {false, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStatePlanning}, false},
		"plain failed in applying":         {false, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStateApplying, Destroyed: true}, false},
		"plain failed in destroying":       {false, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStateDestroying}, false},
		"plain canceled":                   {false, runsapi.TestEnded{State: kernel.RunStateCanceled}, false},
		"plain stopped":                    {false, runsapi.TestEnded{State: kernel.RunStateStopped}, false},
		"negative failed in initializing":  {true, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStateInitializing}, true},
		"negative failed in planning":      {true, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStatePlanning}, true},
		"negative apply failed, destroyed": {true, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStateApplying, Destroyed: true}, true},
		// The two rows the maintainer's rule decides: a negative case passes
		// when its run fails, whichever phase it fails in.
		"negative apply failed, destroy failed": {true, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStateApplying}, true},
		"negative failed in destroying":         {true, runsapi.TestEnded{State: failed, FailedIn: kernel.RunStateDestroying}, true},
		"negative finished":                     {true, runsapi.TestEnded{State: finished, Destroyed: true}, false},
		"negative finished, destroy skipped":    {true, runsapi.TestEnded{State: finished, FailedIn: kernel.RunStateApplying}, false},
		"negative canceled":                     {true, runsapi.TestEnded{State: kernel.RunStateCanceled}, false},
		"negative stopped":                      {true, runsapi.TestEnded{State: kernel.RunStateStopped}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Passed(c.negative, c.e); got != c.want {
				t.Errorf("Passed(%t, %+v) = %t, want %t", c.negative, c.e, got, c.want)
			}
		})
	}
}
