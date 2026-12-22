package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// ListedVersions reads the versions of acct's module the registry
// protocol lists: ACTIVE and not yanked, by number_order ascending, then
// the oldest first.
//
// ref: decision 0014 § "Module protocol"
func (s *Store) ListedVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]version.Version, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+versionColumns+` FROM module_versions v
		WHERE v.account_id = $1 AND v.module_id = $2 AND v.state = 'ACTIVE' AND v.yanked_at IS NULL
		ORDER BY v.number_order, v.created_at, v.id`, acct, module)
	if err != nil {
		return nil, fmt.Errorf("registry: list the versions of module %s: %w", module, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (version.Version, error) {
		return scanVersion(row)
	})
	if err != nil {
		return nil, fmt.Errorf("registry: list the versions of module %s: %w", module, sql.Unavailable(err))
	}
	return out, nil
}

// ActiveVersion reads the ACTIVE version of acct's module numbered
// number, yanked or not; version.ErrNotFound when it has none.
//
// ref: decision 0014 § "Module protocol"
func (s *Store) ActiveVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID, number string) (version.Version, error) {
	v, err := scanVersion(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+versionColumns+`
		FROM module_versions v WHERE v.account_id = $1 AND v.module_id = $2 AND v.number = $3
			AND v.state = 'ACTIVE'`, acct, module, number))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return version.Version{}, fmt.Errorf("%w: %s", version.ErrNotFound, number)
	case err != nil:
		return version.Version{}, fmt.Errorf("registry: read version %s: %w", number, sql.Unavailable(err))
	}
	return v, nil
}

// MarkPulled records at as the last pull of acct's module's version id
// where none is recorded or the recorded one is more than a minute before
// at, in one statement, so concurrent downloads write it at most once a
// minute.
//
// ref: decision 0014 § "Module protocol"
func (s *Store) MarkPulled(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, at time.Time) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE module_versions SET last_pulled_at = $4
		WHERE account_id = $1 AND module_id = $2 AND id = $3
			AND (last_pulled_at IS NULL OR last_pulled_at < $4::timestamptz - interval '1 minute')`,
		acct, module, id, at); err != nil {
		return fmt.Errorf("registry: record the pull of version %s: %w", id, sql.Unavailable(err))
	}
	return nil
}
