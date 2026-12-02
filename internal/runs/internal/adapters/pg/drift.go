package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// ReplaceDrift makes addresses the resources of run's stack that are
// marked drifted, as run, a drift detection run, found them at at, in
// the context's transaction: the stack's row names run, an address
// already marked keeps the time and run that marked it first, and an
// address not among addresses loses its mark. No addresses clear the
// stack's marks and its row. Every write of a stack's marks takes the
// stack's row first, so a detection and an apply that finish together
// never wait on each other's rows in opposite orders.
func (s *Store) ReplaceDrift(ctx context.Context, run lifecycle.Run, addresses []string, at time.Time) error {
	q := tx.Q(ctx, s.db)
	if len(addresses) == 0 {
		for _, stmt := range []string{
			`DELETE FROM stack_drift WHERE account_id = $1 AND stack_id = $2`,
			`DELETE FROM stack_drifted_resources WHERE account_id = $1 AND stack_id = $2`,
		} {
			if _, err := q.Exec(ctx, stmt, run.Account, run.Stack); err != nil {
				return fmt.Errorf("runs: clear stack %s's drift: %w", run.Stack,
					sql.Unavailable(err))
			}
		}
		return nil
	}
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO stack_drift (account_id, stack_id, detected_by_run_id, detected_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (account_id, stack_id) DO UPDATE SET
				detected_by_run_id = EXCLUDED.detected_by_run_id,
				detected_at = EXCLUDED.detected_at`,
			[]any{run.Account, run.Stack, run.ID, at},
		},
		{
			`DELETE FROM stack_drifted_resources
			WHERE account_id = $1 AND stack_id = $2 AND address <> ALL($3::text[])`,
			[]any{run.Account, run.Stack, addresses},
		},
		{
			`INSERT INTO stack_drifted_resources (account_id, stack_id, address, drifted_at, run_id)
			SELECT DISTINCT $1::uuid, $2::uuid, a, $4::timestamptz, $3::uuid
			FROM unnest($5::text[]) AS a
			ON CONFLICT (account_id, stack_id, address) DO NOTHING`,
			[]any{run.Account, run.Stack, run.ID, at, addresses},
		},
	} {
		if _, err := q.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			return fmt.Errorf("runs: mark stack %s's drift: %w", run.Stack, sql.Unavailable(err))
		}
	}
	return nil
}

// ClearDrifted removes the marks of addresses, which run's apply changed,
// from run's stack, and the stack's row with the last of its marks, in
// the context's transaction, which holds the stack's row until it ends.
func (s *Store) ClearDrifted(ctx context.Context, run lifecycle.Run, addresses []string) error {
	q := tx.Q(ctx, s.db)
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM stack_drift
		WHERE account_id = $1 AND stack_id = $2 FOR UPDATE`, run.Account, run.Stack).Scan(&one)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("runs: read stack %s's drift: %w", run.Stack, sql.Unavailable(err))
	}
	if _, err := q.Exec(ctx, `DELETE FROM stack_drifted_resources
		WHERE account_id = $1 AND stack_id = $2 AND address = ANY($3::text[])`,
		run.Account, run.Stack, addresses); err != nil {
		return fmt.Errorf("runs: clear stack %s's drifted resources: %w", run.Stack,
			sql.Unavailable(err))
	}
	if _, err := q.Exec(ctx, `DELETE FROM stack_drift d WHERE d.account_id = $1 AND d.stack_id = $2
		AND NOT EXISTS (SELECT 1 FROM stack_drifted_resources r
			WHERE r.account_id = d.account_id AND r.stack_id = d.stack_id)`,
		run.Account, run.Stack); err != nil {
		return fmt.Errorf("runs: clear stack %s's drift: %w", run.Stack, sql.Unavailable(err))
	}
	return nil
}

// Drifted reads the drift detection run that found each of acct's stacks
// drifted, keyed by stack ID; a stack that is not drifted is absent.
func (s *Store) Drifted(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]kernel.ULID, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT stack_id, detected_by_run_id FROM stack_drift
		WHERE account_id = $1 AND stack_id = ANY($2)`, acct, stacks)
	if err != nil {
		return nil, fmt.Errorf("runs: read the stacks' drift: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID]kernel.ULID{}
	var stack, run kernel.ULID
	if _, err := pgx.ForEachRow(rows, []any{&stack, &run}, func() error {
		out[stack] = run
		return nil
	}); err != nil {
		return nil, fmt.Errorf("runs: read the stacks' drift: %w", sql.Unavailable(err))
	}
	return out, nil
}

// DriftedResources reads the resources of acct's stack that are marked
// drifted, in the order of their addresses.
func (s *Store) DriftedResources(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.DriftedResource, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT address, drifted_at, run_id
		FROM stack_drifted_resources WHERE account_id = $1 AND stack_id = $2
		ORDER BY address`, acct, stack)
	if err != nil {
		return nil, fmt.Errorf("runs: read stack %s's drifted resources: %w", stack,
			sql.Unavailable(err))
	}
	out := []runsapi.DriftedResource{}
	var r runsapi.DriftedResource
	if _, err := pgx.ForEachRow(rows, []any{&r.Address, &r.DriftedAt, &r.Run}, func() error {
		out = append(out, r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("runs: read stack %s's drifted resources: %w", stack,
			sql.Unavailable(err))
	}
	return out, nil
}
