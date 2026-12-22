package pg

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// versionColumn is the SQL of each of version.Fields. number orders by
// number_order, whose bytes sort as semantic version precedence, and
// tests by test_count, the number of the version's test cases.
var versionColumn = map[string]sqlsearch.Column{
	"committedAt": {Expr: "(v.commit->>'timestamp')::timestamptz", Cast: "timestamptz"},
	"createdAt":   {Expr: "v.created_at", Cast: "timestamptz"},
	"createdBy":   {Expr: "coalesce(v.triggered_by, '')", Cast: "text"},
	"number":      {Expr: "v.number_order", Cast: "bytea"},
	"state":       {Expr: "v.state"},
	"tests":       {Expr: "v.test_count", Cast: "integer"},
}

// versionSearch is the module_versions table as version.Fields search
// it, newest first. A version's space is its module's, which the scope
// binds as $3, since the caller's read of the module was checked.
var versionSearch = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "module-versions", From: "module_versions v", Select: versionColumns,
		Space: "$3::uuid", ID: "v.id::text",
		Order: []search.Order{{Field: "createdAt", Desc: true}},
	}
	for _, f := range version.Fields {
		c := versionColumn[f.Name]
		c.Field = f
		e.Columns = append(e.Columns, c)
	}
	return e
}()

// versionScope is the versions of acct's module, which lives in space.
func versionScope(acct kernel.AccountID, module, space kernel.ULID) sqlsearch.Scope {
	return sqlsearch.Scope{
		Where:     "v.account_id = $1 AND v.module_id = $2",
		Args:      []any{acct, module, space},
		Reachable: []kernel.ULID{space},
	}
}

// SearchVersions reads a page of acct's module's versions that in keeps.
func (s *Store) SearchVersions(ctx context.Context, acct kernel.AccountID, module, space kernel.ULID, in search.Input) (search.Result[version.Version], error) {
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), versionSearch, versionScope(acct, module, space), in, scanVersion)
	if err != nil {
		return out, fmt.Errorf("registry: %w", err)
	}
	return out, nil
}

// SuggestVersions lists the values acct's module's versions that in
// keeps hold.
func (s *Store) SuggestVersions(ctx context.Context, acct kernel.AccountID, module, space kernel.ULID, in search.SuggestionsInput) (search.Suggestions, error) {
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), versionSearch, versionScope(acct, module, space), in)
	if err != nil {
		return out, fmt.Errorf("registry: %w", err)
	}
	return out, nil
}
