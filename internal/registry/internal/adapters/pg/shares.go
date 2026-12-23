package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

var _ port.Shares = (*Store)(nil)

// ReplaceShares makes shares the whole set of acct's module's shares.
func (s *Store) ReplaceShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID, shares []port.ModuleShare) error {
	return s.replaceShares(ctx, acct, module, shares, `DELETE FROM module_shares
		WHERE account_id = $1 AND module_id = $2`)
}

// ReplaceAccountShares makes shares the account side of acct's module's
// shares, keeping its space side.
func (s *Store) ReplaceAccountShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID, shares []port.ModuleShare) error {
	return s.replaceShares(ctx, acct, module, shares, `DELETE FROM module_shares
		WHERE account_id = $1 AND module_id = $2 AND target_account_id IS NOT NULL`)
}

// replaceShares locks acct's module's row, so a concurrent replacement
// waits for this one to commit and then deletes what it wrote, runs clear
// and writes shares, in one transaction.
func (s *Store) replaceShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID, shares []port.ModuleShare, clear string) error {
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		var one int
		err := q.QueryRow(ctx, `SELECT 1 FROM modules WHERE account_id = $1 AND id = $2 FOR UPDATE`,
			acct, module).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: module %s", port.ErrNotFound, module)
		} else if err != nil {
			return err //nolint:wrapcheck // named below
		}
		if _, err := q.Exec(ctx, clear, acct, module); err != nil {
			return err //nolint:wrapcheck // named below
		}
		for _, sh := range shares {
			if _, err := q.Exec(ctx, `INSERT INTO module_shares (account_id, id, module_id,
					target_space_id, target_account_id, created_at)
				VALUES ($1, $2, $3, $4, $5, $6)`,
				acct, sh.ID, module, nullULID(sh.TargetSpace), nullULID(sh.TargetAccount.ULID),
				sh.CreatedAt); err != nil {
				return err //nolint:wrapcheck // named below
			}
		}
		return nil
	})
	if errors.Is(err, port.ErrNotFound) {
		return err //nolint:wrapcheck // port.ErrNotFound names the module
	} else if err != nil {
		return fmt.Errorf("registry: write the shares of module %s: %w", module, sql.Unavailable(err))
	}
	return nil
}

// nullULID is id, or NULL when it is zero.
func nullULID(id kernel.ULID) *kernel.ULID {
	if id.IsZero() {
		return nil
	}
	return &id
}

// shareColumns are a share's columns as scanShare reads them, over
// module_shares sh.
const shareColumns = `sh.account_id, sh.id, sh.module_id, sh.target_space_id, sh.target_account_id,
	sh.created_at`

// scanShare reads shareColumns, then extra.
func scanShare(row pgx.Row, extra ...any) (port.ModuleShare, error) {
	var (
		sh            port.ModuleShare
		space, target *kernel.ULID
	)
	err := row.Scan(append([]any{&sh.Account, &sh.ID, &sh.Module, &space, &target, &sh.CreatedAt}, extra...)...)
	if space != nil {
		sh.TargetSpace = *space
	}
	if target != nil {
		sh.TargetAccount = kernel.AccountID{ULID: *target}
	}
	return sh, err //nolint:wrapcheck // callers name the read
}

// ModuleShares lists the shares of acct's module, spaces first.
func (s *Store) ModuleShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]port.ModuleShare, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+shareColumns+` FROM module_shares sh
		WHERE sh.account_id = $1 AND sh.module_id = $2
		ORDER BY sh.target_space_id IS NULL, sh.created_at, sh.id`, acct, module)
	if err != nil {
		return nil, fmt.Errorf("registry: read the shares of module %s: %w", module, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.ModuleShare, error) { return scanShare(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the shares of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}

// SharedWith lists the shares to consumer and to a space of its own
// modules, each with its module, oldest first.
func (s *Store) SharedWith(ctx context.Context, consumer kernel.AccountID) ([]port.SharedModule, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+shareColumns+`, `+columns+`
		FROM module_shares sh JOIN modules m ON m.account_id = sh.account_id AND m.id = sh.module_id
		WHERE sh.target_account_id = $1 OR (sh.account_id = $1 AND sh.target_space_id IS NOT NULL)
		ORDER BY sh.created_at, sh.id`, consumer)
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules shared with %s: %w", consumer, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.SharedModule, error) {
		var m port.Module
		dest := []any{
			&m.Account, &m.ID, &m.Slug, &m.Name, &m.TerraformProvider, &m.Space,
			&m.Provider, &m.Namespace, &m.Repository, &m.RepositoryURL, &m.Branch, &m.ProjectRoot,
			&m.SparsePaths, &m.Labels, &m.Description, &m.WorkflowTool, &m.Administrative,
			&m.Disabled, &m.LocalPreview, &m.Protected, &m.SkipVendor, &m.GithubDeploy,
			&m.RunnerImage, &m.Public, &m.WorkerPool, &m.VCSIntegration, &m.VCSDetached, &m.TrackedCommit,
			&m.Version, &m.CreatedAt, &m.UpdatedAt,
		}
		sh, err := scanShare(row, dest...)
		return port.SharedModule{Share: sh, Module: m}, err
	})
	if err != nil {
		return nil, fmt.Errorf("registry: read the modules shared with %s: %w", consumer, sql.Unavailable(err))
	}
	return out, nil
}

// SharedToSpace reports whether a module of acct is shared to space.
func (s *Store) SharedToSpace(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	var in bool
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT FROM module_shares
		WHERE account_id = $1 AND target_space_id = $2)`, acct, space).Scan(&in)
	if err != nil {
		return false, fmt.Errorf("registry: read the shares to space %s: %w", space, sql.Unavailable(err))
	}
	return in, nil
}

// PurgeSharesTo deletes up to batch of the shares to the deleted account
// acct; done when none was left.
func (s *Store) PurgeSharesTo(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM module_shares WHERE (account_id, id) IN (
		SELECT account_id, id FROM module_shares WHERE target_account_id = $1 LIMIT $2)`, acct, batch)
	if err != nil {
		return false, fmt.Errorf("registry: purge the shares to account %s: %w", acct, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 0, nil
}
