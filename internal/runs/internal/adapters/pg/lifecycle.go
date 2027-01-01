package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/schedule"
)

var (
	_ lifecycle.Store = (*Store)(nil)
	_ schedule.Store  = (*Store)(nil)
)

// runColumns are the columns scanRun reads, in its order.
const runColumns = `account_id, id, stack_id, type, state, state_version, state_changed_at,
	commit, triggered_by, priority, drift_detection, runtime_config,
	coalesce(force_apply_mode, ''), coalesce(local_workspace, ''), worker_pool_id, worker_id,
	created_at, updated_at, delta, command, skip_initialization, replan_targets,
	stop_requested_at, coalesce(stop_requested_by, ''), coalesce(stop_note, ''), stop_delivered_at,
	kill_requested_at, coalesce(kill_requested_by, ''), coalesce(kill_note, ''), kill_delivered_at,
	logs_deleted_at, resolved_config, organization_id, public_worker_pool_id,
	workflow_id, module, title, coalesce(failed_in, ''), destroy_skipped, expect_failure, deletes_stack, commits,
	coalesce(traceparent, ''), coalesce(tracestate, '')`

// insertColumns are runColumns as an INSERT names them, with the
// priority_tier the claim orders by and without the delta, which a plan
// sets.
const insertColumns = `account_id, id, stack_id, type, state, state_version, state_changed_at,
	commit, triggered_by, priority, drift_detection, runtime_config, force_apply_mode,
	local_workspace, worker_pool_id, worker_id, created_at, updated_at, priority_tier, command,
	skip_initialization, resolved_config, organization_id, public_worker_pool_id, workflow_id,
	module_id, module, title, expect_failure, deletes_stack, commits, traceparent, tracestate`

// scanRun reads one row of runColumns.
func scanRun(row pgx.Row) (lifecycle.Run, error) {
	var (
		r                              lifecycle.Run
		typ, state, priority, failedIn string
		commit, d, module              []byte
		command                        *string
		skipInit                       bool
		stop, kill                     signalRow
	)
	err := row.Scan(&r.Account, &r.ID, &r.Stack, &typ, &state, &r.Version, &r.StateChangedAt,
		&commit, &r.TriggeredBy, &priority, &r.DriftDetection, &r.RuntimeConfig, &r.ForceApply,
		&r.LocalWorkspace, &r.WorkerPool, &r.Worker, &r.CreatedAt, &r.UpdatedAt, &d, &command,
		&skipInit, &r.ReplanTargets,
		&stop.at, &stop.by, &stop.note, &stop.delivered,
		&kill.at, &kill.by, &kill.note, &kill.delivered, &r.LogsDeletedAt, &r.ResolvedConfig,
		&r.Organization, &r.PublicWorkerPool, &r.Workflow, &module, &r.Title, &failedIn, &r.DestroySkipped, &r.ExpectFailure,
		&r.DeletesStack, &r.Commits, &r.TraceParent, &r.TraceState)
	if err != nil {
		return lifecycle.Run{}, err //nolint:wrapcheck // the caller names the read
	}
	if command != nil {
		r.Task = &kernel.Task{Command: *command, SkipInitialization: skipInit}
	}
	r.Stop, r.Kill = stop.signal(), kill.signal()
	if err := json.Unmarshal(commit, &r.Commit); err != nil {
		return lifecycle.Run{}, fmt.Errorf("runs: decode the commit of run %s: %w", r.ID, err)
	}
	if r.Delta, err = deltaOf(d); err != nil {
		return lifecycle.Run{}, fmt.Errorf("runs: decode the delta of run %s: %w", r.ID, err)
	}
	if module != nil {
		r.Module = new(runsapi.Module)
		if err := json.Unmarshal(module, r.Module); err != nil {
			return lifecycle.Run{}, fmt.Errorf("runs: decode the module of run %s: %w", r.ID, err)
		}
	}
	r.Type, r.State, r.Priority = kernel.RunType(typ), kernel.RunState(state),
		kernel.RunPriority(priority)
	r.FailedIn = kernel.RunState(failedIn)
	r.StateChangedAt, r.CreatedAt, r.UpdatedAt = r.StateChangedAt.UTC(), r.CreatedAt.UTC(),
		r.UpdatedAt.UTC()
	if r.LogsDeletedAt != nil {
		at := r.LogsDeletedAt.UTC()
		r.LogsDeletedAt = &at
	}
	return r, nil
}

// signalRow is a run's stop_* or kill_* columns.
type signalRow struct {
	at, delivered *time.Time
	by, note      string
}

// signal is the request c records, nil when none was made.
func (c signalRow) signal() *lifecycle.Signal {
	if c.at == nil {
		return nil
	}
	sig := &lifecycle.Signal{At: c.at.UTC(), By: c.by, Note: c.note}
	if c.delivered != nil {
		at := c.delivered.UTC()
		sig.DeliveredAt = &at
	}
	return sig
}

// Lock reads acct's run id and locks its row FOR UPDATE.
func (s *Store) Lock(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (lifecycle.Run, error) {
	r, err := scanRun(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+runColumns+` FROM runs
		WHERE account_id = $1 AND id = $2 FOR UPDATE`, acct, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return lifecycle.Run{}, fmt.Errorf("%w: %s", lifecycle.ErrNotFound, id)
	case err != nil:
		return lifecycle.Run{}, fmt.Errorf("runs: lock run %s: %w", id, sql.Unavailable(err))
	}
	return r, nil
}

// Move writes run's new state, state_version and state_changed_at from
// step, and step's FailedIn unless an earlier phase failed first, keeps
// a destroy step skips, and appends step to its transitions.
func (s *Store) Move(ctx context.Context, run lifecycle.Run, step lifecycle.Step) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE runs
		SET state = $3, state_version = $4, state_changed_at = $5, updated_at = $5,
			failed_in = coalesce(failed_in, nullif($6, '')), destroy_skipped = destroy_skipped OR $7
		WHERE account_id = $1 AND id = $2`,
		run.Account, run.ID, string(step.State), step.Sequence, step.At, string(step.FailedIn),
		step.DestroySkipped)
	if err != nil {
		return fmt.Errorf("runs: move run %s: %w", run.ID, sql.Unavailable(err))
	}
	return s.step(ctx, run, step)
}

// Insert writes run and its first transition, step.
func (s *Store) Insert(ctx context.Context, run lifecycle.Run, step lifecycle.Step) error {
	commit, err := json.Marshal(run.Commit)
	if err != nil {
		return fmt.Errorf("runs: encode the commit of run %s: %w", run.ID, err)
	}
	var (
		command  *string
		skipInit bool
	)
	if run.Task != nil {
		command, skipInit = &run.Task.Command, run.Task.SkipInitialization
	}
	var (
		moduleID kernel.ULID
		module   []byte
	)
	if run.Module != nil {
		if module, err = json.Marshal(run.Module); err != nil {
			return fmt.Errorf("runs: encode the module of run %s: %w", run.ID, err)
		}
		moduleID = run.Module.ID
	}
	parent, state := observe.TraceContext(ctx)
	_, err = tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO runs (`+insertColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, nullif($13, ''),
			nullif($14, ''), $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31,
			nullif($32, ''), nullif($33, ''))`,
		run.Account, run.ID, run.Stack, string(run.Type), string(run.State), run.Version,
		run.StateChangedAt, commit, run.TriggeredBy, string(run.Priority), run.DriftDetection,
		[]byte(run.RuntimeConfig), run.ForceApply, run.LocalWorkspace, run.WorkerPool, run.Worker,
		run.CreatedAt, run.UpdatedAt, kernel.RunTier(run.Priority, run.Type, run.DriftDetection),
		command, skipInit, run.ResolvedConfig, run.Organization, run.PublicWorkerPool, run.Workflow,
		moduleID, module, run.Title, run.ExpectFailure, run.DeletesStack, run.Commits,
		parent, state)
	if err != nil {
		return fmt.Errorf("runs: insert run %s: %w", run.ID, sql.Unavailable(err))
	}
	return s.step(ctx, run, step)
}

// step appends step to run's transitions.
func (s *Store) step(ctx context.Context, run lifecycle.Run, step lifecycle.Step) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO run_state_transitions
		(account_id, run_id, sequence, state, timestamp, until, username, note, terminal)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		run.Account, run.ID, step.Sequence, string(step.State), step.At, step.Until,
		step.Username, step.Note, step.State.Terminal())
	if err != nil {
		return fmt.Errorf("runs: record the transition of run %s to %s: %w",
			run.ID, step.State, sql.Unavailable(err))
	}
	return nil
}

// Active reads acct's oldest run of stack of type typ on commit hash and
// local workspace workspace, none when empty, that has not ended.
func (s *Store) Active(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, typ kernel.RunType, hash, workspace string) (lifecycle.Run, bool, error) {
	r, err := scanRun(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+runColumns+` FROM runs
		WHERE account_id = $1 AND stack_id = $2 AND type = $3 AND commit->>'hash' = $4
			AND state <> ALL($5) AND local_workspace IS NOT DISTINCT FROM nullif($6, '')
			AND env_overrides_sealed IS NULL
		ORDER BY id LIMIT 1`, acct, stack, string(typ), hash, terminalStates(), workspace))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return lifecycle.Run{}, false, nil
	case err != nil:
		return lifecycle.Run{}, false, fmt.Errorf("runs: read the active %s runs of stack %s: %w",
			typ, stack, sql.Unavailable(err))
	}
	return r, true, nil
}

// Track makes run its stack's tracked run, and, when it is a TRACKED run
// entering APPLYING, the stack's last to apply.
func (s *Store) Track(ctx context.Context, run lifecycle.Run) error {
	var applied *time.Time
	if run.Type == kernel.RunTypeTracked && run.State == kernel.RunStateApplying {
		applied = &run.StateChangedAt
	}
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO stack_run_state AS s
		(account_id, stack_id, tracked_run_id, last_apply_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (account_id, stack_id) DO UPDATE SET tracked_run_id = excluded.tracked_run_id,
			last_apply_at = coalesce(excluded.last_apply_at, s.last_apply_at)`,
		run.Account, run.Stack, run.ID, applied)
	if err != nil {
		return fmt.Errorf("runs: track run %s: %w", run.ID, sql.Unavailable(err))
	}
	return nil
}

// Unlock deletes the stack or module run lock run holds, and reports
// whether it held its stack's.
func (s *Store) Unlock(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `WITH module AS (
			DELETE FROM module_run_locks WHERE account_id = $1 AND run_id = $2)
		DELETE FROM stack_run_locks WHERE account_id = $1 AND run_id = $2`, acct, run)
	if err != nil {
		return false, fmt.Errorf(
			"runs: release the run lock of run %s: %w",
			run,
			sql.Unavailable(err),
		)
	}
	return tag.RowsAffected() > 0, nil
}

// Projection reads stack's state, the last state of its tracked run that
// is one of states, NONE without one, and whether a run holds its run
// lock.
func (s *Store) Projection(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, states []kernel.StackState) (kernel.StackState, bool, error) {
	names := make([]string, len(states))
	for i, st := range states {
		names[i] = string(st)
	}
	var (
		state   string
		blocked bool
	)
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT
		coalesce((SELECT t.state FROM stack_run_state r
			JOIN run_state_transitions t
				ON t.account_id = r.account_id AND t.run_id = r.tracked_run_id
			WHERE r.account_id = $1 AND r.stack_id = $2 AND t.state = ANY($3)
			ORDER BY t.sequence DESC LIMIT 1), $4),
		EXISTS (SELECT 1 FROM stack_run_locks WHERE account_id = $1 AND stack_id = $2)`,
		acct, stack, names, string(kernel.StackStateNone)).Scan(&state, &blocked)
	if err != nil {
		return "", false, fmt.Errorf("runs: read the run state of stack %s: %w",
			stack, sql.Unavailable(err))
	}
	return kernel.StackState(state), blocked, nil
}

// Queued reads acct's stack's QUEUED runs, oldest first.
func (s *Store) Queued(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]lifecycle.Run, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+runColumns+` FROM runs
		WHERE account_id = $1 AND stack_id = $2 AND state = $3 ORDER BY id`,
		acct, stack, string(kernel.RunStateQueued))
	if err != nil {
		return nil, fmt.Errorf(
			"runs: read the queued runs of stack %s: %w",
			stack,
			sql.Unavailable(err),
		)
	}
	defer rows.Close()
	var out []lifecycle.Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf(
				"runs: read a queued run of stack %s: %w",
				stack,
				sql.Unavailable(err),
			)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf(
			"runs: read the queued runs of stack %s: %w",
			stack,
			sql.Unavailable(err),
		)
	}
	return out, nil
}

// TakeLock makes run hold its stack's run lock when no run holds it, and
// reports whether it does.
func (s *Store) TakeLock(ctx context.Context, run lifecycle.Run) (bool, error) {
	tag, err := tx.Q(ctx, s.db).
		Exec(ctx, `INSERT INTO stack_run_locks (account_id, stack_id, run_id)
		VALUES ($1, $2, $3) ON CONFLICT (account_id, stack_id) DO NOTHING`,
			run.Account, run.Stack, run.ID)
	if err != nil {
		return false, fmt.Errorf("runs: lock stack %s for run %s: %w", run.Stack, run.ID,
			sql.Unavailable(err))
	}
	return tag.RowsAffected() == 1, nil
}
