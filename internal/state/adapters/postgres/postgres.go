package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
)

// StreamName is the state stream's name in schema_migrations.
const StreamName = "state"

// files are the state stream's migrations.
//
//go:embed migrations/*.sql
var files embed.FS

// Stream is the state domain's migration stream, which internal/app
// registers after runs'.
func Stream() migrate.Stream {
	sub, _ := fs.Sub(files, "migrations") // a valid path, so never an error
	return migrate.Stream{Name: StreamName, Files: sub}
}

// Held are the state columns that hold other domains' rows: a workspace's
// account, the stack each workspace, lock, broken lock and version names,
// and the run that holds each lock, held each broken lock and wrote each
// version. A lock's, a broken lock's and a version's account is its
// workspace's, which they go with.
func Held() []integrity.Held {
	stack := []string{"account_id", "stack_id"}
	run := []string{"account_id", "run_id"}
	return []integrity.Held{
		{Entity: "account", Table: "state_workspaces", Columns: []string{"account_id"}},
		{Entity: "stack", Table: "state_workspaces", Columns: stack},
		{Entity: "stack", Table: "state_locks", Columns: stack},
		{Entity: "stack", Table: "state_broken_locks", Columns: stack},
		{Entity: "stack", Table: "managed_state_versions", Columns: stack},
		{Entity: "run", Table: "state_locks", Columns: run},
		{Entity: "run", Table: "state_broken_locks", Columns: run},
		{Entity: "run", Table: "managed_state_versions", Columns: run},
	}
}

// Store is the state domain's storage over a database.
type Store struct{ db tx.Querier }

// New returns the store over db.
func New(db tx.Querier) *Store { return &Store{db: db} }

// OpenWorkspace makes acct's stack's workspace name exist under a new
// ID, in the context's transaction, leaving one that exists as it is.
func (s *Store) OpenWorkspace(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, name string) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO state_workspaces
		(account_id, id, stack_id, name) VALUES ($1, $2, $3, $4)
		ON CONFLICT (account_id, stack_id, name) DO NOTHING`,
		acct, kernel.NewULID(), stack, name); err != nil {
		return fmt.Errorf("state: open workspace %q of stack %s: %w", name, stack,
			sql.Unavailable(err))
	}
	return nil
}

// LockWorkspace locks t's workspace's row FOR UPDATE until the context's
// transaction ends; false when the workspace does not exist.
func (s *Store) LockWorkspace(ctx context.Context, t model.Target) (bool, error) {
	var found bool
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT true FROM state_workspaces
		WHERE account_id = $1 AND stack_id = $2 AND name = $3 FOR UPDATE`,
		t.Account, t.Stack, t.Workspace).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("state: lock workspace %q of stack %s: %w", t.Workspace, t.Stack,
			sql.Unavailable(err))
	}
	return true, nil
}

// Locks are the locks held on t's workspace, oldest first, in the order
// of their IDs within one instant.
func (s *Store) Locks(ctx context.Context, t model.Target) ([]model.Lock, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT lock_id, mode, run_id, triggered_by, info,
		created_at FROM state_locks WHERE account_id = $1 AND stack_id = $2 AND workspace = $3
		ORDER BY created_at, lock_id`, t.Account, t.Stack, t.Workspace)
	if err != nil {
		return nil, fmt.Errorf("state: read the locks of workspace %q of stack %s: %w",
			t.Workspace, t.Stack, sql.Unavailable(err))
	}
	locks, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Lock, error) {
		var l model.Lock
		err := row.Scan(&l.ID, &l.Mode, &l.Run, &l.TriggeredBy, &l.Info, &l.CreatedAt)
		return l, err //nolint:wrapcheck // CollectRows' caller names the read
	})
	if err != nil {
		return nil, fmt.Errorf("state: read the locks of workspace %q of stack %s: %w",
			t.Workspace, t.Stack, sql.Unavailable(err))
	}
	return locks, nil
}

// AddLock records l on t's workspace.
func (s *Store) AddLock(ctx context.Context, t model.Target, l model.Lock) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO state_locks
		(account_id, stack_id, workspace, lock_id, mode, run_id, triggered_by, info)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		t.Account, t.Stack, t.Workspace, l.ID, l.Mode, l.Run, l.TriggeredBy,
		string(l.Info)); err != nil {
		return fmt.Errorf("state: lock workspace %q of stack %s: %w", t.Workspace, t.Stack,
			sql.Unavailable(err))
	}
	return nil
}

// RemoveLocks deletes the locks on t's workspace whose IDs ids holds.
func (s *Store) RemoveLocks(ctx context.Context, t model.Target, ids []string) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM state_locks
		WHERE account_id = $1 AND stack_id = $2 AND workspace = $3 AND lock_id = ANY($4)`,
		t.Account, t.Stack, t.Workspace, ids); err != nil {
		return fmt.Errorf("state: unlock workspace %q of stack %s: %w", t.Workspace, t.Stack,
			sql.Unavailable(err))
	}
	return nil
}

// BreakLocks records each of locks, released on t's workspace from under
// its run, by its ID and run, keeping one already recorded.
func (s *Store) BreakLocks(ctx context.Context, t model.Target, locks []model.Lock) error {
	ids := make([]string, len(locks))
	runs := make([]kernel.ULID, len(locks))
	for i, l := range locks {
		ids[i], runs[i] = l.ID, l.Run
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO state_broken_locks
		(account_id, stack_id, workspace, lock_id, run_id)
		SELECT $1, $2, $3, b.lock_id, b.run_id FROM unnest($4::text[], $5::uuid[])
			AS b(lock_id, run_id)
		ON CONFLICT DO NOTHING`, t.Account, t.Stack, t.Workspace, ids, runs); err != nil {
		return fmt.Errorf("state: record the broken locks of workspace %q of stack %s: %w",
			t.Workspace, t.Stack, sql.Unavailable(err))
	}
	return nil
}

// Broken reports whether run's lock id on t's workspace was released from
// under it.
func (s *Store) Broken(ctx context.Context, t model.Target, id string, run kernel.ULID) (bool, error) {
	var broken bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM state_broken_locks
		WHERE account_id = $1 AND stack_id = $2 AND workspace = $3 AND lock_id = $4
		AND run_id = $5)`, t.Account, t.Stack, t.Workspace, id, run).Scan(&broken); err != nil {
		return false, fmt.Errorf("state: read the broken locks of workspace %q of stack %s: %w",
			t.Workspace, t.Stack, sql.Unavailable(err))
	}
	return broken, nil
}

// ReleaseRun deletes every lock run holds in acct, and the record of each
// lock released from under it.
func (s *Store) ReleaseRun(ctx context.Context, acct kernel.AccountID, run kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `WITH broken AS (
			DELETE FROM state_broken_locks WHERE account_id = $1 AND run_id = $2)
		DELETE FROM state_locks WHERE account_id = $1 AND run_id = $2`, acct, run); err != nil {
		return fmt.Errorf("state: release the locks of run %s: %w", run, sql.Unavailable(err))
	}
	return nil
}

// versionColumns are a version's columns as scanVersion reads them, over
// managed_state_versions v.
const versionColumns = `v.id, v.stack_id, v.workspace, v.object_key, v.size, v.sha256,
	v.serial, v.lineage, v.client_encrypted, v.run_id, v.imported, v.imported_username,
	v.imported_at, v.rollback, v.rollback_username, v.rolled_back_from, v.created_at`

// scanVersion reads versionColumns, then into extra.
func scanVersion(row pgx.Row, extra ...any) (model.Version, error) {
	var v model.Version
	if err := row.Scan(append([]any{
		&v.ID, &v.Stack, &v.Workspace, &v.Key, &v.Size, &v.SHA256,
		&v.Serial, &v.Lineage, &v.ClientEncrypted, &v.Run, &v.Imported, &v.ImportedUsername,
		&v.ImportedAt, &v.Rollback, &v.RollbackUsername, &v.RolledBackFrom, &v.CreatedAt,
	},
		extra...)...); err != nil {
		return model.Version{}, err //nolint:wrapcheck // the caller names the read
	}
	return v, nil
}

// Current reads the version t's workspace points at, false when the
// workspace has none or does not exist.
func (s *Store) Current(ctx context.Context, t model.Target) (model.Version, bool, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM state_workspaces w JOIN managed_state_versions v
			ON v.account_id = w.account_id AND v.id = w.current_version_id
		WHERE w.account_id = $1 AND w.stack_id = $2 AND w.name = $3`,
		t.Account, t.Stack, t.Workspace))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Version{}, false, nil
	}
	if err != nil {
		return model.Version{}, false, fmt.Errorf(
			"state: read the version of workspace %q of stack %s: %w", t.Workspace, t.Stack,
			sql.Unavailable(err))
	}
	return v, true, nil
}

// Version reads acct's version id; false when acct has none.
func (s *Store) Version(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (model.Version, bool, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM managed_state_versions v WHERE v.account_id = $1 AND v.id = $2`, acct, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Version{}, false, nil
	}
	if err != nil {
		return model.Version{}, false, fmt.Errorf("state: read version %s: %w", id,
			sql.Unavailable(err))
	}
	return v, true, nil
}

// AddVersion records v in acct's stack's workspace, with who imported it
// and when, and who rolled it back from which version, and points the
// workspace at it, in one statement.
func (s *Store) AddVersion(ctx context.Context, acct kernel.AccountID, v model.Version) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `WITH v AS (
		INSERT INTO managed_state_versions (account_id, id, stack_id, workspace, object_key,
			size, sha256, serial, lineage, client_encrypted, run_id, imported,
			imported_username, imported_at, rollback, rollback_username, rolled_back_from)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING id)
		UPDATE state_workspaces SET current_version_id = (SELECT id FROM v)
		WHERE account_id = $1 AND stack_id = $3 AND name = $4`,
		acct, v.ID, v.Stack, v.Workspace, v.Key, v.Size, v.SHA256, v.Serial, v.Lineage,
		v.ClientEncrypted, v.Run, v.Imported, v.ImportedUsername, v.ImportedAt, v.Rollback,
		v.RollbackUsername, v.RolledBackFrom); err != nil {
		return fmt.Errorf("state: add version %s to workspace %q of stack %s: %w", v.ID,
			v.Workspace, v.Stack, sql.Unavailable(err))
	}
	return nil
}

// Audit records e on its account's trail, in the context's transaction.
func (s *Store) Audit(ctx context.Context, e kernel.AuditEntry) error {
	_, err := audit.Record(ctx, e)
	return err //nolint:wrapcheck // the trail names the write
}

// purged are the state tables a purge empties, each with the key it
// deletes a batch by within an account and what a deleted row answers:
// the versions' object keys, the others nothing. A workspace goes last,
// after the rows that name it.
var purged = []struct{ table, key, returning string }{
	{"managed_state_versions", "id", "object_key"},
	{"state_locks", "stack_id, workspace, lock_id", "''"},
	{"state_broken_locks", "stack_id, workspace, lock_id, run_id", "''"},
	{"state_workspaces", "stack_id, name", "''"},
}

// Purge deletes up to batch of acct's rows, of stack alone when it is
// set, from the first table of purged that holds any, and answers the
// object keys of the versions it deleted; true once none holds any.
func (s *Store) Purge(ctx context.Context, acct kernel.AccountID, stack *kernel.ULID, batch int) ([]string, bool, error) {
	for _, p := range purged {
		rows, err := tx.Q(ctx, s.db).Query(ctx, `DELETE FROM `+p.table+
			` WHERE account_id = $1 AND (`+p.key+`) IN (
			SELECT `+p.key+` FROM `+p.table+`
			WHERE account_id = $1 AND ($2::uuid IS NULL OR stack_id = $2) LIMIT $3)
			RETURNING `+p.returning, acct, stack, batch)
		if err != nil {
			return nil, false, fmt.Errorf("state: purge account %s's %s: %w", acct, p.table,
				sql.Unavailable(err))
		}
		keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, false, fmt.Errorf("state: purge account %s's %s: %w", acct, p.table,
				sql.Unavailable(err))
		}
		if len(keys) > 0 {
			if p.returning == "''" {
				keys = nil
			}
			return keys, false, nil
		}
	}
	return nil, true, nil
}

// CountLocks counts every account's held locks.
func (s *Store) CountLocks(ctx context.Context) (int, error) {
	var n int
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(*) FROM state_locks`).Scan(&n); err != nil {
		return 0, fmt.Errorf("state: count the locks: %w", sql.Unavailable(err))
	}
	return n, nil
}
