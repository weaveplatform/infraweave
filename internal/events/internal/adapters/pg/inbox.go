package pg

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/inbox"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	sqlsearch "github.com/weaveplatform/infraweave/internal/platform/sql/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

const inboxColumns = `n.account_id, n.id, n.type, n.target, n.component_id, n.severity, n.title, n.body, n.grouping_key,
	n.occurrences_count, n.created_at, n.last_occurrence_at, n.dismissed`

func scanEntry(row pgx.Row, extra ...any) (inbox.Entry, error) {
	var e inbox.Entry
	var component *kernel.ULID
	err := row.Scan(append([]any{
		&e.Account, &e.ID, &e.Type, &e.Target, &component, &e.Severity, &e.Title, &e.Body, &e.GroupingKey,
		&e.Occurrences, &e.CreatedAt, &e.LastOccurrenceAt, &e.Dismissed,
	}, extra...)...)
	if component != nil {
		e.Component = *component
	}
	return e, err //nolint:wrapcheck // each caller names its query
}

// Record inserts e or, when notifications_open holds its problem and text
// already, counts it there. The conflict takes the entry's row lock, so of
// two servers the second counts on what the first committed.
func (s *Store) Record(ctx context.Context, e inbox.Entry) (inbox.Entry, error) {
	if !tx.In(ctx) {
		return inbox.Entry{}, queue.ErrNoTransaction
	}
	out, err := scanEntry(tx.Q(ctx, s.db).QueryRow(ctx, `
INSERT INTO notifications AS n (account_id, id, type, target, component_id, severity, title, body, text_hash, grouping_key, created_at, last_occurrence_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (account_id, target, grouping_key, text_hash) WHERE NOT dismissed DO UPDATE
SET occurrences_count = n.occurrences_count + 1, last_occurrence_at = greatest(n.last_occurrence_at, excluded.last_occurrence_at)
RETURNING `+inboxColumns,
		e.Account, e.ID, string(e.Type), e.Target, optional(e.Component), string(e.Severity), e.Title, e.Body, e.Text(), e.GroupingKey,
		e.CreatedAt, e.LastOccurrenceAt))
	if err != nil {
		return inbox.Entry{}, fmt.Errorf("record a notification: %w", sql.Unavailable(err))
	}
	return out, nil
}

// inboxColumn is the SQL of each of inbox.Fields.
var inboxColumn = map[string]sqlsearch.Column{
	"title":            {Expr: "n.title", Cast: "text", Text: true},
	"body":             {Expr: "n.body", Cast: "text", Text: true},
	"target":           {Expr: "n.target", Cast: "text", Text: true},
	"groupingKey":      {Expr: "n.grouping_key", Cast: "text"},
	"severity":         {Expr: "n.severity", Cast: "text"},
	"type":             {Expr: "n.type", Cast: "text"},
	"dismissed":        {Expr: "n.dismissed", Cast: "boolean"},
	"timestamp":        {Expr: "n.created_at", Cast: "timestamptz"},
	"lastOccurrenceAt": {Expr: "n.last_occurrence_at", Cast: "timestamptz"},
}

// inboxSearch is the notifications table as inbox.Fields search it. An
// entry belongs to its account and to no space, so the account's top space,
// which has the account's ID, stands for one.
var inboxSearch = func() sqlsearch.Entity {
	e := sqlsearch.Entity{
		List: "notifications", From: "notifications n", Select: inboxColumns, Space: "n.account_id", ID: "n.id::text",
		Order: []search.Order{{Field: "lastOccurrenceAt", Desc: true}},
	}
	for _, field := range inbox.Fields {
		c := inboxColumn[field.Name]
		c.Field = field
		e.Columns = append(e.Columns, c)
	}
	return e
}()

func inboxScope(account kernel.AccountID) sqlsearch.Scope {
	return sqlsearch.Scope{Where: "n.account_id = $1", Args: []any{account}, Reachable: []kernel.ULID{account.ULID}}
}

// SearchInbox reads a page of account's entries.
func (s *Store) SearchInbox(ctx context.Context, account kernel.AccountID, in search.Input) (search.Result[inbox.Entry], error) {
	out, err := sqlsearch.Find(ctx, tx.Q(ctx, s.db), inboxSearch, inboxScope(account), in, scanEntry)
	if err != nil {
		return out, fmt.Errorf("search notifications: %w", err)
	}
	return out, nil
}

// SuggestInbox lists the values account's entries hold.
func (s *Store) SuggestInbox(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput) (search.Suggestions, error) {
	out, err := sqlsearch.Suggest(ctx, tx.Q(ctx, s.db), inboxSearch, inboxScope(account), in)
	if err != nil {
		return out, fmt.Errorf("suggest notifications: %w", err)
	}
	return out, nil
}

// CountOpen counts account's open entries.
func (s *Store) CountOpen(ctx context.Context, account kernel.AccountID) (int64, error) {
	var n int64
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(*) FROM notifications WHERE account_id = $1 AND NOT dismissed`, account).Scan(&n); err != nil {
		return 0, fmt.Errorf("count notifications: %w", sql.Unavailable(err))
	}
	return n, nil
}

// CountOf counts account's open entries by component.
func (s *Store) CountOf(ctx context.Context, account kernel.AccountID, components []kernel.ULID) (map[kernel.ULID]int64, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT component_id, count(*) FROM notifications
WHERE account_id = $1 AND component_id = ANY($2) AND NOT dismissed GROUP BY component_id`, account, components)
	if err != nil {
		return nil, fmt.Errorf("count notifications by component: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID]int64{}
	var component kernel.ULID
	var n int64
	if _, err := pgx.ForEachRow(rows, []any{&component, &n}, func() error {
		out[component] = n
		return nil
	}); err != nil {
		return nil, fmt.Errorf("count notifications by component: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Dismiss closes the open entries which names and answers them, oldest
// first.
func (s *Store) Dismiss(ctx context.Context, account kernel.AccountID, which inbox.Which) ([]inbox.Entry, error) {
	if !tx.In(ctx) {
		return nil, queue.ErrNoTransaction
	}
	condition, value := "n.grouping_key = $2", any(which.Group)
	if which.IDs != nil {
		condition, value = "n.id = ANY($2)", which.IDs
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `UPDATE notifications n SET dismissed = true
WHERE n.account_id = $1 AND NOT n.dismissed AND `+condition+` RETURNING `+inboxColumns, account, value)
	if err != nil {
		return nil, fmt.Errorf("dismiss notifications: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (inbox.Entry, error) { return scanEntry(row) })
	if err != nil {
		return nil, fmt.Errorf("dismiss notifications: %w", sql.Unavailable(err))
	}
	slices.SortFunc(out, func(a, b inbox.Entry) int { return slices.Compare(a.ID[:], b.ID[:]) })
	return out, nil
}

// DismissAll closes account's open entries and answers how many.
func (s *Store) DismissAll(ctx context.Context, account kernel.AccountID) (int64, error) {
	if !tx.In(ctx) {
		return 0, queue.ErrNoTransaction
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE notifications SET dismissed = true WHERE account_id = $1 AND NOT dismissed`, account)
	if err != nil {
		return 0, fmt.Errorf("dismiss every notification: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected(), nil
}

// Audit records e in the caller's transaction.
func (*Store) Audit(ctx context.Context, e kernel.AuditEntry) error {
	_, err := audit.Record(ctx, e)
	return err //nolint:wrapcheck // names the action
}

// PruneInbox deletes at most limit entries last seen before before.
func (s *Store) PruneInbox(ctx context.Context, before time.Time, limit int) (int64, error) {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `
WITH old AS (
    SELECT ctid FROM notifications WHERE last_occurrence_at < $1
    ORDER BY last_occurrence_at LIMIT $2 FOR UPDATE SKIP LOCKED)
DELETE FROM notifications n USING old WHERE n.ctid = old.ctid`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("prune notifications: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected(), nil
}

var _ inbox.Store = (*Store)(nil)
