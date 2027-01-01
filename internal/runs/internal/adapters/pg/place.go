package pg

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// neighbour is the SQL of the ID of the tracked run of r's stack and branch
// next to r on the side cmp names, in the order dir reads that side, null
// when r is no tracked run. Its terms are the runs_branch index's, which
// answers it with one probe.
//
// ref: Spacelift as observed, 2026-12-24
func neighbour(cmp, dir string) string {
	return `(SELECT n.id FROM runs n WHERE r.type = 'TRACKED' AND n.type = 'TRACKED'
		AND n.account_id = r.account_id AND n.stack_id = r.stack_id
		AND coalesce(n.commit->>'branch', '') = coalesce(r.commit->>'branch', '')
		AND n.id ` + cmp + ` r.id ORDER BY n.id ` + dir + ` LIMIT 1)`
}

// Places reads where each of acct's runs stands among its stack's, keyed
// by run.
func (s *Store) Places(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]read.Place, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT r.id, `+neighbour("<", "DESC")+`, `+
		neighbour(">", "ASC")+`, EXISTS (SELECT 1 FROM stack_run_state s
			WHERE s.account_id = r.account_id AND s.tracked_run_id = r.id)
		FROM runs r WHERE r.account_id = $1 AND r.id = ANY($2)`, acct, runs)
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' neighbours: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := make(map[kernel.ULID]read.Place, len(runs))
	for rows.Next() {
		var (
			run kernel.ULID
			p   read.Place
		)
		if err := rows.Scan(&run, &p.Previous, &p.Next, &p.MostRecent); err != nil {
			return nil, fmt.Errorf("runs: read a run's neighbours: %w", sql.Unavailable(err))
		}
		out[run] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read the runs' neighbours: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Workspaces reads the key of the workspace each of acct's runs recorded
// last, as Workspace reads one run's; a run that recorded none is absent.
func (s *Store) Workspaces(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]string, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT DISTINCT ON (run_id) run_id, object_key
		FROM run_artifacts WHERE account_id = $1 AND run_id = ANY($2) AND kind = 'workspace'
		ORDER BY run_id, state_version DESC, recorded_at DESC, name DESC`, acct, runs)
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' workspaces: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := map[kernel.ULID]string{}
	for rows.Next() {
		var (
			run kernel.ULID
			key string
		)
		if err := rows.Scan(&run, &key); err != nil {
			return nil, fmt.Errorf("runs: read a run's workspace: %w", sql.Unavailable(err))
		}
		out[run] = key
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read the runs' workspaces: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Traces reads the spans recorded for each of acct's runs, by state version;
// a run with none is absent.
func (s *Store) Traces(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]read.Trace, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT a.run_id, t.state, a.object_key
		FROM run_artifacts a JOIN run_state_transitions t ON t.account_id = a.account_id
			AND t.run_id = a.run_id AND t.sequence = a.state_version
		WHERE a.account_id = $1 AND a.run_id = ANY($2) AND a.kind = 'observability'
			AND a.name = 'trace-' || t.state || '.otlp'
		ORDER BY a.run_id, a.state_version`, acct, runs)
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' traces: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	out := map[kernel.ULID][]read.Trace{}
	for rows.Next() {
		var (
			run kernel.ULID
			o   read.Trace
		)
		if err := rows.Scan(&run, &o.State, &o.Key); err != nil {
			return nil, fmt.Errorf("runs: read a run's trace: %w", sql.Unavailable(err))
		}
		out[run] = append(out[run], o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs: read the runs' traces: %w", sql.Unavailable(err))
	}
	return out, nil
}
