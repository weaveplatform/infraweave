package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
)

var _ schedule.Detections = (*Store)(nil)

// detectionColumns are a drift detection configuration's columns as
// scanDetection reads them.
const detectionColumns = `account_id, stack_id, schedule, timezone, reconcile, ignore_state,
	next_fire_at, fired_at, run_id, created_at, updated_at, version`

// scanDetection reads a row of detectionColumns.
func scanDetection(row pgx.Row) (schedule.Detection, error) {
	var d schedule.Detection
	err := row.Scan(&d.Account, &d.Stack, &d.Cron, &d.Timezone, &d.Reconcile, &d.IgnoreState,
		&d.NextFire, &d.FiredAt, &d.Run, &d.CreatedAt, &d.UpdatedAt, &d.Version)
	return d, err //nolint:wrapcheck // callers name the read
}

// CreateDetection writes a new drift detection configuration;
// schedule.ErrDetectionExists when its stack has one.
func (st *Store) CreateDetection(ctx context.Context, d schedule.Detection) error {
	_, err := tx.Q(ctx, st.db).Exec(ctx, `INSERT INTO drift_detection (account_id, stack_id,
			schedule, timezone, reconcile, ignore_state, next_fire_at, created_at, updated_at, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		d.Account, d.Stack, d.Cron, d.Timezone, d.Reconcile, d.IgnoreState, d.NextFire,
		d.CreatedAt, d.UpdatedAt, d.Version)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return schedule.ErrDetectionExists
	}
	if err != nil {
		return fmt.Errorf("schedules: write the drift detection of %s: %w", d.Stack, sql.Unavailable(err))
	}
	return nil
}

// WriteDetection replaces the configuration's fields, sets its version
// and clears its fired_at.
func (st *Store) WriteDetection(ctx context.Context, d schedule.Detection) error {
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `UPDATE drift_detection SET schedule = $3,
			timezone = $4, reconcile = $5, ignore_state = $6, next_fire_at = $7, updated_at = $8,
			version = $9, fired_at = NULL
		WHERE account_id = $1 AND stack_id = $2`,
		d.Account, d.Stack, d.Cron, d.Timezone, d.Reconcile, d.IgnoreState, d.NextFire,
		d.UpdatedAt, d.Version); err != nil {
		return fmt.Errorf("schedules: write the drift detection of %s: %w", d.Stack, sql.Unavailable(err))
	}
	return nil
}

// GetDetection reads acct's stack's configuration, locked FOR UPDATE when
// lock is set.
func (st *Store) GetDetection(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, lock bool) (schedule.Detection, error) {
	q := `SELECT ` + detectionColumns + ` FROM drift_detection WHERE account_id = $1 AND stack_id = $2`
	if lock {
		q += ` FOR UPDATE`
	}
	d, err := scanDetection(tx.Q(ctx, st.db).QueryRow(ctx, q, acct, stack))
	if errors.Is(err, pgx.ErrNoRows) {
		return schedule.Detection{}, schedule.ErrNotFound
	}
	if err != nil {
		return schedule.Detection{}, fmt.Errorf("schedules: read the drift detection of %s: %w", stack,
			sql.Unavailable(err))
	}
	return d, nil
}

// DeleteDetection deletes acct's stack's configuration.
func (st *Store) DeleteDetection(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	if _, err := tx.Q(ctx, st.db).Exec(ctx,
		`DELETE FROM drift_detection WHERE account_id = $1 AND stack_id = $2`, acct, stack); err != nil {
		return fmt.Errorf("schedules: delete the drift detection of %s: %w", stack, sql.Unavailable(err))
	}
	return nil
}

// DetectionsOf reads the configurations of those of stacks that have
// one, keyed by stack ID.
func (st *Store) DetectionsOf(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]schedule.Detection, error) {
	rows, err := tx.Q(ctx, st.db).Query(ctx, `SELECT `+detectionColumns+` FROM drift_detection
		WHERE account_id = $1 AND stack_id = ANY($2)`, acct, stacks)
	if err != nil {
		return nil, fmt.Errorf("schedules: read stacks' drift detection: %w", sql.Unavailable(err))
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (schedule.Detection, error) {
		return scanDetection(r)
	})
	if err != nil {
		return nil, fmt.Errorf("schedules: read stacks' drift detection: %w", sql.Unavailable(err))
	}
	out := make(map[kernel.ULID]schedule.Detection, len(all))
	for _, d := range all {
		out[d.Stack] = d
	}
	return out, nil
}

// DueDetections locks up to limit configurations due at now, earliest
// first, passing over rows another transaction holds.
func (st *Store) DueDetections(ctx context.Context, now time.Time, limit int) ([]schedule.Detection, error) {
	rows, err := tx.Q(ctx, st.db).Query(ctx, `SELECT `+detectionColumns+` FROM drift_detection
		WHERE next_fire_at <= $1 ORDER BY next_fire_at, account_id, stack_id LIMIT $2
		FOR UPDATE SKIP LOCKED`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("schedules: read due drift detection: %w", sql.Unavailable(err))
	}
	due, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (schedule.Detection, error) {
		return scanDetection(r)
	})
	if err != nil {
		return nil, fmt.Errorf("schedules: read due drift detection: %w", sql.Unavailable(err))
	}
	return due, nil
}

// AdvanceDetections sets each configuration's next fire time in one
// statement; a Next's ID is its stack's.
func (st *Store) AdvanceDetections(ctx context.Context, next []schedule.Next) error {
	accounts := make([]kernel.AccountID, len(next))
	stacks := make([]kernel.ULID, len(next))
	ats := make([]*time.Time, len(next))
	for i, n := range next {
		accounts[i], stacks[i], ats[i] = n.Account, n.ID, n.At
	}
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `UPDATE drift_detection d SET next_fire_at = n.at
		FROM unnest($1::uuid[], $2::uuid[], $3::timestamptz[]) AS n(account_id, stack_id, at)
		WHERE d.account_id = n.account_id AND d.stack_id = n.stack_id`, accounts, stacks, ats); err != nil {
		return fmt.Errorf("schedules: advance drift detection: %w", sql.Unavailable(err))
	}
	return nil
}

// DetectionFired records at as the configuration's fired_at and, when run
// is set, run as its run_id.
func (st *Store) DetectionFired(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, at time.Time, run *kernel.ULID) error {
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `UPDATE drift_detection
		SET fired_at = $3, run_id = coalesce($4, run_id)
		WHERE account_id = $1 AND stack_id = $2`, acct, stack, at, run); err != nil {
		return fmt.Errorf("schedules: record the drift detection fire of %s: %w", stack, sql.Unavailable(err))
	}
	return nil
}

// DetectionRun records run as the configuration's run_id.
func (st *Store) DetectionRun(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID) error {
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `UPDATE drift_detection SET run_id = $3
		WHERE account_id = $1 AND stack_id = $2`, acct, stack, run); err != nil {
		return fmt.Errorf("schedules: record the drift reconciliation of %s: %w", stack, sql.Unavailable(err))
	}
	return nil
}
