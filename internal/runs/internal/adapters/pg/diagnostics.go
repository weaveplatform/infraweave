package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/diagnostics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

var _ diagnostics.Store = (*Store)(nil)

// Diagnoses reads how those of acct's runs that were measured went.
func (s *Store) Diagnoses(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]read.Diagnosis, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT run_id, figures IS NOT NULL, coalesce(category, ''), coalesce(findings, '[]')
		FROM run_measurements WHERE account_id = $1 AND run_id = ANY($2)`, acct, runs)
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' diagnoses: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID]read.Diagnosis{}
	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			run kernel.ULID
			d   read.Diagnosis
		)
		err := r.Scan(&run, &d.Measured, &d.Category, &d.Findings)
		out[run] = d
		return struct{}{}, err //nolint:wrapcheck // the read names itself
	})
	if err != nil {
		return nil, fmt.Errorf("runs: read the runs' diagnoses: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Measured reads the figures of acct's run; nil when it has none.
func (s *Store) Measured(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (*diagnostics.Figures, error) {
	return s.figures(ctx, run, `SELECT figures FROM run_measurements
		WHERE account_id = $1 AND run_id = $2 AND figures IS NOT NULL`, acct, run)
}

// LastMeasured reads the figures of the newest measured tracked run of run's
// stack created before it; nil when there is none.
func (s *Store) LastMeasured(ctx context.Context, run lifecycle.Run) (*diagnostics.Figures, error) {
	return s.figures(ctx, run.ID, `SELECT m.figures FROM runs r
		JOIN run_measurements m ON m.account_id = r.account_id AND m.run_id = r.id
		WHERE r.account_id = $1 AND r.stack_id = $2 AND r.type = 'TRACKED' AND r.id < $3 AND m.figures IS NOT NULL
		ORDER BY r.id DESC LIMIT 1`, run.Account, run.Stack, run.ID)
}

func (s *Store) figures(ctx context.Context, run kernel.ULID, query string, args ...any) (*diagnostics.Figures, error) {
	var out diagnostics.Figures
	err := tx.Q(ctx, s.db).QueryRow(ctx, query, args...).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // the run has no figures
	}
	if err != nil {
		return nil, fmt.Errorf("runs: read figures for run %s: %w", run, sql.Unavailable(err))
	}
	return &out, nil
}

// Compare counts the finished tracked runs of run's stack created in the
// days before it that measured an apply, and reads the 95th percentile of
// each duration at least diagnostics.RequiredRuns of them have.
func (s *Store) Compare(ctx context.Context, run lifecycle.Run, days int) (diagnostics.Comparison, error) {
	out := diagnostics.Comparison{Days: days, P95: map[string]float64{}}
	err := tx.Q(ctx, s.db).QueryRow(ctx, `WITH compared AS (
			SELECT m.durations FROM runs r
			JOIN run_measurements m ON m.account_id = r.account_id AND m.run_id = r.id
			WHERE r.account_id = $1 AND r.stack_id = $2 AND r.id <> $3
				AND r.created_at >= $4 AND r.created_at < $5
				AND r.type = 'TRACKED' AND r.state = 'FINISHED' AND m.durations ? $6
		), percentiles AS (
			SELECT d.key, percentile_cont(0.95) WITHIN GROUP (ORDER BY d.value::float8) AS p95
			FROM compared CROSS JOIN LATERAL jsonb_each_text(compared.durations) d
			GROUP BY d.key HAVING count(*) >= $7
		)
		SELECT (SELECT count(*) FROM compared), coalesce((SELECT jsonb_object_agg(key, p95) FROM percentiles), '{}')`,
		run.Account, run.Stack, run.ID, diagnostics.Since(run.CreatedAt, days), run.CreatedAt, diagnostics.AppliedKey, diagnostics.RequiredRuns).
		Scan(&out.Runs, &out.P95)
	if err != nil {
		return diagnostics.Comparison{}, fmt.Errorf("runs: compare run %s: %w", run.ID, sql.Unavailable(err))
	}
	return out, nil
}

// RecordMeasured keeps r as run's, in place of any kept before. It keeps
// nothing of a run that is gone or whose logs were deleted; the lock on the
// run's row orders it with a deletion under way.
func (s *Store) RecordMeasured(ctx context.Context, run lifecycle.Run, r diagnostics.Record) error {
	var (
		figures, findings, durations []byte
		category                     *string
	)
	if r.Figures != nil {
		// Structs of strings and finite numbers always encode.
		figures, _ = json.Marshal(r.Figures)
		findings, _ = json.Marshal(r.Diagnosis.Findings)
		durations, _ = json.Marshal(r.Figures.Durations())
		text := string(r.Diagnosis.Category)
		category = &text
	}
	_, err := tx.Q(ctx, s.db).Exec(ctx, `WITH run AS (
			SELECT account_id, id FROM runs WHERE account_id = $1 AND id = $2 AND logs_deleted_at IS NULL FOR SHARE
		)
		INSERT INTO run_measurements (account_id, run_id, figures, category, findings, durations)
		SELECT account_id, id, $3::jsonb, $4, $5::jsonb, $6::jsonb FROM run
		ON CONFLICT (account_id, run_id) DO UPDATE SET figures = EXCLUDED.figures, category = EXCLUDED.category,
			findings = EXCLUDED.findings, durations = EXCLUDED.durations, measured_at = now()`,
		run.Account, run.ID, figures, category, findings, durations)
	if err != nil {
		return fmt.Errorf("runs: record run %s's figures: %w", run.ID, sql.Unavailable(err))
	}
	return nil
}
