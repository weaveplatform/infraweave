package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

var _ stack.UserStore = (*Store)(nil)

// userColumn is the SQL of each of stack.UserFields over userSearch's
// rows. A space orders by the space's ID, since the tree's slugs belong
// to the access domain.
var userColumn = map[string]sqlsearch.Column{
	"isModule": {Expr: "u.is_module", Cast: "boolean"},
	"label":    {Expr: "u.labels", Many: true, Text: true},
	"name":     {Expr: "u.name", Cast: "text", Text: true},
	"slug":     {Expr: "u.slug", Cast: "text", Text: true},
	"space":    {Expr: "u.space_id", Cast: "uuid", SpaceTree: true},
}

// userSearch is the stacks that select a pool and the modules the scope
// hands in, as stack.UserFields search them in one order, so one cursor
// pages through both. $2 is a private pool, NULL for the public pool,
// which a stack that names no private pool selects. The modules arrive as
// $3, a JSON array, because their rows belong to the registry, which this
// domain does not read. Stack and module slugs are unique only within
// their kind, so the tie-breaker marks a module's.
var userSearch = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "pool-users",
		From: `(SELECT s.slug, s.name, s.space_id, false AS is_module,
				ARRAY(SELECT l.label FROM stack_labels l
					WHERE l.account_id = s.account_id AND l.stack_id = s.id) AS labels
			FROM stacks s
			WHERE s.account_id = $1 AND (s.worker_pool_id = $2::uuid
				OR $2::uuid IS NULL AND s.worker_pool_id IS NULL)
			UNION ALL
			SELECT m.slug, m.name, m."spaceId", true, m.labels
			FROM jsonb_to_recordset($3::jsonb) AS m(slug text, name text, "spaceId" uuid, labels text[])
		) u`,
		Select: "u.slug, u.name, u.space_id, u.is_module", Space: "u.space_id",
		ID:    "(u.slug || CASE WHEN u.is_module THEN ' module' ELSE '' END)",
		Order: []search.Order{{Field: "slug"}},
	}
	for _, f := range stack.UserFields {
		c := userColumn[f.Name]
		c.Field = f
		e.Columns = append(e.Columns, c)
	}
	return e
}()

// usersScope is scope as the search of acct's stacks that select u's pool
// reads it.
func usersScope(acct kernel.AccountID, u stack.Users, scope stack.Scope) (sqlsearch.Scope, error) {
	spaces := make([]sqlsearch.SpaceNode, len(scope.Spaces))
	for i, n := range scope.Spaces {
		spaces[i] = sqlsearch.SpaceNode{Space: n.ID, Parent: n.Parent, ID: n.Slug, Display: n.Name}
	}
	type moduleRow struct {
		Slug   string   `json:"slug"`
		Name   string   `json:"name"`
		Space  string   `json:"spaceId"`
		Labels []string `json:"labels"`
	}
	rows := make([]moduleRow, len(u.Modules))
	for i, m := range u.Modules {
		rows[i] = moduleRow{Slug: m.Slug, Name: m.Name, Space: m.Space.UUID(), Labels: m.Labels}
		if rows[i].Labels == nil {
			rows[i].Labels = []string{}
		}
	}
	modules, err := json.Marshal(rows)
	if err != nil {
		return sqlsearch.Scope{}, fmt.Errorf("stacks: encode the pool's modules: %w", err)
	}
	return sqlsearch.Scope{
		Args:      []any{acct, u.Pool, string(modules)},
		Reachable: scope.Reachable,
		Spaces:    spaces,
	}, nil
}

// SearchUsers reads a page of acct's stacks in the scope that select u's
// pool, and of u's modules, that in keeps.
func (s *Store) SearchUsers(ctx context.Context, acct kernel.AccountID, u stack.Users, in search.Input, scope stack.Scope) (search.Result[stacksapi.User], error) {
	sc, err := usersScope(acct, u, scope)
	if err != nil {
		return search.Result[stacksapi.User]{}, err
	}
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), userSearch, sc, in,
		func(row pgx.Row, extra ...any) (stacksapi.User, error) {
			var got stacksapi.User
			err := row.Scan(append([]any{&got.Slug, &got.Name, &got.Space, &got.IsModule}, extra...)...)
			return got, err //nolint:wrapcheck // Find names the read
		})
	if err != nil {
		return out, fmt.Errorf("stacks: %w", err)
	}
	return out, nil
}

// SuggestUsers lists the values acct's stacks in the scope that select
// u's pool, and u's modules, that in keeps hold.
func (s *Store) SuggestUsers(ctx context.Context, acct kernel.AccountID, u stack.Users, in search.SuggestionsInput, scope stack.Scope) (search.Suggestions, error) {
	sc, err := usersScope(acct, u, scope)
	if err != nil {
		return search.Suggestions{}, err
	}
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), userSearch, sc, in)
	if err != nil {
		return out, fmt.Errorf("stacks: %w", err)
	}
	return out, nil
}

// PoolUsers lists acct's stacks in reachable that name each of pools, by
// slug.
func (s *Store) PoolUsers(ctx context.Context, acct kernel.AccountID, pools, reachable []kernel.ULID) (map[kernel.ULID][]workersapi.PoolUser, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT worker_pool_id, slug, name, space_id FROM stacks
		WHERE account_id = $1 AND worker_pool_id = ANY($2) AND space_id = ANY($3)
		ORDER BY worker_pool_id, slug`, acct, pools, reachable)
	if err != nil {
		return nil, fmt.Errorf("stacks: read the pools' stacks: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID][]workersapi.PoolUser{}
	var (
		pool kernel.ULID
		u    workersapi.PoolUser
	)
	if _, err := pgx.ForEachRow(rows, []any{&pool, &u.Slug, &u.Name, &u.Space}, func() error {
		out[pool] = append(out[pool], u)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("stacks: read the pools' stacks: %w", sql.Unavailable(err))
	}
	return out, nil
}

// CountPublicUsers counts acct's stacks in reachable that name no private
// pool.
func (s *Store) CountPublicUsers(ctx context.Context, acct kernel.AccountID, reachable []kernel.ULID) (int, error) {
	var n int
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(*) FROM stacks
		WHERE account_id = $1 AND worker_pool_id IS NULL AND space_id = ANY($2)`,
		acct, reachable).Scan(&n); err != nil {
		return 0, fmt.Errorf("stacks: count the public pool's stacks: %w", sql.Unavailable(err))
	}
	return n, nil
}
