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
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

var _ external.Store = (*Store)(nil)

// AttachExternal records run's external dependency ids, each with the
// status its ID has, after creating a PENDING ID that has none. The upsert
// locks each ID's row, so a mark waits for the creation to commit and then
// sees its run, or the creation waits for the mark and takes its status.
func (s *Store) AttachExternal(ctx context.Context, run lifecycle.Run, ids []string) error {
	q := tx.Q(ctx, s.db)
	for _, id := range ids {
		var (
			status    string
			completed *time.Time
		)
		err := q.QueryRow(ctx, `INSERT INTO external_dependencies
			(account_id, dependency_id, status, created_at) VALUES ($1, $2, 'PENDING', $3)
			ON CONFLICT (account_id, dependency_id)
			DO UPDATE SET dependency_id = EXCLUDED.dependency_id
			RETURNING status, completed_at`, run.Account, id, run.CreatedAt).Scan(&status, &completed)
		if err != nil {
			return fmt.Errorf("runs: record external dependency %q: %w", id, sql.Unavailable(err))
		}
		if _, err := q.Exec(ctx, `INSERT INTO run_external_dependencies
			(account_id, run_id, dependency_id, status, created_at, completed_at)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			run.Account, run.ID, id, status, run.CreatedAt, completed); err != nil {
			return fmt.Errorf("runs: attach external dependency %q to run %s: %w", id, run.ID,
				sql.Unavailable(err))
		}
	}
	return nil
}

// ExternalDependencies reads the external dependencies each of acct's runs
// carries, by ID.
func (s *Store) ExternalDependencies(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]external.Dependency, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT run_id, dependency_id, status, created_at,
		completed_at FROM run_external_dependencies
		WHERE account_id = $1 AND run_id = ANY($2) ORDER BY run_id, dependency_id`, acct, runs)
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' external dependencies: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := make(map[kernel.ULID][]external.Dependency, len(runs))
	for rows.Next() {
		var (
			run    kernel.ULID
			d      external.Dependency
			status string
		)
		if err := rows.Scan(&run, &d.ID, &status, &d.CreatedAt, &d.CompletedAt); err != nil {
			return nil, fmt.Errorf("runs: read a run's external dependency: %w", sql.Unavailable(err))
		}
		d.Status, d.CreatedAt = external.Status(status), d.CreatedAt.UTC()
		if d.CompletedAt != nil {
			at := d.CompletedAt.UTC()
			d.CompletedAt = &at
		}
		out[run] = append(out[run], d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read the runs' external dependencies: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Mark records status as acct's id's unless a mark completed it already,
// in which case it changes nothing and reports false. The row stays
// locked until the transaction ends.
func (s *Store) Mark(ctx context.Context, acct kernel.AccountID, id string, status external.Status, at time.Time) (bool, error) {
	var completed *time.Time
	if status != external.Pending {
		completed = &at
	}
	var got string
	err := tx.Q(ctx, s.db).QueryRow(ctx, `INSERT INTO external_dependencies
		(account_id, dependency_id, status, created_at, completed_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (account_id, dependency_id) DO UPDATE
		SET status = EXCLUDED.status, completed_at = EXCLUDED.completed_at
		WHERE external_dependencies.status = 'PENDING'
		RETURNING status`, acct, id, string(status), at, completed).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("runs: mark external dependency %q: %w", id, sql.Unavailable(err))
	}
	return true, nil
}

// Carriers reads acct's runs that carry id, in the order of their IDs.
func (s *Store) Carriers(ctx context.Context, acct kernel.AccountID, id string) ([]external.Carrier, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT r.id, r.stack_id, r.state
		FROM run_external_dependencies d
		JOIN runs r ON r.account_id = d.account_id AND r.id = d.run_id
		WHERE d.account_id = $1 AND d.dependency_id = $2 ORDER BY r.id`, acct, id)
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs carrying %q: %w", id, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (external.Carrier, error) {
		var (
			c     external.Carrier
			state string
		)
		err := row.Scan(&c.Run, &c.Stack, &state)
		c.State = kernel.RunState(state)
		return c, err //nolint:wrapcheck // CollectRows' caller names the read
	})
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs carrying %q: %w", id, sql.Unavailable(err))
	}
	return out, nil
}

// Resolve sets status on each of acct's runs' records of id, completed at
// at unless it is PENDING.
func (s *Store) Resolve(ctx context.Context, acct kernel.AccountID, id string, status external.Status, at time.Time) error {
	var completed *time.Time
	if status != external.Pending {
		completed = &at
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE run_external_dependencies
		SET status = $3, completed_at = $4 WHERE account_id = $1 AND dependency_id = $2`,
		acct, id, string(status), completed); err != nil {
		return fmt.Errorf("runs: resolve external dependency %q: %w", id, sql.Unavailable(err))
	}
	return nil
}
