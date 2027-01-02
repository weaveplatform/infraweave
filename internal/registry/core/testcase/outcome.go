package testcase

import (
	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// Passed reports whether a test case passed, from how its run ended: a
// plain case when its run reached FINISHED, a negative one when its run
// ended FAILED, whichever phase failed and whether its destroy ran. A
// canceled or stopped run passes neither, and no check counts the
// resources a case created.
//
// ref: decision 0014 § "Module versions", "Test outcome"
// ref: Spacelift as observed, 2026-12-19: a test case that creates no resource passes; a cancel is not a pass
func Passed(negative bool, e runsapi.TestEnded) bool {
	if negative {
		return e.State == kernel.RunStateFailed
	}
	return e.State == kernel.RunStateFinished
}
