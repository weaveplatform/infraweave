package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// TestEnded is how a module's test run ended, as a TestHook reads it: its
// account, its module and its ID, the terminal state it entered, the
// state its first failed phase was in, empty when no phase failed, and
// whether its destroy succeeded, false when it ran none or skipped it.
// It carries facts, not a verdict: the module's owner judges the test
// case from them.
//
// ref: decision 0014 § "Module versions"
type TestEnded struct {
	Account   kernel.AccountID
	Module    kernel.ULID
	Run       kernel.ULID
	State     kernel.RunState
	FailedIn  kernel.RunState
	Destroyed bool
}

// TestHook is the domain that owns modules, told of each of their test
// runs' end, a back edge internal/app binds after it constructs that
// domain. Ended runs in the transaction that ends the run, whatever ends
// it: a worker's report, a lost worker, a timer or a cancel. What it
// writes commits with the run's end, and an error rolls the end back.
type TestHook interface {
	Ended(ctx context.Context, e TestEnded) error
}
