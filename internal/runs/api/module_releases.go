package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ReleaseTriggers asks for a module's trigger policies to be evaluated on
// a release of it.
type ReleaseTriggers interface {
	// Enqueue asks for the trigger policies of account's module to be
	// evaluated on its version, once, after the transaction ctx carries
	// commits.
	Enqueue(ctx context.Context, account kernel.AccountID, module, version kernel.ULID) error
}
