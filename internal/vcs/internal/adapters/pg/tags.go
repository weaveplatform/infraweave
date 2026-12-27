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
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/tags"
)

var _ tags.Store = (*Store)(nil)

func tagsError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("vcs: repository tags: %w", sql.Unavailable(err))
}

// flag is whether the statement answered a row, and the flag in it.
func flag(row pgx.Row) (bool, error) {
	var set bool
	err := row.Scan(&set)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return set, tagsError(err)
}

// UseTags implements tags.Store. It selects from the integration, so a
// listing for one deleted meanwhile is no foreign key failure.
func (s *Store) UseTags(ctx context.Context, k tags.Key, due time.Time) (bool, error) {
	return flag(tx.Q(ctx, s.db).QueryRow(ctx, `INSERT INTO vcs_repository_tags(account_id,integration_id,namespace,name,due_at)
 SELECT account_id,id,$3,$4,$5 FROM vcs_integrations WHERE account_id=$1 AND id=$2
 ON CONFLICT(account_id,integration_id,namespace,name) DO UPDATE SET due_at=EXCLUDED.due_at
 WHERE vcs_repository_tags.listed_at IS NULL RETURNING true`, k.Account, k.Integration, k.Namespace, k.Name, due))
}

// HeldTags implements tags.Store.
func (s *Store) HeldTags(ctx context.Context, k tags.Key) ([]string, int64, bool, error) {
	var held []string
	var revision int64
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT tags,revision FROM vcs_repository_tags
 WHERE account_id=$1 AND integration_id=$2 AND namespace=$3 AND name=$4`, k.Account, k.Integration, k.Namespace, k.Name).Scan(&held, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, false, nil
	}
	return held, revision, err == nil, tagsError(err)
}

// PutTags implements tags.Store.
func (s *Store) PutTags(ctx context.Context, k tags.Key, revision int64, list []string, at, due time.Time) (bool, error) {
	if list == nil {
		list = []string{}
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE vcs_repository_tags SET tags=$6,listed_at=$7,due_at=$8
 WHERE account_id=$1 AND integration_id=$2 AND namespace=$3 AND name=$4 AND revision=$5`,
		k.Account, k.Integration, k.Namespace, k.Name, revision, list, at, due)
	return tag.RowsAffected() > 0, tagsError(err)
}

// PushTag implements tags.Store.
func (s *Store) PushTag(ctx context.Context, k tags.Key, name string, deleted bool, bound int) (int, bool, error) {
	var left int
	err := tx.Q(ctx, s.db).QueryRow(ctx, `UPDATE vcs_repository_tags SET revision=revision+1,
 tags=CASE WHEN $6::boolean THEN array_remove(tags,$5::text) ELSE (array_prepend($5::text,array_remove(tags,$5::text)))[1:$7::int] END
 WHERE account_id=$1 AND integration_id=$2 AND namespace=$3 AND name=$4 RETURNING cardinality(tags)`,
		k.Account, k.Integration, k.Namespace, k.Name, name, deleted, bound).Scan(&left)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return left, err == nil, tagsError(err)
}

// CopyTags implements tags.Store.
func (s *Store) CopyTags(ctx context.Context, k tags.Key, to stacksapi.VCSRepository) (bool, error) {
	return flag(tx.Q(ctx, s.db).QueryRow(ctx, `INSERT INTO vcs_repository_tags(account_id,integration_id,namespace,name,tags,listed_at,due_at)
 SELECT account_id,integration_id,$5,$6,tags,listed_at,due_at FROM vcs_repository_tags
 WHERE account_id=$1 AND integration_id=$2 AND namespace=$3 AND name=$4
 ON CONFLICT(account_id,integration_id,namespace,name) DO NOTHING RETURNING listed_at IS NULL`,
		k.Account, k.Integration, k.Namespace, k.Name, to.Namespace, to.Name))
}

// TagRepositories implements tags.Store.
func (s *Store) TagRepositories(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]tags.Repository, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT namespace,name,listed_at IS NOT NULL,due_at FROM vcs_repository_tags
 WHERE account_id=$1 AND integration_id=$2 ORDER BY namespace,name`, acct, integration)
	if err != nil {
		return nil, tagsError(err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (tags.Repository, error) {
		var r tags.Repository
		err := row.Scan(&r.Namespace, &r.Name, &r.Listed, &r.DueAt)
		return r, err //nolint:wrapcheck // the collecting caller names the read
	})
	return out, tagsError(err)
}

// DueTags implements tags.Store.
func (s *Store) DueTags(ctx context.Context, k tags.Key, due time.Time) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE vcs_repository_tags SET due_at=$5
 WHERE account_id=$1 AND integration_id=$2 AND namespace=$3 AND name=$4`, k.Account, k.Integration, k.Namespace, k.Name, due)
	return tagsError(err)
}

// DropTags implements tags.Store.
func (s *Store) DropTags(ctx context.Context, k tags.Key) error {
	_, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM vcs_repository_tags
 WHERE account_id=$1 AND integration_id=$2 AND namespace=$3 AND name=$4`, k.Account, k.Integration, k.Namespace, k.Name)
	return tagsError(err)
}

// TagIntegrations implements tags.Store.
func (s *Store) TagIntegrations(ctx context.Context, after kernel.ULID, limit int) ([]tags.IntegrationRef, error) {
	// A zero ULID's Valuer produces SQL NULL, which no id is after; its UUID
	// text is the first page's lower bound.
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT account_id,id FROM vcs_integrations WHERE id>$1 ORDER BY id LIMIT $2`, after.UUID(), limit)
	if err != nil {
		return nil, tagsError(err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (tags.IntegrationRef, error) {
		var r tags.IntegrationRef
		err := row.Scan(&r.Account, &r.ID)
		return r, err //nolint:wrapcheck // the collecting caller names the read
	})
	return out, tagsError(err)
}

// TagsOf implements tags.Store.
func (s *Store) TagsOf(ctx context.Context, acct kernel.AccountID, bindings []tags.Binding) (map[kernel.ULID][]string, error) {
	ids, integrations := make([]kernel.ULID, len(bindings)), make([]*kernel.ULID, len(bindings))
	providers, namespaces, names := make([]string, len(bindings)), make([]string, len(bindings)), make([]string, len(bindings))
	for i, b := range bindings {
		ids[i], integrations[i] = b.ID, b.Integration
		providers[i], namespaces[i], names[i] = b.Provider, b.Namespace, b.Name
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT b.id,t.tags
 FROM unnest($2::uuid[],$3::uuid[],$4::text[],$5::text[],$6::text[]) AS b(id,integration_id,provider,namespace,name)
 JOIN vcs_integrations i ON i.account_id=$1 AND i.provider=b.provider
  AND (i.id=b.integration_id OR (b.integration_id IS NULL AND i.is_default))
 JOIN vcs_repository_tags t ON (t.account_id,t.integration_id,t.namespace,t.name)=(i.account_id,i.id,b.namespace,b.name)`,
		acct, ids, integrations, providers, namespaces, names)
	if err != nil {
		return nil, tagsError(err)
	}
	out := map[kernel.ULID][]string{}
	var id kernel.ULID
	var list []string
	_, err = pgx.ForEachRow(rows, []any{&id, &list}, func() error {
		out[id], list = list, nil
		return nil
	})
	return out, tagsError(err)
}
