package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/pool"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/worker"
)

// PoolByID share-locks the pool generation through its caller's registration
// transaction, serializing certificate reset with nonce/worker/token issuance.
func (s *Store) PoolByID(ctx context.Context, id kernel.ULID) (pool.Pool, error) {
	p, err := scan(tx.Q(ctx, s.db).QueryRow(ctx,
		`SELECT `+columns+` FROM worker_pools p WHERE p.id = $1 FOR SHARE`, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		public, err := s.Public(ctx, false)
		if err != nil {
			return pool.Pool{}, err
		}
		if public.ID != id {
			return pool.Pool{}, fmt.Errorf("%w: %s", pool.ErrNotFound, id)
		}
		return public, nil
	case err != nil:
		return p, fmt.Errorf("workers: read worker pool %s: %w", id, sql.Unavailable(err))
	}
	return p, nil
}

// CA reads the pool CA's certificate, nil while there is none.
func (s *Store) CA(ctx context.Context) ([]byte, error) {
	var cert []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx,
		`SELECT certificate FROM worker_pool_ca WHERE id = 1`).Scan(&cert)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("workers: read the pool CA: %w", sql.Unavailable(err))
	}
	return cert, nil
}

// Nonce records the pool's jti until expires, after dropping the pool's
// expired ones, so a jti seen again once it expired is fresh again.
func (s *Store) Nonce(ctx context.Context, acct kernel.AccountID, pool kernel.ULID, jti string, expires time.Time) (bool, error) {
	q := tx.Q(ctx, s.db)
	var account any = acct
	if acct.IsZero() {
		account = nil
	}
	if _, err := q.Exec(ctx, `DELETE FROM worker_nonces
		WHERE account_id IS NOT DISTINCT FROM $1::uuid AND pool_id = $2 AND expires_at < now()`, account, pool); err != nil {
		return false, fmt.Errorf("workers: expire pool %s's nonces: %w", pool, sql.Unavailable(err))
	}
	tag, err := q.Exec(ctx, `INSERT INTO worker_nonces (account_id, pool_id, jti, expires_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, account, pool, jti, expires)
	if err != nil {
		return false, fmt.Errorf("workers: record pool %s's nonce: %w", pool, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 1, nil
}

// Count counts the registered workers of org and of acct.
func (s *Store) Count(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID) (featuresapi.Usage, error) {
	var u featuresapi.Usage
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE account_id = $2)
		FROM workers WHERE organization_id = $1`, org, acct).Scan(&u.Organization, &u.Account)
	if err != nil {
		return u, fmt.Errorf("workers: count organization %s's workers: %w", org,
			sql.Unavailable(err))
	}
	return u, nil
}

// workerColumns are a worker's columns as scanWorker reads them, over
// workers w.
const workerColumns = `w.account_id, w.organization_id, w.id, w.pool_id, w.serial, w.version,
	w.os, w.arch, w.metadata, w.busy, w.drained, w.cycle, w.offline, w.last_seen_at,
	w.available_at, w.created_at, w.slot, w.polls, w.cpu_utilization, w.memory_used_bytes,
	w.memory_total_bytes, w.disk_used_bytes, w.disk_total_bytes, w.resources_at`

// scanWorker reads workerColumns, then into extra.
func scanWorker(row pgx.Row, extra ...any) (worker.Worker, error) {
	var w worker.Worker
	var account *kernel.AccountID
	var organization *kernel.OrganizationID
	var cpu *float64
	var memoryUsed, memoryTotal, diskUsed, diskTotal *int64
	var at *time.Time
	err := row.Scan(append([]any{
		&account, &organization, &w.ID, &w.Pool, &w.Serial, &w.Version, &w.OS, &w.Arch,
		&w.Metadata, &w.Busy, &w.Drained, &w.Cycle, &w.Offline, &w.LastSeenAt, &w.AvailableAt,
		&w.CreatedAt, &w.Slot, &w.Polls, &cpu, &memoryUsed, &memoryTotal, &diskUsed, &diskTotal, &at,
	}, extra...)...)
	// The table holds all of them or none.
	if at != nil {
		w.Resources = &worker.Resources{
			CPUUtilization: *cpu, MemoryUsed: *memoryUsed, MemoryTotal: *memoryTotal,
			DiskUsed: *diskUsed, DiskTotal: *diskTotal, At: *at,
		}
	}
	if account != nil {
		w.Account = *account
	}
	if organization != nil {
		w.Organization = *organization
	}
	w.Public = account == nil
	return w, err //nolint:wrapcheck // callers name the read
}

// workerError names a failed read or write of the worker id.
func workerError(id kernel.ULID, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %s", worker.ErrNotFound, id)
	}
	return fmt.Errorf("workers: worker %s: %w", id, sql.Unavailable(err))
}

// Worker reads the worker id with its pool's current serial. A locked read
// acquires the pool share lock before the worker update lock, matching resume
// and reset ordering; a long poll must finish the transaction before waiting.
func (s *Store) Worker(ctx context.Context, id kernel.ULID, lock bool) (worker.Worker, int64, error) {
	query := `SELECT ` + workerColumns + `, p.serial FROM workers w
		JOIN (SELECT id,serial FROM worker_pools UNION ALL SELECT id,serial FROM worker_public_pool) p ON p.id = w.pool_id
		WHERE w.id = $1`
	if lock {
		query = `WITH held_private AS MATERIALIZED (
			SELECT p.account_id, p.id, p.serial FROM worker_pools p
			JOIN workers registered ON p.account_id = registered.account_id AND p.id = registered.pool_id
			WHERE registered.id = $1 FOR SHARE OF p),
			held_public AS MATERIALIZED (
			SELECT NULL::uuid AS account_id, p.id, p.serial FROM worker_public_pool p
			JOIN workers registered ON registered.account_id IS NULL AND p.id = registered.pool_id
			WHERE registered.id = $1 FOR SHARE OF p),
			held_pool AS MATERIALIZED (SELECT * FROM held_private UNION ALL SELECT * FROM held_public)
			SELECT ` + workerColumns + `, p.serial FROM workers w
			JOIN held_pool p ON p.account_id IS NOT DISTINCT FROM w.account_id AND p.id = w.pool_id
			WHERE w.id = $1 FOR UPDATE OF w`
	}
	var serial int64
	w, err := scanWorker(tx.Q(ctx, s.db).QueryRow(ctx, query, id), &serial)
	if err != nil {
		return w, 0, workerError(id, err)
	}
	return w, serial, nil
}

// metadata is m as the metadata column holds it.
func metadata(m map[string]string) ([]byte, error) {
	if m == nil {
		m = map[string]string{}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("workers: metadata: %w", err)
	}
	return b, nil
}

// CreateWorker writes a new worker.
func (s *Store) CreateWorker(ctx context.Context, w worker.Worker) error {
	md, err := metadata(w.Metadata)
	if err != nil {
		return err
	}
	var account, organization any = w.Account, w.Organization
	if w.Public {
		account, organization = nil, nil
	}
	_, err = tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO workers (account_id, organization_id, id,
			pool_id, serial, version, os, arch, metadata, busy, drained, cycle, last_seen_at,
			available_at, created_at, slot)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		account, organization, w.ID, w.Pool, w.Serial, w.Version, w.OS, w.Arch, md, w.Busy,
		w.Drained, w.Cycle, w.LastSeenAt, w.AvailableAt, w.CreatedAt, w.Slot)
	if err != nil {
		return workerError(w.ID, err)
	}
	return nil
}

// Resume rewrites w's registration and marks it seen, and no longer
// offline.
func (s *Store) Resume(ctx context.Context, w worker.Worker) error {
	md, err := metadata(w.Metadata)
	if err != nil {
		return err
	}
	var account any = w.Account
	if w.Public {
		account = nil
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE workers SET serial = $3, version = $4,
			os = $5, arch = $6, metadata = $7, last_seen_at = $8, offline = false
		WHERE account_id IS NOT DISTINCT FROM $1::uuid AND id = $2`,
		account, w.ID, w.Serial, w.Version, w.OS, w.Arch, md, w.LastSeenAt)
	if err == nil && tag.RowsAffected() == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return workerError(w.ID, err)
	}
	return nil
}

// Seen validates the bearer, registration and current pool serials under a
// pool share lock before changing any liveness field.
// available_at is set when the worker becomes idle and cleared while it
// is busy.
func (s *Store) Seen(ctx context.Context, id kernel.ULID, serial int64, beat worker.Heartbeat, now time.Time) (worker.Worker, int64, error) {
	var current int64
	var cpu, memoryUsed, memoryTotal, diskUsed, diskTotal, at any
	if r := beat.Resources; r != nil {
		cpu, memoryUsed, memoryTotal, diskUsed, diskTotal, at = r.CPUUtilization, r.MemoryUsed, r.MemoryTotal, r.DiskUsed, r.DiskTotal, now
	}
	w, err := scanWorker(tx.Q(ctx, s.db).QueryRow(ctx, `WITH held_private AS MATERIALIZED (
			SELECT p.account_id, p.id, p.serial FROM worker_pools p
			JOIN workers registered ON p.account_id = registered.account_id AND p.id = registered.pool_id
			WHERE registered.id = $1 AND p.serial = $4 FOR SHARE OF p),
			held_public AS MATERIALIZED (
			SELECT NULL::uuid AS account_id, p.id, p.serial FROM worker_public_pool p
			JOIN workers registered ON registered.account_id IS NULL AND p.id = registered.pool_id
			WHERE registered.id = $1 AND p.serial = $4 FOR SHARE OF p),
			held_pool AS MATERIALIZED (SELECT * FROM held_private UNION ALL SELECT * FROM held_public)
		UPDATE workers w SET last_seen_at = $2,
			busy = $3, offline = false, polls = w.polls + 1,
			version = COALESCE(NULLIF($5, ''), w.version),
			cpu_utilization = COALESCE($6, w.cpu_utilization),
			memory_used_bytes = COALESCE($7, w.memory_used_bytes),
			memory_total_bytes = COALESCE($8, w.memory_total_bytes),
			disk_used_bytes = COALESCE($9, w.disk_used_bytes),
			disk_total_bytes = COALESCE($10, w.disk_total_bytes),
			resources_at = COALESCE($11, w.resources_at),
			available_at = CASE WHEN $3 THEN NULL
				WHEN w.busy OR w.available_at IS NULL THEN $2 ELSE w.available_at END
		FROM held_pool p
		WHERE w.id = $1 AND p.account_id IS NOT DISTINCT FROM w.account_id AND p.id = w.pool_id
			AND w.serial = $4 AND w.serial = p.serial AND $4 > 0
		RETURNING `+workerColumns+`, p.serial`, id, now, beat.Busy, serial, beat.Version,
		cpu, memoryUsed, memoryTotal, diskUsed, diskTotal, at), &current)
	if err != nil {
		return w, 0, workerError(id, err)
	}
	return w, current, nil
}

// Claimed marks the worker id busy and clears its available_at.
func (s *Store) Claimed(ctx context.Context, id kernel.ULID) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE workers SET busy = true, available_at = NULL
		WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("workers: mark worker %s busy: %w", id, sql.Unavailable(err))
	}
	return nil
}

// Remove deletes the worker id.
func (s *Store) Remove(ctx context.Context, id kernel.ULID) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM workers WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return workerError(id, err)
	}
	return nil
}

// MarkOffline marks up to limit workers last seen before before offline,
// skipping workers another transaction locks, and answers them.
func (s *Store) MarkOffline(ctx context.Context, before time.Time, limit int) ([]worker.Worker, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `UPDATE workers w SET offline = true
		WHERE w.id IN (SELECT id FROM workers WHERE last_seen_at < $1 AND NOT offline
			ORDER BY last_seen_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
		RETURNING `+workerColumns, before, limit)
	if err != nil {
		return nil, fmt.Errorf("workers: mark the offline workers: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (worker.Worker, error) { return scanWorker(r) })
	if err != nil {
		return nil, fmt.Errorf("workers: mark the offline workers: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Lost deletes the worker longest unseen of those last seen before
// before, skipping workers another transaction locks, and answers it;
// false when none is left.
func (s *Store) Lost(ctx context.Context, before time.Time) (worker.Worker, bool, error) {
	w, err := scanWorker(tx.Q(ctx, s.db).QueryRow(ctx, `DELETE FROM workers w WHERE w.id = (
			SELECT id FROM workers WHERE last_seen_at < $1
			ORDER BY last_seen_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+workerColumns, before))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return worker.Worker{}, false, nil
	case err != nil:
		return worker.Worker{}, false, fmt.Errorf("workers: delete a lost worker: %w", sql.Unavailable(err))
	}
	return w, true, nil
}

// wake notifies every replica's held polls of pool, on commit when ctx
// carries a transaction.
func (s *Store) wake(ctx context.Context, pool kernel.ULID) error {
	if err := notify.Notify(ctx, tx.Q(ctx, s.db), notify.Runs, pool.String()); err != nil {
		return fmt.Errorf("workers: wake pool %s's polls: %w", pool, sql.Unavailable(err))
	}
	return nil
}

// Drain sets the drain flag of acct's worker id of pool, wakes the pool's
// held polls, and answers whether the flag was another.
func (s *Store) Drain(ctx context.Context, acct kernel.AccountID, pool, id kernel.ULID, drain bool) (worker.Worker, bool, error) {
	var changed bool
	w, err := scanWorker(tx.Q(ctx, s.db).QueryRow(ctx, `UPDATE workers w SET drained = $4
		FROM (SELECT id, drained FROM workers WHERE account_id = $1 AND pool_id = $2 AND id = $3 FOR UPDATE) before
		WHERE w.id = before.id
		RETURNING `+workerColumns+`, before.drained <> w.drained`, acct, pool, id, drain), &changed)
	if err != nil {
		return w, false, workerError(id, err)
	}
	return w, changed, s.wake(ctx, pool)
}

// Cycle marks every worker of acct's pool to cycle and wakes the pool's
// held polls.
func (s *Store) Cycle(ctx context.Context, acct kernel.AccountID, pool kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE workers SET cycle = true
		WHERE account_id = $1 AND pool_id = $2`, acct, pool); err != nil {
		return fmt.Errorf("workers: cycle pool %s: %w", pool, sql.Unavailable(err))
	}
	return s.wake(ctx, pool)
}

// OfPools reads the workers of acct's pools, by pool, oldest first.
func (s *Store) OfPools(ctx context.Context, acct kernel.AccountID, pools []kernel.ULID) (map[kernel.ULID][]worker.Worker, error) {
	out := map[kernel.ULID][]worker.Worker{}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+workerColumns+` FROM workers w
		WHERE w.account_id = $1 AND w.pool_id = ANY($2) ORDER BY w.created_at, w.id`, acct, pools)
	if err != nil {
		return nil, fmt.Errorf("workers: read pools' workers: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	for rows.Next() {
		w, err := scanWorker(rows)
		if err != nil {
			return nil, fmt.Errorf("workers: read pools' workers: %w", sql.Unavailable(err))
		}
		out[w.Pool] = append(out[w.Pool], w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workers: read pools' workers: %w", sql.Unavailable(err))
	}
	return out, nil
}

// workerStatus is worker.Status in SQL over workers w.
const workerStatus = `CASE WHEN w.offline THEN 'OFFLINE' WHEN w.drained THEN 'DRAINED'
	WHEN w.busy THEN 'BUSY' ELSE 'IDLE' END`

// versionStatus is worker.Release's Status in SQL over workers w, for a
// server of release r.
func versionStatus(r worker.Release) string {
	if !r.Known {
		return `'` + string(worker.VersionCurrent) + `'::text`
	}
	const release = `'^v?([0-9]{1,9})[.]([0-9]{1,9})([.]|$)'`
	part := func(n int) string { return fmt.Sprintf(`(regexp_match(w.version, %s))[%d]::int`, release, n) }
	return fmt.Sprintf(`CASE WHEN w.version !~ %[1]s THEN '%[2]s'
		WHEN (%[3]s, %[4]s) >= (%[5]d, %[6]d) THEN '%[7]s'
		WHEN (%[3]s, %[4]s) = (%[5]d, %[6]d - 1) THEN '%[8]s' ELSE '%[2]s' END`,
		release, worker.VersionUnsupported, part(1), part(2), r.Major, r.Minor,
		worker.VersionCurrent, worker.VersionBehind)
}

// OutdatedCount is how many of a pool's workers run a version that is not
// current. Public is as StatusCount's.
type OutdatedCount struct {
	Pool    kernel.ULID
	Public  bool
	Workers int
}

// Outdated counts every pool's workers whose version is not current, 0 for a
// pool whose workers all are.
func (s *Store) Outdated(ctx context.Context) ([]OutdatedCount, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT w.pool_id, w.account_id IS NULL,
		count(*) FILTER (WHERE `+versionStatus(s.server)+` <> '`+string(worker.VersionCurrent)+`')
		FROM workers w GROUP BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("workers: count the outdated workers: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[OutdatedCount])
	if err != nil {
		return nil, fmt.Errorf("workers: count the outdated workers: %w", sql.Unavailable(err))
	}
	return out, nil
}

// StatusCount is how many of a pool's workers have a status. Public is set
// for the installation's own workers, which belong to no account.
type StatusCount struct {
	Pool    kernel.ULID
	Public  bool
	Status  worker.Status
	Workers int
}

// Statuses counts every pool's workers by their status.
func (s *Store) Statuses(ctx context.Context) ([]StatusCount, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT w.pool_id, w.account_id IS NULL, `+workerStatus+`, count(*)
		FROM workers w GROUP BY 1, 2, 3`)
	if err != nil {
		return nil, fmt.Errorf("workers: count the workers: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[StatusCount])
	if err != nil {
		return nil, fmt.Errorf("workers: count the workers: %w", sql.Unavailable(err))
	}
	return out, nil
}

// workerColumn is the SQL of each of worker.Fields but versionStatus, whose
// SQL depends on the server's release.
var workerColumn = map[string]sqlsearch.Column{
	"id":        {Expr: "w.id::text", Cast: "text", Text: true},
	"status":    {Expr: workerStatus, Cast: "text"},
	"busy":      {Expr: "w.busy", Cast: "boolean"},
	"drained":   {Expr: "w.drained", Cast: "boolean"},
	"version":   {Expr: "w.version", Cast: "text", Text: true},
	"createdAt": {Expr: "w.created_at", Cast: "timestamptz"},
}

// workerSearch is the workers table as worker.Fields search it, for a server
// of release r. A worker lives in its pool's space.
func workerSearch(r worker.Release) sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "workers", Select: workerColumns,
		From:  "workers w JOIN worker_pools p ON p.account_id = w.account_id AND p.id = w.pool_id",
		Space: "p.space_id", ID: "w.id::text",
		Order: []search.Order{{Field: "createdAt", Desc: true}},
	}
	for _, f := range worker.Fields {
		c := workerColumn[f.Name]
		if f.Name == "versionStatus" {
			c = sqlsearch.Column{Expr: versionStatus(r), Cast: "text"}
		}
		c.Field = f
		e.Columns = append(e.Columns, c)
	}
	return e
}

// workerScope is the workers of acct's pool, which lives in space.
func workerScope(acct kernel.AccountID, pool, space kernel.ULID) sqlsearch.Scope {
	return sqlsearch.Scope{
		Where: "w.account_id = $1 AND w.pool_id = $2", Args: []any{acct, pool},
		Reachable: []kernel.ULID{space},
	}
}

// SearchWorkers reads a page of the workers of acct's pool that in keeps.
func (s *Store) SearchWorkers(ctx context.Context, acct kernel.AccountID, pool, space kernel.ULID, in search.Input) (search.Result[worker.Worker], error) {
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), workerSearch(s.server), workerScope(acct, pool, space),
		in, scanWorker)
	if err != nil {
		return out, fmt.Errorf("workers: %w", err)
	}
	return out, nil
}

// SuggestWorkers lists the values the workers of acct's pool hold.
func (s *Store) SuggestWorkers(ctx context.Context, acct kernel.AccountID, pool, space kernel.ULID, in search.SuggestionsInput) (search.Suggestions, error) {
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), workerSearch(s.server),
		workerScope(acct, pool, space), in)
	if err != nil {
		return out, fmt.Errorf("workers: %w", err)
	}
	return out, nil
}

// PoolCount is one private pool and how many of its registered workers there
// are, run something and take no new run.
type PoolCount struct {
	Account                kernel.AccountID
	Pool                   kernel.ULID
	Name                   string
	Workers, Busy, Drained int
}

// PoolCounts counts the workers of every account's pools.
func (s *Store) PoolCounts(ctx context.Context) ([]PoolCount, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT p.account_id, p.id, p.name, count(w.id),
			count(w.id) FILTER (WHERE w.busy), count(w.id) FILTER (WHERE w.drained)
		FROM worker_pools p LEFT JOIN workers w ON w.account_id = p.account_id AND w.pool_id = p.id
		GROUP BY p.account_id, p.id ORDER BY p.account_id, p.id`)
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[PoolCount])
	if err != nil {
		return nil, fmt.Errorf("workers: count every pool's workers: %w", sql.Unavailable(err))
	}
	return out, nil
}
