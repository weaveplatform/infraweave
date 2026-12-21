package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// SetConfigElements seals elements, the environment a module's run was
// created with, to its row.
func (s *Store) SetConfigElements(ctx context.Context, run lifecycle.Run, elements []runsapi.ConfigElement) error {
	// Strings, booleans and byte slices alone, so never an error.
	doc, _ := json.Marshal(elements)
	sealed, err := s.seal.SealColumn(ctx, configElements, []string{run.Account.UUID(), run.ID.UUID()}, doc)
	if err != nil {
		return fmt.Errorf("runs: seal run %s's configuration elements: %w", run.ID, err)
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE runs SET config_elements_sealed = $3
		WHERE account_id = $1 AND id = $2`, run.Account, run.ID, sealed); err != nil {
		return fmt.Errorf("runs: write run %s's configuration elements: %w", run.ID, sql.Unavailable(err))
	}
	return nil
}

// ConfigElements opens the environment a module's run was created with,
// none for a run without.
func (s *Store) ConfigElements(ctx context.Context, run lifecycle.Run) ([]runsapi.ConfigElement, error) {
	var sealed []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT config_elements_sealed FROM runs
		WHERE account_id = $1 AND id = $2`, run.Account, run.ID).Scan(&sealed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("%w: %s", lifecycle.ErrNotFound, run.ID)
	case err != nil:
		return nil, fmt.Errorf("runs: read run %s's configuration elements: %w", run.ID, sql.Unavailable(err))
	case sealed == nil:
		return nil, nil
	}
	v, err := s.seal.OpenColumn(ctx, configElements, []string{run.Account.UUID(), run.ID.UUID()}, sealed)
	if err != nil {
		return nil, fmt.Errorf("runs: open run %s's configuration elements: %w", run.ID, err)
	}
	var out []runsapi.ConfigElement
	if err := json.Unmarshal(v.Reveal(), &out); err != nil {
		return nil, fmt.Errorf("runs: decode run %s's configuration elements: %w", run.ID, err)
	}
	return out, nil
}

// QueuedOfModule reads acct's module's QUEUED runs, oldest first.
func (s *Store) QueuedOfModule(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]lifecycle.Run, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT `+runColumns+` FROM runs
		WHERE account_id = $1 AND module_id = $2 AND state = $3 ORDER BY id`,
		acct, module, string(kernel.RunStateQueued))
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (lifecycle.Run, error) { return scanRun(row) })
	if err != nil {
		return nil, fmt.Errorf("runs: read the queued runs of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}

// TakeModuleLock makes run hold its module's run lock when no run holds
// it, and reports whether it does.
func (s *Store) TakeModuleLock(ctx context.Context, run lifecycle.Run) (bool, error) {
	if run.Module == nil {
		return false, fmt.Errorf("runs: run %s belongs to no module: %w", run.ID, lifecycle.ErrRefused)
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO module_run_locks (account_id, module_id, run_id)
		VALUES ($1, $2, $3) ON CONFLICT (account_id, module_id) DO NOTHING`,
		run.Account, run.Module.ID, run.ID)
	if err != nil {
		return false, fmt.Errorf("runs: lock module %s for run %s: %w", run.Module.ID, run.ID, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 1, nil
}

// HoldsModuleLock reports whether run holds its module's run lock.
func (s *Store) HoldsModuleLock(ctx context.Context, run lifecycle.Run) (bool, error) {
	var held bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM module_run_locks
		WHERE account_id = $1 AND run_id = $2)`, run.Account, run.ID).Scan(&held); err != nil {
		return false, fmt.Errorf("runs: read the module run lock of run %s: %w", run.ID, sql.Unavailable(err))
	}
	return held, nil
}

// DeleteModule deletes acct's module's run lock and runs, whose
// transitions go with them, in the context's transaction.
func (s *Store) DeleteModule(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error {
	q := tx.Q(ctx, s.db)
	for _, stmt := range []string{
		`DELETE FROM module_run_locks WHERE account_id = $1 AND module_id = $2`,
		`DELETE FROM runs WHERE account_id = $1 AND module_id = $2`,
	} {
		if _, err := q.Exec(ctx, stmt, acct, module); err != nil {
			return fmt.Errorf("runs: delete the runs of module %s: %w", module, sql.Unavailable(err))
		}
	}
	return nil
}

// ModuleUnended reads acct's module's runs that have not ended, oldest
// first, with their types and states, in the context's transaction.
func (s *Store) ModuleUnended(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]runsapi.UnendedRun, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT id, type, state FROM runs
		WHERE account_id = $1 AND module_id = $2 AND state <> ALL($3)
		ORDER BY id`, acct, module, terminalStates())
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (runsapi.UnendedRun, error) {
		var (
			r          runsapi.UnendedRun
			typ, state string
		)
		err := row.Scan(&r.ID, &typ, &state)
		r.Type, r.State = kernel.RunType(typ), kernel.RunState(state)
		return r, err //nolint:wrapcheck // CollectRows' caller names the read
	})
	if err != nil {
		return nil, fmt.Errorf("runs: read the unended runs of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}
