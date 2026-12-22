package pg

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// ModuleRange reads up to q.Limit+1 of acct's module's runs created from
// q.From until q.To, newest first and by ID within one time, those after
// q.After, the last run of the page before.
//
// ref: Spacelift as observed, 2026-12-22 (C350): runsInRange answers newest first, one second's runs by id descending
func (s *Store) ModuleRange(ctx context.Context, acct kernel.AccountID, module kernel.ULID, q read.Query) ([]lifecycle.Run, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+runColumns+` FROM runs
		WHERE account_id = $1 AND module_id = $2 AND created_at >= $3 AND created_at < $4
			AND ($5::uuid IS NULL OR (created_at, id) < (SELECT created_at, id FROM runs
				WHERE account_id = $1 AND id = $5))
		ORDER BY created_at DESC, id DESC LIMIT $6`,
		acct, module, q.From, q.To, q.After, q.Limit+1)
	if err != nil {
		return nil, fmt.Errorf("runs: list the runs of module %s: %w", module, sql.Unavailable(err))
	}
	defer rows.Close()
	var out []lifecycle.Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("runs: list a run of module %s: %w", module, sql.Unavailable(err))
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: list the runs of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}
