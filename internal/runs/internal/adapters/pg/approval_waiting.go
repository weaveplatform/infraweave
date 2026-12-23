package pg

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// WaitingApprovalOwners pages the stacks and the modules whose runs may wait
// for an approval by their stable identities, without policy joins.
func (s *Store) WaitingApprovalOwners(ctx context.Context, account kernel.AccountID, after kernel.ULID, limit int) ([]lifecycle.Schedule, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT DISTINCT coalesce(stack_id,module_id) AS owner, stack_id IS NULL FROM runs
		WHERE account_id=$1 AND ($2::uuid IS NULL OR coalesce(stack_id,module_id)>$2)
		AND state IN ('QUEUED','UNCONFIRMED','PENDING_REVIEW') ORDER BY owner LIMIT $3`, account, after, limit)
	if err != nil {
		return nil, fmt.Errorf("runs: select approval owners: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := []lifecycle.Schedule{}
	for rows.Next() {
		var (
			id     kernel.ULID
			module bool
		)
		if err := rows.Scan(&id, &module); err != nil {
			return nil, fmt.Errorf("runs: scan approval owner: %w", sql.Unavailable(err))
		}
		if module {
			out = append(out, lifecycle.Schedule{Module: id})
		} else {
			out = append(out, lifecycle.Schedule{Stack: id})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read approval owner rows: %w", sql.Unavailable(err))
	}
	return out, nil
}

// WaitingApprovals excludes QUEUED, whose scheduling owns the first gate.
func (s *Store) WaitingApprovals(ctx context.Context, account kernel.AccountID, stack kernel.ULID) ([]lifecycle.Run, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+runColumns+` FROM runs WHERE account_id=$1 AND stack_id=$2
		AND state IN ('UNCONFIRMED','PENDING_REVIEW') ORDER BY id`, account, stack)
	if err != nil {
		return nil, fmt.Errorf("runs: select waiting approvals: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := []lifecycle.Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("runs: scan waiting approval: %w", sql.Unavailable(err))
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read waiting approval rows: %w", sql.Unavailable(err))
	}
	return out, nil
}
