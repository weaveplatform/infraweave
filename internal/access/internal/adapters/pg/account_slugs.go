package pg

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/account"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// AccountWithSlug reads the account slug of any organization: an
// account's slug names it across the installation.
func (s *Store) AccountWithSlug(ctx context.Context, slug kernel.Slug) (account.Account, error) {
	a, err := scanAccount(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+accountColumns+`
		FROM accounts WHERE slug = $1`, slug))
	return a, read(err, "account", slug)
}

// InstallationAccounts lists every account, by slug.
func (s *Store) InstallationAccounts(ctx context.Context) ([]accessapi.InstallationAccount, error) {
	// A failed Query returns rows that carry its error to CollectRows.
	rows, _ := tx.Q(ctx, s.db).Query(ctx, `SELECT a.id, a.slug, o.id, o.slug
		FROM accounts a JOIN organizations o ON o.id = a.organization_id ORDER BY a.slug`)
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[accessapi.InstallationAccount])
	if err != nil {
		return nil, fmt.Errorf("access: list the installation's accounts: %w", sql.Unavailable(err))
	}
	return out, nil
}
