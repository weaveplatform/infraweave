package pg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/dependencies"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/policyinput"
)

var (
	_ dependencies.Store        = (*Store)(nil)
	_ policyinput.TriggerChains = (*Store)(nil)
)

// Link records that acct's run waits for each of upstreams in the chain
// workflow; an edge it holds already is kept.
func (s *Store) Link(ctx context.Context, acct kernel.AccountID, run, workflow kernel.ULID, upstreams []kernel.ULID) error {
	ids := make([]kernel.ULID, len(upstreams))
	for i := range ids {
		ids[i] = kernel.NewULID()
	}
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO run_dependencies
		(account_id, id, run_id, depends_on_run_id, workflow_id)
		SELECT $1, u.id, $2, u.up, $3 FROM unnest($4::uuid[], $5::uuid[]) AS u(id, up)
		ON CONFLICT (account_id, run_id, depends_on_run_id) DO NOTHING`,
		acct, run, workflow, ids, upstreams)
	if err != nil {
		return fmt.Errorf("runs: record the upstream runs of run %s: %w", run, sql.Unavailable(err))
	}
	return nil
}

// Upstreams reads the runs each of acct's runs waits for, oldest first.
func (s *Store) Upstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]dependencies.Link, error) {
	return s.links(ctx, acct, runs, "run_id", "depends_on_run_id")
}

// Downstreams reads the runs that wait for each of acct's runs, oldest
// first.
func (s *Store) Downstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]dependencies.Link, error) {
	return s.links(ctx, acct, runs, "depends_on_run_id", "run_id")
}

// links reads the edges whose from column names one of acct's runs, each
// with the run its to column names.
func (s *Store) links(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID, from, to string) (map[kernel.ULID][]dependencies.Link, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT d.`+from+`, d.id, r.id, r.stack_id, r.state,
		r.updated_at, r.outputs_changed
		FROM run_dependencies d JOIN runs r ON r.account_id = d.account_id AND r.id = d.`+to+`
		WHERE d.account_id = $1 AND d.`+from+` = ANY($2)
		ORDER BY d.`+from+`, r.id`, acct, runs)
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' dependencies: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID][]dependencies.Link{}
	var (
		of    kernel.ULID
		l     dependencies.Link
		state string
	)
	_, err = pgx.ForEachRow(rows, []any{&of, &l.ID, &l.Run, &l.Stack, &state, &l.UpdatedAt, &l.Changed}, func() error {
		l.State, l.UpdatedAt = kernel.RunState(state), l.UpdatedAt.UTC()
		out[of] = append(out[of], l)
		l.Changed = nil
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' dependencies: %w", sql.Unavailable(err))
	}
	return out, nil
}

// LastFinished reads acct's stack's latest FINISHED TRACKED run created
// before before: when it was created and its input digests.
func (s *Store) LastFinished(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, before time.Time) (dependencies.Finished, bool, error) {
	var out dependencies.Finished
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT created_at, input_digests FROM runs
		WHERE account_id = $1 AND stack_id = $2 AND type = 'TRACKED' AND state = 'FINISHED'
			AND created_at < $3
		ORDER BY created_at DESC LIMIT 1`, acct, stack, before).Scan(&out.CreatedAt, &out.Digests)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return dependencies.Finished{}, false, nil
	case err != nil:
		return dependencies.Finished{}, false, fmt.Errorf("runs: read the last finished run of stack %s: %w",
			stack, sql.Unavailable(err))
	}
	out.CreatedAt = out.CreatedAt.UTC()
	return out, true, nil
}

// RecordInputs records on acct's run the digests of the inputs its
// handover gave it, replacing those an earlier handover recorded.
func (s *Store) RecordInputs(ctx context.Context, acct kernel.AccountID, run kernel.ULID, digests map[string]string) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE runs SET input_digests = $3
		WHERE account_id = $1 AND id = $2`, acct, run, digests); err != nil {
		return fmt.Errorf("runs: record the inputs of run %s: %w", run, sql.Unavailable(err))
	}
	return nil
}

// TriggerChain reads the upstream runs whose creation created run, its
// direct upstream first, up to policyapi.MaxTriggerDepth. A run's direct
// upstream is the one of its upstream runs with the lowest ID, whose
// stack its dependencies/<stack> triggered_by names; the chain ends at a
// run some other trigger created.
func (s *Store) TriggerChain(ctx context.Context, run lifecycle.Run) ([]policyapi.TriggerFacts, error) {
	out := []policyapi.TriggerFacts{}
	by, id := run.TriggeredBy, run.ID
	for len(out) < policyapi.MaxTriggerDepth {
		slug, ok := strings.CutPrefix(by, dependencies.TriggerPrefix)
		if !ok {
			break
		}
		var up kernel.ULID
		err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT r.id, r.triggered_by FROM run_dependencies d
			JOIN runs r ON r.account_id = d.account_id AND r.id = d.depends_on_run_id
			WHERE d.account_id = $1 AND d.run_id = $2
			ORDER BY d.depends_on_run_id LIMIT 1`, run.Account, id).Scan(&up, &by)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("runs: read the trigger chain of run %s: %w", run.ID, sql.Unavailable(err))
		}
		out = append(out, policyapi.TriggerFacts{Run: up, Stack: slug})
		id = up
	}
	return out, nil
}
