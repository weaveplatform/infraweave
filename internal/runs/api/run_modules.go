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
// each stack's tracked run resolved, a back edge internal/app binds after it
// constructs that domain. A call runs in the transaction of the report
// that moves the run, so what it writes commits with the move, and an
// error refuses the report. No other run is reported.
type RunModules interface {
	// Resolved records modules, what acct's stack's run resolved when it
	// initialized, from any registry; none when it resolved none. A run
	// that skipped its initialization is not reported.
	Resolved(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID, modules []ResolvedModule) error
	// Applied records that acct's stack's run, which Resolved heard of when
	// it initialized, finished after it applied. A run whose plan changed
	// nothing applies nothing and is not reported.
	Applied(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID) error
}
