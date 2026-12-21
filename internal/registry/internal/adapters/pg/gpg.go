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

var _ port.GPGKeys = (*Store)(nil)

// keyColumns are a GPG key's columns as scanKey reads them.
const keyColumns = `account_id, id, key_id, name, description, ascii_armor, signing_subkey_ids,
	version, created_by, created_at, updated_at, revoked_by, revoked_at`

func scanKey(row pgx.Row) (port.GPGKey, error) {
	var k port.GPGKey
	err := row.Scan(&k.Account, &k.ID, &k.KeyID, &k.Name, &k.Description, &k.Armor,
		&k.SigningSubkeyIDs, &k.Version, &k.CreatedBy, &k.CreatedAt, &k.UpdatedAt, &k.RevokedBy,
		&k.RevokedAt)
	return k, err //nolint:wrapcheck // callers name the read
}

// CreateKey writes a new key.
func (s *Store) CreateKey(ctx context.Context, k port.GPGKey) error {
	subkeys := k.SigningSubkeyIDs
	if subkeys == nil {
		subkeys = []string{}
	}
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO gpg_keys (account_id, id, key_id, name,
			description, ascii_armor, signing_subkey_ids, version, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		k.Account, k.ID, k.KeyID, k.Name, k.Description, k.Armor, subkeys, k.Version, k.CreatedBy,
		k.CreatedAt, k.UpdatedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		switch pe.ConstraintName {
		case "gpg_keys_key_id":
			return fmt.Errorf("%w: %s", port.ErrKeyInUse, k.KeyID)
		case "gpg_keys_name":
			return fmt.Errorf("%w: %s", port.ErrNameInUse, k.Name)
		}
	}
	if err != nil {
		return fmt.Errorf("registry: write GPG key %s: %w", k.KeyID, sql.Unavailable(err))
	}
	return nil
}

// Key reads acct's key keyID.
func (s *Store) Key(ctx context.Context, acct kernel.AccountID, keyID string, lock port.Lock) (port.GPGKey, error) {
	q := `SELECT ` + keyColumns + ` FROM gpg_keys WHERE account_id = $1 AND key_id = $2`
	if lock == port.Update {
		q += ` FOR UPDATE`
	}
	k, err := scanKey(tx.Q(ctx, s.db).QueryRow(ctx, q, acct, keyID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return port.GPGKey{}, fmt.Errorf("%w: GPG key %s", port.ErrNotFound, keyID)
	case err != nil:
		return port.GPGKey{}, fmt.Errorf("registry: read GPG key %s: %w", keyID, sql.Unavailable(err))
	}
	return k, nil
}

// Resolve reads acct's key whose long key ID, or one of whose signing
// subkeys' IDs, is keyID in either case.
func (s *Store) Resolve(ctx context.Context, acct kernel.AccountID, keyID string) (port.GPGKey, error) {
	k, err := scanKey(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+keyColumns+` FROM gpg_keys
		WHERE account_id = $1 AND (key_id = upper($2) OR upper($2) = ANY (signing_subkey_ids))`,
		acct, keyID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return port.GPGKey{}, fmt.Errorf("%w: GPG key %s", port.ErrNotFound, keyID)
	case err != nil:
		return port.GPGKey{}, fmt.Errorf("registry: resolve GPG key %s: %w", keyID, sql.Unavailable(err))
	}
	return k, nil
}

// WriteKey writes k's mutable columns over its row while the row's
// version is prior.
func (s *Store) WriteKey(ctx context.Context, k port.GPGKey, prior int64) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE gpg_keys SET description = $4, revoked_by = $5,
			revoked_at = $6, version = $7, updated_at = $8
		WHERE account_id = $1 AND id = $2 AND version = $3`,
		k.Account, k.ID, prior, k.Description, k.RevokedBy, k.RevokedAt, k.Version, k.UpdatedAt)
	if err != nil {
		return fmt.Errorf("registry: write GPG key %s: %w", k.KeyID, sql.Unavailable(err))
	}
	if tag.RowsAffected() == 0 {
		return kernel.ErrStale
	}
	return nil
}

// PurgeKeys deletes up to batch of the deleted account acct's keys; done
// when none was left.
func (s *Store) PurgeKeys(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM gpg_keys WHERE account_id = $1 AND id IN (
		SELECT id FROM gpg_keys WHERE account_id = $1 LIMIT $2)`, acct, batch)
	if err != nil {
		return false, fmt.Errorf("registry: purge account %s's GPG keys: %w", acct, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 0, nil
}

// Keys lists up to limit of acct's keys after from, newest first.
func (s *Store) Keys(ctx context.Context, acct kernel.AccountID, from port.KeyPosition, limit int) ([]port.GPGKey, error) {
	q := `SELECT ` + keyColumns + ` FROM gpg_keys WHERE account_id = $1`
	args := []any{acct}
	if !from.CreatedAt.IsZero() {
		q += ` AND (created_at, id) < ($2, $3)`
		args = append(args, from.CreatedAt, from.ID)
	}
	q += fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT %d`, limit)
	rows, err := tx.Q(ctx, s.db).Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("registry: read the GPG keys: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.GPGKey, error) { return scanKey(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read the GPG keys: %w", sql.Unavailable(err))
	}
	return out, nil
}
