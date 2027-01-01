package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/trail"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

const trailColumns = `a.account_id, a.id, a.actor_username, a.actor_run, a.actor_run_stack, a.action, coalesce(a.operation, ''), a.event_type,
	a.affected_type, a.affected_id, a.affected_metadata, a.related_type, a.related_id, a.related_metadata,
	a.body, coalesce(a.remote_ip, ''), a.identity_ulid, coalesce(a.owner_login, ''), a.session_id, a.oauth_scopes, a.created_at`

func scanTrail(row pgx.Row, extra ...any) (kernel.AuditEntry, error) {
	var e kernel.AuditEntry
	var relatedType, relatedID *string
	var affected, related, body []byte
	err := row.Scan(append([]any{
		&e.AccountID, &e.ID, &e.Actor.Username, &e.Actor.Run, &e.Actor.Stack, &e.Action, &e.Operation, &e.EventType,
		&e.AffectedResource.Type, &e.AffectedResource.ID, &affected, &relatedType, &relatedID, &related,
		&body, &e.RemoteIP, &e.IdentityULID, &e.OwnerLogin, &e.SessionID, &e.OAuthScopes, &e.CreatedAt,
	}, extra...)...)
	e.AffectedResource.Metadata, e.Body = affected, body
	// The table holds both or neither.
	if relatedType != nil && relatedID != nil {
		e.RelatedResource = &kernel.AuditResource{Type: *relatedType, ID: *relatedID, Metadata: related}
	}
	return e, err //nolint:wrapcheck // each caller names its query
}

// trailColumn is the SQL of each of trail.Fields. A resource's ID is the one
// the API gives it, as the search answers it.
var trailColumn = map[string]sqlsearch.Column{
	"createdAt":              {Expr: "a.created_at", Cast: "timestamptz"},
	"action":                 {Expr: "a.action", Cast: "text", Text: true},
	"event_type":             {Expr: "a.event_type", Cast: "text"},
	"username":               {Expr: "a.actor_username", Cast: "text", Text: true},
	"affected_resource_type": {Expr: "a.affected_type", Cast: "text"},
	"affected_resource_id":   {Expr: "coalesce(a.affected_metadata->>'id', a.affected_id)", Cast: "text", Text: true},
	"related_resource_type":  {Expr: "coalesce(a.related_type, '')", Cast: "text"},
	"related_resource_id":    {Expr: "coalesce(a.related_metadata->>'id', a.related_id, '')", Cast: "text", Text: true},
}

// trailSearch is the audit_trail_entries table as trail.Fields search it. As
// for the inbox, the account's ID stands for an entry's space.
var trailSearch = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "audit-trail", From: "audit_trail_entries a", Select: trailColumns, Space: "a.account_id", ID: "a.id::text",
		Order: []search.Order{{Field: "createdAt", Desc: true}},
	}
	for _, field := range trail.Fields {
		c := trailColumn[field.Name]
		c.Field = field
		e.Columns = append(e.Columns, c)
	}
	return e
}()

func trailScope(account kernel.AccountID) sqlsearch.Scope {
	return sqlsearch.Scope{Where: "a.account_id = $1", Args: []any{account}, Reachable: []kernel.ULID{account.ULID}}
}

// SearchTrail reads a page of account's audit entries.
func (s *Store) SearchTrail(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[kernel.AuditEntry], error) {
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), trailSearch, trailScope(account), in, scanTrail)
	if err != nil {
		return out, fmt.Errorf("search the audit trail: %w", err)
	}
	return out, nil
}

// SuggestTrail lists the values account's audit entries hold.
func (s *Store) SuggestTrail(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error) {
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), trailSearch, trailScope(account), in)
	if err != nil {
		return out, fmt.Errorf("suggest audit trail values: %w", err)
	}
	return out, nil
}

// PruneTrail deletes at most limit entries recorded before before from each
// of the accounts' and the organizations' trails and of the run state changes
// still to be shipped, and answers the largest count.
func (s *Store) PruneTrail(ctx context.Context, before time.Time, limit int) (int64, error) {
	var most int64
	for _, table := range []string{"audit_trail_entries", "organization_audit_trail_entries", "audit_run_state_changes"} {
		tag, err := tx.Q(ctx, s.db).Exec(ctx, `
WITH old AS (
    SELECT ctid FROM `+table+` WHERE created_at < $1
    ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED)
DELETE FROM `+table+` a USING old WHERE a.ctid = old.ctid`, before, limit)
		if err != nil {
			return 0, fmt.Errorf("prune %s: %w", table, sql.Unavailable(err))
		}
		most = max(most, tag.RowsAffected())
	}
	return most, nil
}

var _ trail.Store = (*Store)(nil)
