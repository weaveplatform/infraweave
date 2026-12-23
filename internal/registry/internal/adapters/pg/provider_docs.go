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

// ReplaceDocs writes docs as the whole documentation of acct's version and
// answers the object keys of the files it replaces.
func (s *Store) ReplaceDocs(ctx context.Context, acct kernel.AccountID, version kernel.ULID, docs []port.ProviderDoc) ([]string, error) {
	fail := func(err error) ([]string, error) {
		return nil, fmt.Errorf("registry: write provider version %s's documentation: %w", version, sql.Unavailable(err))
	}
	q := tx.Q(ctx, s.db)
	rows, err := q.Query(ctx, `DELETE FROM provider_version_docs
		WHERE account_id = $1 AND version_id = $2 RETURNING object_key`, acct, version)
	if err != nil {
		return fail(err)
	}
	replaced, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fail(err)
	}
	if len(docs) == 0 {
		return replaced, nil
	}
	var (
		keys, names, types, objects []string
		sizes                       []int64
	)
	for _, d := range docs {
		keys, names, types = append(keys, d.Key), append(names, d.Filename), append(types, d.Type)
		objects, sizes = append(objects, d.Object), append(sizes, d.Size)
	}
	if _, err := q.Exec(ctx, `INSERT INTO provider_version_docs (account_id, version_id, key,
			filename, type, object_key, size)
		SELECT $1, $2, * FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::bigint[])`,
		acct, version, keys, names, types, objects, sizes); err != nil {
		return fail(err)
	}
	return replaced, nil
}

// Docs lists the documentation files of acct's version by key, in byte
// order whatever the database's collation.
func (s *Store) Docs(ctx context.Context, acct kernel.AccountID, version kernel.ULID) ([]port.ProviderDoc, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT key, filename, type, object_key, size
		FROM provider_version_docs WHERE account_id = $1 AND version_id = $2
		ORDER BY key COLLATE "C"`, acct, version)
	if err != nil {
		return nil, fmt.Errorf("registry: read provider version %s's documentation: %w", version, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (port.ProviderDoc, error) { return scanDoc(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: read provider version %s's documentation: %w", version, sql.Unavailable(err))
	}
	return out, nil
}

// Doc reads the documentation file key of acct's version.
func (s *Store) Doc(ctx context.Context, acct kernel.AccountID, version kernel.ULID, key string) (port.ProviderDoc, error) {
	d, err := scanDoc(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT key, filename, type, object_key, size
		FROM provider_version_docs WHERE account_id = $1 AND version_id = $2 AND key = $3`, acct, version, key))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return port.ProviderDoc{}, fmt.Errorf("%w: documentation file %q", port.ErrNotFound, key)
	case err != nil:
		return port.ProviderDoc{}, fmt.Errorf("registry: read documentation file %q of provider version %s: %w",
			key, version, sql.Unavailable(err))
	}
	return d, nil
}

// scanDoc reads a documentation file's columns.
func scanDoc(row pgx.Row) (port.ProviderDoc, error) {
	var d port.ProviderDoc
	err := row.Scan(&d.Key, &d.Filename, &d.Type, &d.Object, &d.Size)
	return d, err //nolint:wrapcheck // the caller names the read
}
