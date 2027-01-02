package runfacts

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// ModuleStore is what the module's runs port reads and deletes through.
type ModuleStore interface {
	// ModuleUnended reads acct's module's runs that have not ended,
	// oldest first, with their types and states, in the context's
	// transaction.
	ModuleUnended(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]runsapi.UnendedRun, error)
	// DeleteModule deletes acct's module's runs with their transitions,
	// and its run lock, in the context's transaction.
	DeleteModule(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error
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

// Deleting deletes acct's module's runs in the transaction ctx carries,
// once none of them is under way: a run that has not ended still works
// on the module's code.
func (m *ModuleRuns) Deleting(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error {
	if !tx.In(ctx) {
		return runsapi.ErrNoTransaction
	}
	unended, err := m.store.ModuleUnended(ctx, acct, module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if len(unended) != 0 {
		return fmt.Errorf("%w: %d runs of module %s", runsapi.ErrModuleRunsActive, len(unended), module)
	}
	return m.store.DeleteModule(ctx, acct, module) //nolint:wrapcheck // the store names the delete
}
