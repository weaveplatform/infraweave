package postgres

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
)

// StreamName is the schedules stream's name in schema_migrations.
const StreamName = "schedules"

// files are the schedules stream's migrations.
//
//go:embed migrations/*.sql
var files embed.FS

// Stream is the schedules domain's migration stream, which internal/app
// registers after vcs'.
func Stream() migrate.Stream {
	sub, _ := fs.Sub(files, "migrations") // a valid path, so never an error
	return migrate.Stream{Name: StreamName, Files: sub}
}

// Held are the schedules columns that hold other domains' rows: a
// schedule's and a drift detection configuration's account and stack.
func Held() []integrity.Held {
	return []integrity.Held{
		{Entity: "account", Table: "scheduled_jobs", Columns: []string{"account_id"}},
		{Entity: "stack", Table: "scheduled_jobs", Columns: []string{"account_id", "stack_id"}},
		{Entity: "account", Table: "drift_detection", Columns: []string{"account_id"}},
		{Entity: "stack", Table: "drift_detection", Columns: []string{"account_id", "stack_id"}},
	}
}

// environment is a scheduled run's runtime variables, sealed to the row.
//
// ref: decision 0013
var environment = crypt.Column{
	Table: "scheduled_jobs",
	Name:  "runtime_environment_sealed",
	Key:   []string{"account_id", "id"},
}

// SealedColumns are the schedules stream's sealed columns.
func SealedColumns() []crypt.Column { return []crypt.Column{environment} }

// Sealer seals a column's values and opens them; crypt.Keyring is one.
type Sealer interface {
	SealColumn(ctx context.Context, c crypt.Column, pk []string, plaintext []byte) ([]byte, error)
	OpenColumn(ctx context.Context, c crypt.Column, pk []string, sealed []byte) (crypt.Value, error)
}

// DB is the pool the store queries, and begins a transaction on for a
// write its caller has not.
type DB interface {
	tx.Querier
	tx.Beginner
}

// Store keeps schedules in PostgreSQL. Every method joins the transaction
// ctx carries.
type Store struct {
	db   DB
	seal Sealer
}

// New returns the store on db, sealing runtime variables under seal.
func New(db DB, seal Sealer) *Store { return &Store{db: db, seal: seal} }

var _ schedule.Store = (*Store)(nil)

// columns are a schedule's columns as scan reads them.
const columns = `account_id, id, stack_id, kind, coalesce(name, ''), coalesce(command, ''),
	cron_schedule, coalesce(timezone, ''), timestamp_schedule, next_fire_at, fired_at,
	should_delete_resources, runtime_config, created_at, updated_at, version`

// scan reads a row of columns, and then into more.
func scan(row pgx.Row, more ...any) (schedule.Schedule, error) {
	var s schedule.Schedule
	var runtime []byte
	err := row.Scan(append([]any{
		&s.Account, &s.ID, &s.Stack, &s.Kind, &s.Name, &s.Command,
		&s.Cron, &s.Timezone, &s.Timestamp, &s.NextFire, &s.FiredAt, &s.DeleteResources, &runtime,
		&s.CreatedAt, &s.UpdatedAt, &s.Version,
	}, more...)...)
	if runtime != nil {
		s.RuntimeConfig = runtime
	}
	return s, err //nolint:wrapcheck // callers name the read
}

// sealed is s's environment sealed to its row, nil when it has none.
func (st *Store) sealed(ctx context.Context, s schedule.Schedule) ([]byte, error) {
	if len(s.Environment) == 0 {
		return nil, nil
	}
	plain, err := json.Marshal(variables(s.Environment))
	if err != nil {
		return nil, fmt.Errorf("schedules: encode the environment of %s: %w", s.ID, err)
	}
	out, err := st.seal.SealColumn(ctx, environment, []string{s.Account.UUID(), s.ID.UUID()}, plain)
	if err != nil {
		return nil, fmt.Errorf("schedules: seal the environment of %s: %w", s.ID, err)
	}
	return out, nil
}

// variable is a runtime variable as the sealed column holds it.
type variable struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func variables(vs []runsapi.Variable) []variable {
	out := make([]variable, len(vs))
	for i, v := range vs {
		out[i] = variable{Key: v.Name, Value: v.Value}
	}
	return out
}

// nullable is s as a column holds it, null when empty.
func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// jsonb is raw as a column holds it, null when nil.
func jsonb(raw json.RawMessage) any {
	if raw == nil {
		return nil
	}
	return string(raw)
}

// Create writes a new schedule.
func (st *Store) Create(ctx context.Context, s schedule.Schedule) error {
	sealed, err := st.sealed(ctx, s)
	if err != nil {
		return err
	}
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `INSERT INTO scheduled_jobs (account_id, id, stack_id,
			kind, name, command, cron_schedule, timezone, timestamp_schedule, next_fire_at,
			should_delete_resources, runtime_config, runtime_environment_sealed, created_at,
			updated_at, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		s.Account, s.ID, s.Stack, s.Kind, nullable(s.Name), nullable(s.Command), s.Cron,
		nullable(s.Timezone), s.Timestamp, s.NextFire, s.DeleteResources, jsonb(s.RuntimeConfig),
		sealed, s.CreatedAt, s.UpdatedAt, s.Version); err != nil {
		return fmt.Errorf("schedules: write schedule %s: %w", s.ID, sql.Unavailable(err))
	}
	return nil
}

// Write replaces the schedule's fields, sets its version and clears its
// fired_at, keeping its sealed environment when keepEnvironment is set.
func (st *Store) Write(ctx context.Context, s schedule.Schedule, keepEnvironment bool) error {
	sealed, err := st.sealed(ctx, s)
	if err != nil {
		return err
	}
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `UPDATE scheduled_jobs SET name = $3, command = $4,
			cron_schedule = $5, timezone = $6, timestamp_schedule = $7, next_fire_at = $8,
			should_delete_resources = $9, runtime_config = $10,
			runtime_environment_sealed = CASE WHEN $11 THEN runtime_environment_sealed ELSE $12 END,
			updated_at = $13, version = $14, fired_at = NULL
		WHERE account_id = $1 AND id = $2`,
		s.Account, s.ID, nullable(s.Name), nullable(s.Command), s.Cron, nullable(s.Timezone),
		s.Timestamp, s.NextFire, s.DeleteResources, jsonb(s.RuntimeConfig), keepEnvironment,
		sealed, s.UpdatedAt, s.Version); err != nil {
		return fmt.Errorf("schedules: write schedule %s: %w", s.ID, sql.Unavailable(err))
	}
	return nil
}

// Get reads acct's schedule id, locked FOR UPDATE when lock is set.
func (st *Store) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock bool) (schedule.Schedule, error) {
	q := `SELECT ` + columns + ` FROM scheduled_jobs WHERE account_id = $1 AND id = $2`
	if lock {
		q += ` FOR UPDATE`
	}
	s, err := scan(tx.Q(ctx, st.db).QueryRow(ctx, q, acct, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return schedule.Schedule{}, schedule.ErrNotFound
	}
	if err != nil {
		return schedule.Schedule{}, fmt.Errorf("schedules: read schedule %s: %w", id, sql.Unavailable(err))
	}
	return s, nil
}

// Delete deletes acct's schedule id.
func (st *Store) Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	if _, err := tx.Q(ctx, st.db).Exec(ctx,
		`DELETE FROM scheduled_jobs WHERE account_id = $1 AND id = $2`, acct, id); err != nil {
		return fmt.Errorf("schedules: delete schedule %s: %w", id, sql.Unavailable(err))
	}
	return nil
}

// ByStacks reads the schedules of each of stacks, keyed by stack ID, by
// creation.
func (st *Store) ByStacks(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]schedule.Schedule, error) {
	rows, err := tx.Q(ctx, st.db).Query(ctx, `SELECT `+columns+` FROM scheduled_jobs
		WHERE account_id = $1 AND stack_id = ANY($2) ORDER BY created_at, id`, acct, stacks)
	if err != nil {
		return nil, fmt.Errorf("schedules: read stacks' schedules: %w", sql.Unavailable(err))
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (schedule.Schedule, error) {
		return scan(r)
	})
	if err != nil {
		return nil, fmt.Errorf("schedules: read stacks' schedules: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID][]schedule.Schedule{}
	for _, s := range all {
		out[s.Stack] = append(out[s.Stack], s)
	}
	return out, nil
}

// DeleteStack deletes stack's schedules.
func (st *Store) DeleteStack(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	if _, err := tx.Q(ctx, st.db).Exec(ctx,
		`DELETE FROM scheduled_jobs WHERE account_id = $1 AND stack_id = $2`, acct, stack); err != nil {
		return fmt.Errorf("schedules: delete stack %s's schedules: %w", stack, sql.Unavailable(err))
	}
	return nil
}

// Purge deletes up to batch of the deleted account acct's schedules, or
// once they are gone up to batch of its drift detection configurations,
// in one statement, and reports whether none of either is left. Each call
// commits on its own unless ctx carries a transaction, so a purge stopped
// between calls keeps what it deleted and resumes from there.
func (st *Store) Purge(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	tag, err := tx.Q(ctx, st.db).Exec(ctx, `DELETE FROM scheduled_jobs WHERE account_id = $1
		AND id IN (SELECT id FROM scheduled_jobs WHERE account_id = $1 LIMIT $2)`, acct, batch)
	if err != nil {
		return false, fmt.Errorf("schedules: purge account %s: %w", acct, sql.Unavailable(err))
	}
	if tag.RowsAffected() > 0 {
		return false, nil
	}
	tag, err = tx.Q(ctx, st.db).Exec(ctx, `DELETE FROM drift_detection WHERE account_id = $1
		AND stack_id IN (SELECT stack_id FROM drift_detection WHERE account_id = $1 LIMIT $2)`,
		acct, batch)
	if err != nil {
		return false, fmt.Errorf("schedules: purge account %s: %w", acct, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 0, nil
}

// Audit records e on its account's trail, in the context's transaction.
func (st *Store) Audit(ctx context.Context, e kernel.AuditEntry) error {
	_, err := audit.Record(ctx, e)
	return err //nolint:wrapcheck // the trail names the write
}

// Due locks up to limit schedules due at now, earliest first, passing
// over rows another transaction holds.
func (st *Store) Due(ctx context.Context, now time.Time, limit int) ([]schedule.Schedule, error) {
	rows, err := tx.Q(ctx, st.db).Query(ctx, `SELECT `+columns+` FROM scheduled_jobs
		WHERE next_fire_at <= $1 ORDER BY next_fire_at, account_id, id LIMIT $2
		FOR UPDATE SKIP LOCKED`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("schedules: read due schedules: %w", sql.Unavailable(err))
	}
	due, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (schedule.Schedule, error) {
		return scan(r)
	})
	if err != nil {
		return nil, fmt.Errorf("schedules: read due schedules: %w", sql.Unavailable(err))
	}
	return due, nil
}

// Advance sets each schedule's next fire time in one statement.
func (st *Store) Advance(ctx context.Context, next []schedule.Next) error {
	accounts := make([]kernel.AccountID, len(next))
	ids := make([]kernel.ULID, len(next))
	ats := make([]*time.Time, len(next))
	for i, n := range next {
		accounts[i], ids[i], ats[i] = n.Account, n.ID, n.At
	}
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `UPDATE scheduled_jobs s SET next_fire_at = n.at
		FROM unnest($1::uuid[], $2::uuid[], $3::timestamptz[]) AS n(account_id, id, at)
		WHERE s.account_id = n.account_id AND s.id = n.id`, accounts, ids, ats); err != nil {
		return fmt.Errorf("schedules: advance schedules: %w", sql.Unavailable(err))
	}
	return nil
}

// Firing reads acct's schedule id locked FOR UPDATE, with its environment
// opened.
func (st *Store) Firing(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (schedule.Schedule, error) {
	var sealed []byte
	s, err := scan(tx.Q(ctx, st.db).QueryRow(ctx, `SELECT `+columns+`, runtime_environment_sealed
		FROM scheduled_jobs WHERE account_id = $1 AND id = $2 FOR UPDATE`, acct, id), &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return schedule.Schedule{}, schedule.ErrNotFound
	}
	if err != nil {
		return schedule.Schedule{}, fmt.Errorf("schedules: read schedule %s: %w", id, sql.Unavailable(err))
	}
	if sealed == nil {
		return s, nil
	}
	plain, err := st.seal.OpenColumn(ctx, environment, []string{acct.UUID(), id.UUID()}, sealed)
	if err != nil {
		return schedule.Schedule{}, fmt.Errorf("schedules: open the environment of %s: %w", id, err)
	}
	var vs []variable
	if err := json.Unmarshal(plain.Reveal(), &vs); err != nil {
		return schedule.Schedule{}, fmt.Errorf("schedules: decode the environment of %s: %w", id, err)
	}
	for _, v := range vs {
		s.Environment = append(s.Environment, runsapi.Variable{Name: v.Key, Value: v.Value})
	}
	return s, nil
}

// Fired records at as the schedule's fired_at and, when next is set,
// moves its next fire time there.
func (st *Store) Fired(ctx context.Context, acct kernel.AccountID, id kernel.ULID, at time.Time, next *time.Time) error {
	if _, err := tx.Q(ctx, st.db).Exec(ctx, `UPDATE scheduled_jobs
		SET fired_at = $3, next_fire_at = coalesce($4, next_fire_at)
		WHERE account_id = $1 AND id = $2`, acct, id, at, next); err != nil {
		return fmt.Errorf("schedules: record schedule %s's fire: %w", id, sql.Unavailable(err))
	}
	return nil
}
