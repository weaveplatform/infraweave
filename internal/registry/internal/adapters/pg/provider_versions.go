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

var _ port.ProviderVersions = (*Store)(nil)

// providerVersionColumns are a provider version's columns as scanProviderVersion reads
// them, with its provider's space and its key's long key ID; providerVersionFrom
// is the join they are read from.
const (
	providerVersionColumns = `v.account_id, v.id, v.provider_type, p.space_id, v.number, v.status,
	v.protocol_versions, v.gpg_key_id, k.key_id, v.description, v.sums_key, v.sums_sha256,
	v.sums_size, v.signature_key, v.signature_sha256, v.signature_size, v.verified_at,
	v.verification_failure, v.published_at, v.version, v.created_at, v.updated_at`
	providerVersionFrom = ` FROM provider_versions v
	JOIN terraform_providers p ON p.account_id = v.account_id AND p.type = v.provider_type
	JOIN gpg_keys k ON k.account_id = v.account_id AND k.id = v.gpg_key_id`
)

func scanProviderVersion(row pgx.Row) (port.ProviderVersion, error) {
	var v port.ProviderVersion
	err := row.Scan(&v.Account, &v.ID, &v.Provider, &v.Space, &v.Number, &v.Status,
		&v.ProtocolVersions, &v.Key, &v.KeyID, &v.Description, &v.Sums.Key, &v.Sums.SHA256,
		&v.Sums.Size, &v.Signature.Key, &v.Signature.SHA256, &v.Signature.Size, &v.VerifiedAt,
		&v.VerificationFailure, &v.PublishedAt, &v.Version, &v.CreatedAt, &v.UpdatedAt)
	return v, err //nolint:wrapcheck // callers name the read
}

// CreateProviderVersion writes a new version.
func (s *Store) CreateProviderVersion(ctx context.Context, v port.ProviderVersion) error {
	protocols := v.ProtocolVersions
	if protocols == nil {
		protocols = []string{}
	}
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO provider_versions (account_id, id,
			provider_type, number, status, protocol_versions, gpg_key_id, description, sums_key,
			sums_sha256, sums_size, signature_key, signature_sha256, signature_size, version,
			created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
		v.Account, v.ID, v.Provider, v.Number, v.Status, protocols, v.Key, v.Description,
		v.Sums.Key, v.Sums.SHA256, v.Sums.Size, v.Signature.Key, v.Signature.SHA256,
		v.Signature.Size, v.Version, v.CreatedAt, v.UpdatedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		return fmt.Errorf("%w: version %s of provider %s", port.ErrExists, v.Number, v.Provider)
	} else if err != nil {
		return fmt.Errorf("registry: write provider version %s: %w", v.Number, sql.Unavailable(err))
	}
	return nil
}

// ProviderVersion reads acct's version id, locked for the transaction on
// ctx when lock is port.Update.
func (s *Store) ProviderVersion(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock port.Lock) (port.ProviderVersion, error) {
	q := `SELECT ` + providerVersionColumns + providerVersionFrom + ` WHERE v.account_id = $1 AND v.id = $2`
	if lock == port.Update {
		q += ` FOR UPDATE OF v`
	}
	return s.readProviderVersion(ctx, id.String(), q, acct, id)
}

// ProviderVersionByNumber reads the version number of acct's provider
// typ.
func (s *Store) ProviderVersionByNumber(ctx context.Context, acct kernel.AccountID, typ, number string) (port.ProviderVersion, error) {
	return s.readProviderVersion(ctx, number, `SELECT `+providerVersionColumns+providerVersionFrom+`
		WHERE v.account_id = $1 AND v.provider_type = $2 AND v.number = $3`, acct, typ, number)
}

func (s *Store) readProviderVersion(ctx context.Context, name, q string, args ...any) (port.ProviderVersion, error) {
	v, err := scanProviderVersion(tx.Q(ctx, s.db).QueryRow(ctx, q, args...))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return port.ProviderVersion{}, fmt.Errorf("%w: provider version %s", port.ErrNotFound, name)
	case err != nil:
		return port.ProviderVersion{}, fmt.Errorf("registry: read provider version %s: %w", name, sql.Unavailable(err))
	}
	return v, nil
}

// ProviderVersionsOf lists the versions of acct's provider typ, oldest
// first.
func (s *Store) ProviderVersionsOf(ctx context.Context, acct kernel.AccountID, typ string) ([]port.ProviderVersion, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+providerVersionColumns+providerVersionFrom+`
		WHERE v.account_id = $1 AND v.provider_type = $2 ORDER BY v.created_at, v.id`, acct, typ)
	if err != nil {
		return nil, fmt.Errorf("registry: read provider %s's versions: %w", typ, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.ProviderVersion, error) { return scanProviderVersion(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read provider %s's versions: %w", typ, sql.Unavailable(err))
	}
	return out, nil
}

// WriteProviderVersion writes v's mutable columns over the row whose
// version is prior.
func (s *Store) WriteProviderVersion(ctx context.Context, v port.ProviderVersion, prior int64) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE provider_versions SET status = $4,
			description = $5, verified_at = $6, verification_failure = $7, version = $8,
			updated_at = $9, published_at = $10
		WHERE account_id = $1 AND id = $2 AND version = $3`,
		v.Account, v.ID, prior, v.Status, v.Description, v.VerifiedAt, v.VerificationFailure,
		v.Version, v.UpdatedAt, v.PublishedAt)
	switch {
	case err != nil:
		return fmt.Errorf("registry: write provider version %s: %w", v.ID, sql.Unavailable(err))
	case tag.RowsAffected() == 0:
		return fmt.Errorf("registry: write provider version %s: %w", v.ID, kernel.ErrStale)
	}
	return nil
}

// DeleteProviderVersion deletes acct's version id whose version is prior,
// with its platforms.
func (s *Store) DeleteProviderVersion(ctx context.Context, acct kernel.AccountID, id kernel.ULID, prior int64) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `WITH v AS (
			SELECT id FROM provider_versions WHERE account_id = $1 AND id = $2 AND version = $3),
		p AS (DELETE FROM provider_version_platforms
			WHERE account_id = $1 AND version_id IN (SELECT id FROM v))
		DELETE FROM provider_versions WHERE account_id = $1 AND id IN (SELECT id FROM v)`,
		acct, id, prior)
	switch {
	case err != nil:
		return fmt.Errorf("registry: delete provider version %s: %w", id, sql.Unavailable(err))
	case tag.RowsAffected() == 0:
		return fmt.Errorf("registry: delete provider version %s: %w", id, kernel.ErrStale)
	}
	return nil
}

// Platforms lists the platforms of acct's version, by OS and
// architecture.
func (s *Store) Platforms(ctx context.Context, acct kernel.AccountID, version kernel.ULID) ([]port.ProviderPlatform, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT account_id, version_id, os, arch, archive_key,
			archive_sha256, archive_size, binary_sha256, created_at
		FROM provider_version_platforms WHERE account_id = $1 AND version_id = $2
		ORDER BY os, arch`, acct, version)
	if err != nil {
		return nil, fmt.Errorf("registry: read provider version %s's platforms: %w", version, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, scanPlatform)
	if err != nil {
		return nil, fmt.Errorf("registry: read provider version %s's platforms: %w", version, sql.Unavailable(err))
	}
	return out, nil
}

// scanPlatform reads a platform's columns in the table's order.
func scanPlatform(row pgx.CollectableRow) (port.ProviderPlatform, error) {
	var p port.ProviderPlatform
	err := row.Scan(&p.Account, &p.Version, &p.OS, &p.Arch, &p.Archive.Key, &p.Archive.SHA256,
		&p.Archive.Size, &p.BinarySHA256, &p.CreatedAt)
	return p, err //nolint:wrapcheck // the caller names the read
}

// PlatformsOf lists the platforms of each version of acct's provider typ,
// by OS and architecture, under the version's ID.
func (s *Store) PlatformsOf(ctx context.Context, acct kernel.AccountID, typ string) (map[kernel.ULID][]port.ProviderPlatform, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT f.account_id, f.version_id, f.os, f.arch, f.archive_key,
			f.archive_sha256, f.archive_size, f.binary_sha256, f.created_at
		FROM provider_version_platforms f
		JOIN provider_versions v ON v.account_id = f.account_id AND v.id = f.version_id
		WHERE v.account_id = $1 AND v.provider_type = $2
		ORDER BY f.version_id, f.os, f.arch`, acct, typ)
	if err != nil {
		return nil, fmt.Errorf("registry: read provider %s's platforms: %w", typ, sql.Unavailable(err))
	}
	list, err := pgx.CollectRows(rows, scanPlatform)
	if err != nil {
		return nil, fmt.Errorf("registry: read provider %s's platforms: %w", typ, sql.Unavailable(err))
	}
	out := map[kernel.ULID][]port.ProviderPlatform{}
	for _, p := range list {
		out[p.Version] = append(out[p.Version], p)
	}
	return out, nil
}

// PutPlatform writes p, or its declaration over the one its version has
// for its OS and architecture.
func (s *Store) PutPlatform(ctx context.Context, p port.ProviderPlatform) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO provider_version_platforms (account_id,
			version_id, os, arch, archive_key, archive_sha256, archive_size, binary_sha256, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (account_id, version_id, os, arch) DO UPDATE SET archive_key = $5,
			archive_sha256 = $6, archive_size = $7, binary_sha256 = $8`,
		p.Account, p.Version, p.OS, p.Arch, p.Archive.Key, p.Archive.SHA256, p.Archive.Size,
		p.BinarySHA256, p.CreatedAt)
	if err != nil {
		return fmt.Errorf("registry: write platform %s/%s of provider version %s: %w", p.OS, p.Arch,
			p.Version, sql.Unavailable(err))
	}
	return nil
}

// PurgeProviderVersions deletes up to batch of the deleted account acct's
// versions with their platforms and documentation in one statement and
// answers the keys of their files.
func (s *Store) PurgeProviderVersions(ctx context.Context, acct kernel.AccountID, batch int) ([]string, bool, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `WITH v AS (
			SELECT id FROM provider_versions WHERE account_id = $1 LIMIT $2),
		p AS (DELETE FROM provider_version_platforms
			WHERE account_id = $1 AND version_id IN (SELECT id FROM v) RETURNING archive_key),
		o AS (DELETE FROM provider_version_docs
			WHERE account_id = $1 AND version_id IN (SELECT id FROM v) RETURNING object_key),
		d AS (DELETE FROM provider_versions
			WHERE account_id = $1 AND id IN (SELECT id FROM v) RETURNING sums_key, signature_key)
		SELECT archive_key FROM p
		UNION ALL SELECT object_key FROM o
		UNION ALL SELECT sums_key FROM d
		UNION ALL SELECT signature_key FROM d`, acct, batch)
	if err != nil {
		return nil, false, fmt.Errorf("registry: purge account %s's provider versions: %w", acct, sql.Unavailable(err))
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, false, fmt.Errorf("registry: purge account %s's provider versions: %w", acct, sql.Unavailable(err))
	}
	return keys, len(keys) == 0, nil
}
