package pg

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Due lists the lines with something after their cursor, or that may have
// once it has a place.
func (s *Store) Due(ctx context.Context, now time.Time) ([]shipping.Line, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `
SELECT c.account_id, c.receiver_id, c.kind FROM audit_ship_cursors c
WHERE NOT c.held AND (c.retry_at IS NULL OR c.retry_at <= $1) AND (
    EXISTS (SELECT FROM audit_trail_entries a WHERE a.account_id = c.account_id AND a.position IS NULL)
    OR EXISTS (SELECT FROM audit_trail_entries a WHERE a.account_id = c.account_id AND a.position > c.position)
    OR c.kind = 'webhook' AND (
        EXISTS (SELECT FROM audit_run_state_changes r WHERE r.account_id = c.account_id AND r.position IS NULL)
        OR EXISTS (SELECT FROM audit_run_state_changes r WHERE r.account_id = c.account_id AND r.position > c.position)))
ORDER BY c.account_id, c.receiver_id`, now)
	if err != nil {
		return nil, fmt.Errorf("list the audit trails to ship: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[shipping.Line])
	if err != nil {
		return nil, fmt.Errorf("list the audit trails to ship: %w", sql.Unavailable(err))
	}
	return out, nil
}

// Cursor reads l's cursor.
func (s *Store) Cursor(ctx context.Context, l shipping.Line) (shipping.Cursor, bool, error) {
	var c shipping.Cursor
	var retry *time.Time
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT position, attempts, retry_at FROM audit_ship_cursors WHERE account_id = $1 AND receiver_id = $2 AND NOT held`,
		l.Account, l.Receiver).Scan(&c.Position, &c.Attempts, &retry)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("read an audit trail's cursor: %w", sql.Unavailable(err))
	}
	if retry != nil {
		c.RetryAt = *retry
	}
	return c, true, nil
}

// Place gives positions under a lock of the account. The next holder gets the
// lock once these are committed, so a reader that sees a position also sees
// every lower one.
func (s *Store) Place(ctx context.Context, account kernel.AccountID) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	// The lock is a statement of its own: the next one reads what its last
	// holder committed.
	if err := s.write(ctx, "lock the order of an audit trail", `SELECT pg_advisory_xact_lock(hashtext('audit_positions'), hashtext($1::uuid::text))`, account); err != nil {
		return err
	}
	return s.write(ctx, "place the entries of an audit trail", `
WITH placed AS (
    SELECT o.run, o.id, nextval('audit_positions') AS position FROM (
        SELECT false AS run, id, created_at FROM audit_trail_entries WHERE account_id = $1 AND position IS NULL
        UNION ALL
        SELECT true, id, created_at FROM audit_run_state_changes WHERE account_id = $1 AND position IS NULL
        ORDER BY created_at, id) o),
entries AS (
    UPDATE audit_trail_entries a SET position = p.position FROM placed p WHERE NOT p.run AND a.account_id = $1 AND a.id = p.id)
UPDATE audit_run_state_changes r SET position = p.position FROM placed p WHERE p.run AND r.account_id = $1 AND r.id = p.id`, account)
}

// Items reads both tables up to limit and merges them.
func (s *Store) Items(ctx context.Context, account kernel.AccountID, after int64, runs bool, limit int) ([]shipping.Item, error) {
	fail := func(err error) ([]shipping.Item, error) {
		return nil, fmt.Errorf("read an audit trail to ship: %w", sql.Unavailable(err))
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT `+trailColumns+`, a.position FROM audit_trail_entries a
WHERE a.account_id = $1 AND a.position > $2 ORDER BY a.position LIMIT $3`, account, after, limit)
	if err != nil {
		return fail(err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (shipping.Item, error) {
		var position int64
		e, err := scanTrail(row, &position)
		return shipping.Item{Position: position, ID: e.ID, At: e.CreatedAt, Entry: &e}, err
	})
	if err != nil {
		return fail(err)
	}
	if !runs {
		return out, nil
	}
	if rows, err = tx.Q(ctx, s.db).Query(ctx, `SELECT position, id, created_at, payload FROM audit_run_state_changes
WHERE account_id = $1 AND position > $2 ORDER BY position LIMIT $3`, account, after, limit); err != nil {
		return fail(err)
	}
	changes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (shipping.Item, error) {
		var item shipping.Item
		var payload []byte
		err := row.Scan(&item.Position, &item.ID, &item.At, &payload)
		item.Run = json.RawMessage(payload)
		return item, err //nolint:wrapcheck // fail names the query
	})
	if err != nil {
		return fail(err)
	}
	out = append(out, changes...)
	slices.SortFunc(out, func(a, b shipping.Item) int { return cmp.Compare(a.Position, b.Position) })
	return out[:min(len(out), limit)], nil
}

// Advance moves l's cursor, and deletes the run state changes it passes: no
// other receiver reads them.
func (s *Store) Advance(ctx context.Context, l shipping.Line, from, to int64) (bool, error) {
	moved, err := s.move(ctx, `UPDATE audit_ship_cursors SET position = $4, attempts = 0, retry_at = NULL
WHERE account_id = $1 AND receiver_id = $2 AND position = $3`, l.Account, l.Receiver, from, to)
	if err != nil || !moved || l.Kind != shipping.ToWebhook {
		return moved, err
	}
	return true, s.write(ctx, "delete shipped run state changes",
		`DELETE FROM audit_run_state_changes WHERE account_id = $1 AND position <= $2`, l.Account, to)
}

// Defer records a failed attempt of l.
func (s *Store) Defer(ctx context.Context, l shipping.Line, from int64, attempts int, until time.Time) (bool, error) {
	return s.move(ctx, `UPDATE audit_ship_cursors SET attempts = $4, retry_at = $5
WHERE account_id = $1 AND receiver_id = $2 AND position = $3`, l.Account, l.Receiver, from, attempts, until)
}

func (s *Store) move(ctx context.Context, query string, args ...any) (bool, error) {
	if !tx.In(ctx) {
		return false, queue.ErrNoTransaction
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("move an audit trail's cursor: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected() != 0, nil
}

// AuditWebhook reads account's audit webhook.
func (s *Store) AuditWebhook(ctx context.Context, account kernel.AccountID, lock webhooks.Lock) (webhooks.Webhook, error) {
	if lock == webhooks.Update {
		if err := s.write(ctx, "lock an audit webhook", `SELECT pg_advisory_xact_lock(hashtext('audit_webhook'), hashtext($1::uuid::text))`, account); err != nil {
			return webhooks.Webhook{}, err
		}
	}
	return s.webhook(ctx, "audit", lock, `w.account_id = $1 AND w.kind = 'audit'`, account)
}

// StartAudit sets w's cursor behind everything the transaction sees.
func (s *Store) StartAudit(ctx context.Context, w webhooks.Webhook) error {
	return s.StartLine(ctx, shipping.Line{Account: w.Account, Receiver: w.ID, Kind: shipping.ToWebhook})
}

// StartLine sets l's cursor behind everything the transaction sees.
func (s *Store) StartLine(ctx context.Context, l shipping.Line) error {
	if err := s.Place(ctx, l.Account); err != nil {
		return err
	}
	return s.write(ctx, "start an audit trail's cursor", `
INSERT INTO audit_ship_cursors (account_id, receiver_id, kind, position) VALUES ($1, $2, $3, greatest(
    (SELECT max(position) FROM audit_trail_entries WHERE account_id = $1),
    (SELECT max(position) FROM audit_run_state_changes WHERE account_id = $1), 0))
ON CONFLICT (account_id, receiver_id) DO UPDATE SET position = excluded.position, attempts = 0, retry_at = NULL, held = false`, l.Account, l.Receiver, l.Kind)
}

// HoldLine keeps l's cursor where it is, for nothing to be sent, or lets go of
// it. The attempts at what follows start afresh.
func (s *Store) HoldLine(ctx context.Context, l shipping.Line, held bool) error {
	return s.write(ctx, "hold an audit trail's cursor", `UPDATE audit_ship_cursors SET held = $3, attempts = 0, retry_at = NULL
WHERE account_id = $1 AND receiver_id = $2`, l.Account, l.Receiver, held)
}

// StopAudit deletes w's cursor and the run state changes that waited for it.
func (s *Store) StopAudit(ctx context.Context, w webhooks.Webhook) error {
	if err := s.write(ctx, "end an audit trail's cursor", `DELETE FROM audit_ship_cursors WHERE account_id = $1 AND receiver_id = $2`, w.Account, w.ID); err != nil {
		return err
	}
	return s.write(ctx, "delete an audit webhook's run state changes", `DELETE FROM audit_run_state_changes WHERE account_id = $1`, w.Account)
}

// RetryAudit forgets the failed attempts at w, and the run state changes once
// it no longer takes them.
func (s *Store) RetryAudit(ctx context.Context, w webhooks.Webhook) error {
	if err := s.write(ctx, "reset an audit trail's cursor", `UPDATE audit_ship_cursors SET attempts = 0, retry_at = NULL
WHERE account_id = $1 AND receiver_id = $2`, w.Account, w.ID); err != nil || w.Runs {
		return err
	}
	return s.write(ctx, "delete an audit webhook's run state changes", `DELETE FROM audit_run_state_changes WHERE account_id = $1`, w.Account)
}

// wantsRuns is an account's audit webhook that takes run state changes.
const wantsRuns = `SELECT FROM webhooks WHERE account_id = $1 AND kind = 'audit' AND enabled AND include_runs`

// WantsRuns reports whether account has such a webhook.
func (s *Store) WantsRuns(ctx context.Context, account kernel.AccountID) (bool, error) {
	var wants bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (`+wantsRuns+`)`, account).Scan(&wants); err != nil {
		return false, fmt.Errorf("read whether an audit webhook includes runs: %w", sql.Unavailable(err))
	}
	return wants, nil
}

// KeepRun inserts item unless the webhook that wanted it is gone or has it.
func (s *Store) KeepRun(ctx context.Context, account kernel.AccountID, item shipping.Item) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO audit_run_state_changes (account_id, id, payload, created_at)
SELECT $1, $2, $3, $4 WHERE EXISTS (`+wantsRuns+`) ON CONFLICT DO NOTHING`, account, item.ID, item.Run, item.At); err != nil {
		return fmt.Errorf("keep a run's state change for the audit webhook: %w", sql.Unavailable(err))
	}
	return nil
}

var (
	_ shipping.Store      = (*Store)(nil)
	_ shipping.Hooks      = (*Store)(nil)
	_ webhooks.AuditStore = (*Store)(nil)
)
