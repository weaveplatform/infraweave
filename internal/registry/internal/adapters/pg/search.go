package pg

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// folderPaths is a module's folder paths: its labels that start with
// folder:, less that prefix.
const folderPaths = `ARRAY(SELECT substr(l, 8) FROM unnest(m.labels) l WHERE starts_with(l, 'folder:'))`

// folderTree answers the folder paths of the account's modules that are
// the nodes %[1]s names or, when %[2]s is true, lie below one of them.
// $1 is the account, as searchScope's Where names it.
const folderTree = `SELECT substr(l, 8) FROM modules t CROSS JOIN LATERAL unnest(t.labels) l
	WHERE t.account_id = $1 AND starts_with(l, 'folder:')
	AND (substr(l, 8) = ANY(%[1]s::text[]) OR (%[2]s AND EXISTS (
		SELECT FROM unnest(%[1]s::text[]) n WHERE starts_with(substr(l, 8), n || '/'))))`

// folderNodes lists every folder of the modules in the spaces %[1]s
// names, and every folder that leads to one, as its path, its path again
// as its ID, its parent's path or NULL at a root, and its last segment,
// which it shows as.
const folderNodes = `SELECT DISTINCT p, p,
		CASE WHEN strpos(p, '/') > 0 THEN regexp_replace(p, '/[^/]*$', '') END,
		regexp_replace(p, '^.*/', '')
	FROM (SELECT array_to_string((string_to_array(substr(l, 8), '/'))[1:i], '/') AS p
		FROM modules t CROSS JOIN LATERAL unnest(t.labels) l
		CROSS JOIN LATERAL generate_series(1, cardinality(string_to_array(substr(l, 8), '/'))) i
		WHERE t.space_id = ANY(%[1]s::uuid[]) AND starts_with(l, 'folder:')) n
	ORDER BY 1`

// moduleColumn is the SQL of each of module.Fields. The account's space
// tree belongs to the access domain, so space reads it from the scope; a
// worker pool's name is the workers domain's, so workerPool reads it
// from the scope too.
var moduleColumn = map[string]sqlsearch.Column{
	"administrative": {Expr: "m.administrative", Cast: "boolean"},
	"branch":         {Expr: "m.branch", Cast: "text"},
	"commit":         {Expr: "left(m.tracked_commit, 7)"},
	"createdAt":      {Expr: "m.created_at", Cast: "timestamptz"},
	"enabled":        {Expr: "(NOT m.is_disabled)", Cast: "boolean"},
	"folder":         {Expr: folderPaths, Many: true, Tree: folderTree, Nodes: folderNodes},
	"integration":    {Expr: "m.vcs_integration_id"},
	"label":          {Expr: "m.labels", Many: true, Text: true},
	"moduleProvider": {Expr: "m.terraform_provider", Cast: "text"},
	"name":           {Expr: "m.name", Cast: "text", Text: true},
	"projectRoot":    {Expr: "coalesce(m.project_root, '')", Cast: "text"},
	"provider":       {Expr: "m.provider"},
	"repository":     {Expr: "m.repository", Cast: "text", Text: true},
	"role": {Expr: `CASE WHEN m.space_id = ANY($2::uuid[]) THEN 'SPACE_ADMIN'
		WHEN m.space_id = ANY($3::uuid[]) THEN 'SPACE_WRITE' ELSE 'SPACE_READ' END`},
	"slug":  {Expr: "m.slug", Cast: "text", Text: true},
	"space": {Expr: "m.space_id", Cast: "uuid", SpaceTree: true},
	"starred": {Expr: `EXISTS (SELECT 1 FROM module_stars st WHERE st.account_id = m.account_id
		AND st.module_id = m.id AND st.actor_kind = $6 AND st.actor_id = $7)`, Cast: "boolean"},
	"synced":     {Expr: "true"},
	"tag":        {Expr: "''::text", Cast: "text"},
	"workerPool": {Expr: poolName, Cast: "text"},
}

// PublicPool is the name a module that names no worker pool answers for
// the workerPool field: its runs take the public pool.
const PublicPool = "Public Worker Pool"

// poolName is the name of a module's worker pool, read from the pool IDs
// and names the scope passes as $4 and $5: the pools are the workers
// domain's rows. A pool the scope does not name matches no name.
const poolName = `CASE WHEN m.worker_pool_id IS NULL THEN '` + PublicPool + `'
	ELSE coalesce((SELECT p.name FROM unnest($4::uuid[], $5::text[]) AS p(id, name)
		WHERE p.id = m.worker_pool_id), '') END`

// moduleSearch is the modules table as module.Fields search it.
var moduleSearch = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "modules", From: "modules m", Select: columns, Space: "m.space_id", ID: "m.slug",
		Order: []search.Order{{Field: "slug"}},
	}
	for _, f := range module.Fields {
		c := moduleColumn[f.Name]
		c.Field = f
		e.Columns = append(e.Columns, c)
	}
	return e
}()

// searchScope is scope as the search of acct's modules reads it: $1 the
// account, $2 and $3 the spaces the role field reads, $4 and $5 the
// pools' IDs and names and $6 and $7 the caller, whose stars starred
// reads. Where names $2 and
// $3 too, since PostgreSQL refuses a parameter no query names, as one
// that reads no role would leave them.
func searchScope(acct kernel.AccountID, scope port.Scope) sqlsearch.Scope {
	spaces := make([]sqlsearch.SpaceNode, len(scope.Spaces))
	for i, n := range scope.Spaces {
		spaces[i] = sqlsearch.SpaceNode{Space: n.ID, Parent: n.Parent, ID: n.Slug, Display: n.Name}
	}
	ids, names := make([]kernel.ULID, len(scope.Pools)), make([]string, len(scope.Pools))
	for i, p := range scope.Pools {
		ids[i], names[i] = p.ID, p.Name
	}
	// PostgreSQL refuses a parameter no statement names, so Where names
	// the six that only some fields read.
	return sqlsearch.Scope{
		Where: "m.account_id = $1 AND $2::uuid[] IS NOT NULL AND $3::uuid[] IS NOT NULL" +
			" AND $4::uuid[] IS NOT NULL AND $5::text[] IS NOT NULL" +
			" AND $6::text IS NOT NULL AND $7::uuid IS NOT NULL",
		Args: []any{
			acct, nonNil(scope.Admin), nonNil(scope.Write), ids, names,
			string(scope.Actor.Kind), scope.Actor.ID,
		},
		Reachable: scope.Reachable,
		Spaces:    spaces,
	}
}

func nonNil(ids []kernel.ULID) []kernel.ULID {
	if ids == nil {
		return []kernel.ULID{}
	}
	return ids
}

// Search reads a page of acct's modules in the scope that in keeps.
func (s *Store) Search(ctx context.Context, acct kernel.AccountID, in search.Input, scope port.Scope) (search.Result[port.Module], error) {
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), moduleSearch, searchScope(acct, scope), in, scan)
	if err != nil {
		return out, fmt.Errorf("registry: %w", err)
	}
	return out, nil
}

// Suggest lists the values acct's modules in the scope that in keeps
// hold.
func (s *Store) Suggest(ctx context.Context, acct kernel.AccountID, in search.SuggestionsInput, scope port.Scope) (search.Suggestions, error) {
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), moduleSearch, searchScope(acct, scope), in)
	if err != nil {
		return out, fmt.Errorf("registry: %w", err)
	}
	return out, nil
}
