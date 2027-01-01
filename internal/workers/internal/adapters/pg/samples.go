package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/sample"
)

var _ sample.Store = (*Store)(nil)

// Sample writes at's sample of each pool of every account in one
// statement. It inserts in key order, so two replicas sampling the same
// minute at once wait on each other's rows in the same order, and the
// later one writes nothing rather than deadlocking.
func (s *Store) Sample(ctx context.Context, at time.Time, queued map[kernel.ULID]int) (int, error) {
	pools := make([]kernel.ULID, 0, len(queued))
	counts := make([]int64, 0, len(queued))
	for p, n := range queued {
		pools, counts = append(pools, p), append(counts, int64(n))
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO worker_pool_samples (account_id,
			worker_pool_id, sampled_at, busy_workers, registered_workers, queued_runs)
		SELECT p.account_id, p.id, $1,
			(SELECT count(*) FROM workers w
				WHERE w.account_id = p.account_id AND w.pool_id = p.id AND w.busy),
			(SELECT count(*) FROM workers w
				WHERE w.account_id = p.account_id AND w.pool_id = p.id),
			coalesce((SELECT q.n FROM unnest($2::uuid[], $3::bigint[]) AS q(pool, n)
				WHERE q.pool = p.id), 0)
		FROM worker_pools p
		ORDER BY p.account_id, p.id
		ON CONFLICT DO NOTHING`, at, pools, counts)
	if err != nil {
		return 0, fmt.Errorf("workers: sample the pools at %s: %w", at, sql.Unavailable(err))
	}
	return int(tag.RowsAffected()), nil
}

// Prune deletes up to batch of the samples taken before before, of every
// account. The index worker_pool_samples_at serves it.
func (s *Store) Prune(ctx context.Context, before time.Time, batch int) (int, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM worker_pool_samples
		WHERE (account_id, worker_pool_id, sampled_at) IN (
			SELECT account_id, worker_pool_id, sampled_at FROM worker_pool_samples
			WHERE sampled_at < $1 LIMIT $2)`, before, batch)
	if err != nil {
		return 0, fmt.Errorf("workers: prune the pool samples before %s: %w", before,
			sql.Unavailable(err))
	}
	return int(tag.RowsAffected()), nil
}

// Between reads acct's samples of pool taken from from up to, not
// including, to, oldest first, along the primary key.
func (s *Store) Between(ctx context.Context, acct kernel.AccountID, pool kernel.ULID, from, to time.Time) ([]workersapi.Sample, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT sampled_at, busy_workers,
			registered_workers, queued_runs FROM worker_pool_samples
		WHERE account_id = $1 AND worker_pool_id = $2 AND sampled_at >= $3 AND sampled_at < $4
		ORDER BY sampled_at`, acct, pool, from, to)
	if err != nil {
		return nil, fmt.Errorf("workers: read pool %s's samples: %w", pool, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (workersapi.Sample, error) {
		var v workersapi.Sample
		err := r.Scan(&v.At, &v.Busy, &v.Registered, &v.Queued)
		return v, err //nolint:wrapcheck // CollectRows' caller names the read
	})
	if err != nil {
		return nil, fmt.Errorf("workers: read pool %s's samples: %w", pool, sql.Unavailable(err))
	}
	return out, nil
}

// SampledAccounts reads the accounts with a sample taken from from up to,
// not including, to.
func (s *Store) SampledAccounts(ctx context.Context, from, to time.Time) ([]kernel.AccountID, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT DISTINCT account_id FROM worker_pool_samples
		WHERE sampled_at >= $1 AND sampled_at < $2 ORDER BY account_id`, from, to)
	if err != nil {
		return nil, fmt.Errorf("workers: read the sampled accounts: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[kernel.AccountID])
	if err != nil {
		return nil, fmt.Errorf("workers: read the sampled accounts: %w", sql.Unavailable(err))
	}
	return out, nil
}

// BusyPercentile reads the percentile of acct's busy workers over the
// minutes from from up to, not including, to.
func (s *Store) BusyPercentile(ctx context.Context, acct kernel.AccountID, percentile int, from, to time.Time) (int64, error) {
	var busy int64
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT coalesce(
			percentile_disc($2::float8 / 100) WITHIN GROUP (ORDER BY busy), 0)
		FROM (SELECT sum(busy_workers) AS busy FROM worker_pool_samples
			WHERE account_id = $1 AND sampled_at >= $3 AND sampled_at < $4
			GROUP BY sampled_at) AS minutes`, acct, percentile, from, to).Scan(&busy); err != nil {
		return 0, fmt.Errorf("workers: read account %s's busy workers: %w", acct, sql.Unavailable(err))
	}
	return busy, nil
}

// MostRegistered reads the most workers acct's pools had registered together
// in a minute from from up to, not including, to.
func (s *Store) MostRegistered(ctx context.Context, acct kernel.AccountID, from, to time.Time) (int64, error) {
	var n int64
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT coalesce(max(workers), 0)
		FROM (SELECT sum(registered_workers) AS workers FROM worker_pool_samples
			WHERE account_id = $1 AND sampled_at >= $2 AND sampled_at < $3
			GROUP BY sampled_at) AS minutes`, acct, from, to).Scan(&n); err != nil {
		return 0, fmt.Errorf("workers: read account %s's registered workers: %w", acct, sql.Unavailable(err))
	}
	return n, nil
}

// Registered counts the minutes of each day acct's pools had each number of
// workers registered together.
func (s *Store) Registered(ctx context.Context, acct kernel.AccountID, from, to time.Time) ([]sample.Registered, error) {
	return collect[sample.Registered](ctx, s, acct, `SELECT date_trunc('day', sampled_at, 'UTC'), workers, count(*)
		FROM (SELECT sampled_at, sum(registered_workers)::bigint AS workers FROM worker_pool_samples
			WHERE account_id = $1 AND sampled_at >= $2 AND sampled_at < $3
			GROUP BY sampled_at) AS minutes
		GROUP BY 1, 2 ORDER BY 1, 2`, acct, from, to)
}

// RegisteredByPool lists each of acct's pools' registered workers in each
// minute it had any. A deleted pool's samples go with it.
func (s *Store) RegisteredByPool(ctx context.Context, acct kernel.AccountID, from, to time.Time) ([]workersapi.PoolWorkers, error) {
	return collect[workersapi.PoolWorkers](ctx, s, acct, `SELECT s.sampled_at, p.name, s.registered_workers::bigint
		FROM worker_pool_samples s
		JOIN worker_pools p ON p.account_id = s.account_id AND p.id = s.worker_pool_id
		WHERE s.account_id = $1 AND s.sampled_at >= $2 AND s.sampled_at < $3 AND s.registered_workers > 0
		ORDER BY s.sampled_at, p.name`, acct, from, to)
}

// collect reads query's rows, whose columns are T's fields in order.
func collect[T any](ctx context.Context, s *Store, acct kernel.AccountID, query string, args ...any) ([]T, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, query, args...)
	if err == nil {
		var out []T
		if out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[T]); err == nil {
			return out, nil
		}
	}
	return nil, fmt.Errorf("workers: read account %s's registered workers: %w", acct, sql.Unavailable(err))
}
