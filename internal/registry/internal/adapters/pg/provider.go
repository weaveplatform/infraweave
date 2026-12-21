package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

var _ port.Providers = (*Store)(nil)

// providerColumns are a provider's columns as scanProvider reads them.
const providerColumns = `account_id, type, space_id, description, labels, public, version,
	created_at, updated_at`

func scanProvider(row pgx.Row) (port.Provider, error) {
	var p port.Provider
	err := row.Scan(&p.Account, &p.Type, &p.Space, &p.Description, &p.Labels, &p.Public, &p.Version,
		&p.CreatedAt, &p.UpdatedAt)
	return p, err //nolint:wrapcheck // callers name the read
}

// CreateProvider writes a new provider.
func (s *Store) CreateProvider(ctx context.Context, p port.Provider) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO terraform_providers (account_id, type, space_id,
			description, labels, public, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		p.Account, p.Type, p.Space, p.Description, p.Labels, p.Public, p.Version, p.CreatedAt, p.UpdatedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return fmt.Errorf("%w: %s", port.ErrExists, p.Type)
	} else if err != nil {
		return fmt.Errorf("registry: write provider %s: %w", p.Type, sql.Unavailable(err))
	}
	return nil
}

// PurgeProviders deletes up to batch of acct's providers and reports
// whether none was left to delete.
func (s *Store) PurgeProviders(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM terraform_providers WHERE account_id = $1
		AND type IN (SELECT type FROM terraform_providers WHERE account_id = $1 LIMIT $2)`, acct, batch)
	if err != nil {
		return false, fmt.Errorf("registry: purge account %s's providers: %w", acct, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 0, nil
}

// Provider reads acct's provider typ, locked for the transaction on ctx
// when lock is port.Update.
func (s *Store) Provider(ctx context.Context, acct kernel.AccountID, typ string, lock port.Lock) (port.Provider, error) {
	q := `SELECT ` + providerColumns + ` FROM terraform_providers WHERE account_id = $1 AND type = $2`
	if lock == port.Update {
		q += ` FOR UPDATE`
	}
	p, err := scanProvider(tx.Q(ctx, s.db).QueryRow(ctx, q, acct, typ))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return port.Provider{}, fmt.Errorf("%w: provider %s", port.ErrNotFound, typ)
	case err != nil:
		return port.Provider{}, fmt.Errorf("registry: read provider %s: %w", typ, sql.Unavailable(err))
	}
	return p, nil
}

// WriteProvider writes p over the row whose version is prior.
func (s *Store) WriteProvider(ctx context.Context, p port.Provider, prior int64) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE terraform_providers SET space_id = $4,
			description = $5, labels = $6, public = $7, version = $8, updated_at = $9
		WHERE account_id = $1 AND type = $2 AND version = $3`,
		p.Account, p.Type, prior, p.Space, p.Description, p.Labels, p.Public, p.Version, p.UpdatedAt)
	switch {
	case err != nil:
		return fmt.Errorf("registry: write provider %s: %w", p.Type, sql.Unavailable(err))
	case tag.RowsAffected() == 0:
		return fmt.Errorf("registry: write provider %s: %w", p.Type, kernel.ErrStale)
	}
	return nil
}

// DeleteProvider deletes acct's provider typ whose version is prior.
func (s *Store) DeleteProvider(ctx context.Context, acct kernel.AccountID, typ string, prior int64) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM terraform_providers
		WHERE account_id = $1 AND type = $2 AND version = $3`, acct, typ, prior)
	switch {
	case err != nil:
		return fmt.Errorf("registry: delete provider %s: %w", typ, sql.Unavailable(err))
	case tag.RowsAffected() == 0:
		return fmt.Errorf("registry: delete provider %s: %w", typ, kernel.ErrStale)
	}
	return nil
}

// ListProviders lists acct's providers by type.
func (s *Store) ListProviders(ctx context.Context, acct kernel.AccountID) ([]port.Provider, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+providerColumns+` FROM terraform_providers
		WHERE account_id = $1 ORDER BY type`, acct)
	if err != nil {
		return nil, fmt.Errorf("registry: read the providers: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.Provider, error) { return scanProvider(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the providers: %w", sql.Unavailable(err))
	}
	return out, nil
}
