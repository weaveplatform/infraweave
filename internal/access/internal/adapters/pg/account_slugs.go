package pg

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/account"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// AccountWithSlug reads the account slug of any organization: an
// account's slug names it across the installation.
func (s *Store) AccountWithSlug(ctx context.Context, slug kernel.Slug) (account.Account, error) {
	a, err := scanAccount(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+accountColumns+`
		FROM accounts WHERE slug = $1`, slug))
	return a, read(err, "account", slug)
}
