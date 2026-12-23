package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ResolvedModule is a registry module a run's initialization resolved:
// its source address, <host>/<namespace>/<name>/<provider>, and version.
type ResolvedModule struct {
	Source  string
	Version string
}

// RunModules is the domain that owns modules, told which registry modules
// each stack's tracked run resolved and how the run ended, a back edge
// internal/app binds after it constructs that domain. A call runs in the
// transaction that moves the run, so what it writes commits with the
// move, and an error refuses the move. No other run is told of.
type RunModules interface {
	// Resolved records modules, what acct's stack's run resolved when it
	// initialized, from any registry; none when it resolved none. A run
	// that skipped its initialization is not reported.
	Resolved(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID, modules []ResolvedModule) error
	// Ended records that acct's stack's run ended, whatever ended it:
	// finished, whether or not it had changes to apply, or in any other
	// terminal state. A run that ends before it initializes is one
	// Resolved never heard of.
	Ended(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID, finished bool) error
}
