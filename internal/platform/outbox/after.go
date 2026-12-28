package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Place is a fanned out event's place among its account's. A reader that
// goes on after a place it read misses no event and reads none twice.
type Place struct {
	ID       kernel.ULID
	Position int64
}

// Placed is an event with its place.
type Placed struct {
	Event
	Position int64
}

// Match selects the events of a kind whose document contains Document, as
// PostgreSQL's @> reads it.
type Match struct {
	Kind     string
	Document json.RawMessage
}

// Head is the place of the account's last fanned out event, zero when none is
// stored.
func (o *Outbox) Head(ctx context.Context, account kernel.ULID) (Place, error) {
	var p Place
	err := tx.Q(ctx, o.db).QueryRow(ctx, `SELECT id, position FROM events
WHERE account_id = $1 AND position IS NOT NULL ORDER BY position DESC LIMIT 1`, account).Scan(&p.ID, &p.Position)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Place{}, fmt.Errorf("read the last event: %w", sql.Unavailable(err))
	}
	return p, nil
}

// Locate is the place of the account's event id, and false when it is not
// stored or not fanned out.
func (o *Outbox) Locate(ctx context.Context, account, id kernel.ULID) (Place, bool, error) {
	p := Place{ID: id}
	err := tx.Q(ctx, o.db).QueryRow(ctx, `SELECT position FROM events
WHERE account_id = $1 AND id = $2 AND position IS NOT NULL`, account, id).Scan(&p.Position)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Place{}, false, nil
	case err != nil:
		return Place{}, false, fmt.Errorf("locate event %s: %w", id, sql.Unavailable(err))
	}
	return p, true, nil
}

// After reads up to limit events of the account after a place that one of
// matches selects, in order, and the place it read to: the last event's when
// there may be more, or else the account's last.
func (o *Outbox) After(ctx context.Context, account kernel.ULID, after Place, matches []Match, limit int) ([]Placed, Place, error) {
	// Every event up to the head is visible to the statement after it,
	// matching or not, so the reader need not scan them again.
	head, err := o.Head(ctx, account)
	if err != nil || head.Position <= after.Position {
		return nil, after, err
	}
	kinds, documents := make([]string, len(matches)), make([]string, len(matches))
	for i, m := range matches {
		kinds[i], documents[i] = m.Kind, string(m.Document)
	}
	rows, err := tx.Q(ctx, o.db).Query(ctx, `
SELECT account_id, id, kind, schema_version, space, subject_kind, subject_id, sequence, occurred_at, document, position
FROM events e WHERE account_id = $1 AND position > $2 AND position <= $3
    AND EXISTS (SELECT 1 FROM unnest($4::text[], $5::jsonb[]) AS m (kind, document)
        WHERE m.kind = e.kind AND e.document @> m.document)
ORDER BY position LIMIT $6`, account, after.Position, head.Position, kinds, documents, limit)
	if err != nil {
		return nil, after, fmt.Errorf("read events: %w", sql.Unavailable(err))
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Placed, error) {
		var p Placed
		var err error
		p.Event, err = scan(row, &p.Position)
		return p, err
	})
	if err != nil {
		return nil, after, fmt.Errorf("read events: %w", sql.Unavailable(err))
	}
	if len(events) == limit {
		last := events[limit-1]
		return events, Place{ID: last.ID, Position: last.Position}, nil
	}
	return events, head, nil
}
