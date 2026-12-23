package api

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNotProposedTest reports a run that is no test run of a module's
// proposed change, so no run takes its place.
var ErrNotProposedTest = errors.New("runs: not a test run of a proposed change")

// ErrModuleDisabled reports a module that is disabled, so it creates no
// run.
var ErrModuleDisabled = errors.New("runs: the module is disabled")

// TestRetries hears of each retry of a module's test run, a back edge
// internal/app binds after it constructs the registry domain, which keeps
// the test case each run tests.
type TestRetries interface {
	// Retried puts acct's run to in the place of from, the test run it
	// retries, in the context's transaction. ErrNotProposedTest for a from
	// that tests no proposed change and ErrModuleDisabled for a disabled
	// module's.
	Retried(ctx context.Context, acct kernel.AccountID, from, to kernel.ULID) error
}
