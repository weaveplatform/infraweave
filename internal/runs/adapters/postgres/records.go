package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// RunRecords reads what the runs of each of acct's stacks did to it, keyed
// by stack ID; a stack no run changed the state of is absent. The state's
// time is that of the tracked run's last transition to a stack's state,
// the one Projection answers, so a run canceled after it leaves it.
func (s *Store) RunRecords(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.RunRecord, error) {
	states := kernel.StackStates()
	names := make([]string, len(states))
	for i, st := range states {
		names[i] = string(st)
	}
	fail := func(err error) (map[kernel.ULID]stacksapi.RunRecord, error) {
		return nil, fmt.Errorf("runs: read the stacks' run records: %w", sql.Unavailable(err))
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT s.stack_id, s.tracked_run_id, st.timestamp, s.last_apply_at,
			CASE WHEN r.type = $4 AND r.state = ANY($5) AND r.delta IS NOT NULL THEN r.id END,
			d.id
		FROM stack_run_state s
		JOIN runs r ON r.account_id = s.account_id AND r.id = s.tracked_run_id
		LEFT JOIN LATERAL (
			SELECT t.timestamp FROM run_state_transitions t
			WHERE t.account_id = s.account_id AND t.run_id = s.tracked_run_id AND t.state = ANY($3)
			ORDER BY t.sequence DESC LIMIT 1) st ON true
		LEFT JOIN LATERAL (
			SELECT dr.id, dr.state_changed_at FROM runs dr
			WHERE dr.account_id = s.account_id AND dr.stack_id = s.stack_id
				AND dr.type = $4 AND dr.state = $6
			ORDER BY dr.state_changed_at DESC LIMIT 1) d
			ON (s.last_apply_at IS NULL OR s.last_apply_at < d.state_changed_at)
				AND NOT EXISTS (SELECT 1 FROM runs p
					WHERE p.account_id = s.account_id AND p.stack_id = s.stack_id
						AND p.type = $7 AND p.state <> ALL($8))
		WHERE s.account_id = $1 AND s.stack_id = ANY($2)`,
		acct, stacks, names, string(kernel.RunTypeDestroy),
		[]string{string(kernel.RunStateFailed), string(kernel.RunStateStopped)},
		string(kernel.RunStateFinished), string(kernel.RunTypeTracked), terminalStates())
	if err != nil {
		return fail(err)
	}
	out := map[kernel.ULID]stacksapi.RunRecord{}
	var (
		stack kernel.ULID
		r     stacksapi.RunRecord
	)
	if _, err := pgx.ForEachRow(rows, []any{
		&stack, &r.StateSetBy, &r.StateSetAt, &r.LastApplyAt, &r.FailedDestroy, &r.Destroyed,
	}, func() error {
		out[stack] = r
		return nil
	}); err != nil {
		return fail(err)
	}
	return out, nil
}
