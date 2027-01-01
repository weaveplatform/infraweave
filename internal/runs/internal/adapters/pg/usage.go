package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/usage"
)

var _ usage.Store = (*Store)(nil)

// spent joins each transition t of account $1 entered from $2 up to, not
// including, $3 to its run r and the run's next transition, which a run's
// last has none of.
const spent = ` FROM run_state_transitions t
	JOIN runs r ON r.account_id = t.account_id AND r.id = t.run_id
	JOIN LATERAL (SELECT n.timestamp FROM run_state_transitions n
		WHERE n.account_id = t.account_id AND n.run_id = t.run_id AND n.sequence > t.sequence
		ORDER BY n.sequence LIMIT 1) next ON true
	WHERE t.account_id = $1 AND t.timestamp >= $2 AND t.timestamp < $3
		AND next.timestamp > t.timestamp`

// Spent sums the time acct's runs spent in the states they entered in the
// window by UTC day, run type, state and kind of worker.
func (s *Store) Spent(ctx context.Context, acct kernel.AccountID, from, to time.Time) ([]usage.Spent, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT date_trunc('day', t.timestamp, 'UTC'), r.type,
			t.state, r.worker_pool_id IS NOT NULL, sum(next.timestamp - t.timestamp)`+spent+`
		GROUP BY 1, 2, 3, 4`, acct, from, to)
	if err != nil {
		return nil, fmt.Errorf("runs: read account %s's run minutes: %w", acct, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (usage.Spent, error) {
		var v usage.Spent
		err := r.Scan(&v.Day, &v.Type, &v.State, &v.Private, &v.For)
		return v, err //nolint:wrapcheck // CollectRows' caller names the read
	})
	if err != nil {
		return nil, fmt.Errorf("runs: read account %s's run minutes: %w", acct, sql.Unavailable(err))
	}
	return out, nil
}

// RunsSpent lists the time each of acct's runs spent in each state it entered
// in the window, oldest first.
func (s *Store) RunsSpent(ctx context.Context, acct kernel.AccountID, from, to time.Time) ([]usage.RunSpent, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT r.id, r.type, t.state, t.timestamp,
			next.timestamp - t.timestamp, r.worker_pool_id, r.stack_id, r.module_id,
			coalesce(r.module->>'name', ''), coalesce(r.module->>'slug', '')`+spent+`
		ORDER BY t.timestamp, t.run_id, t.sequence`, acct, from, to)
	if err != nil {
		return nil, fmt.Errorf("runs: list account %s's run minutes: %w", acct, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (usage.RunSpent, error) {
		var v usage.RunSpent
		err := r.Scan(&v.Run, &v.Type, &v.State, &v.At, &v.For, &v.Pool, &v.Stack, &v.Module, &v.Name, &v.Slug)
		return v, err //nolint:wrapcheck // CollectRows' caller names the read
	})
	if err != nil {
		return nil, fmt.Errorf("runs: list account %s's run minutes: %w", acct, sql.Unavailable(err))
	}
	return out, nil
}
