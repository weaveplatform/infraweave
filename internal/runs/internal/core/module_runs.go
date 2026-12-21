package core

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// ModuleStore is what the module's runs port reads and deletes through.
type ModuleStore interface {
	// ModuleUnended reads acct's module's runs that have not ended,
	// oldest first, with their types and states, in the context's
	// transaction.
	ModuleUnended(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]runsapi.UnendedRun, error)
}

// ModuleRuns is the runsapi.ModuleRuns the registry reads and deletes a
// module's runs through.
type ModuleRuns struct{ store ModuleStore }

var _ runsapi.ModuleRuns = (*ModuleRuns)(nil)

// NewModuleRuns returns the port over store.
func NewModuleRuns(store ModuleStore) *ModuleRuns { return &ModuleRuns{store: store} }

// Unended answers acct's module's runs that have not ended, oldest
// first, with their types and states.
func (m *ModuleRuns) Unended(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]runsapi.UnendedRun, error) {
	return m.store.ModuleUnended(ctx, acct, module) //nolint:wrapcheck // the store names the read
}
