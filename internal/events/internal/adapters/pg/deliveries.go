package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// NamedEndpoint reads account's named webhook slug with its secrets.
func (s *Store) NamedEndpoint(ctx context.Context, account kernel.AccountID, slug string) (calling.Endpoint, error) {
	return s.endpoint(ctx, slug, `account_id = $1 AND slug = $2 AND kind = 'named'`, account, slug)
}

// OwnedEndpoint reads the webhook id of one of account's stacks or modules
// with its secrets.
func (s *Store) OwnedEndpoint(ctx context.Context, account kernel.AccountID, id kernel.ULID) (calling.Endpoint, error) {
	return s.endpoint(ctx, id.String(), `account_id = $1 AND id = $2 AND kind = 'stack'`, account, id)
}

// AuditEndpoint reads account's audit webhook with its secrets.
func (s *Store) AuditEndpoint(ctx context.Context, account kernel.AccountID) (calling.Endpoint, error) {
	return s.endpoint(ctx, "audit", `account_id = $1 AND kind = 'audit'`, account)
}

func (s *Store) endpoint(ctx context.Context, name, where string, args ...any) (calling.Endpoint, error) {
	var out calling.Endpoint
	var space *kernel.ULID
	var sealed []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT account_id, id, space_id, coalesce(slug, ''), endpoint, enabled, retry_on_failure, include_runs, secret_sealed FROM webhooks
WHERE `+where, args...).Scan(&out.Account, &out.ID, &space, &out.Slug, &out.URL, &out.Enabled, &out.Retry, &out.Runs, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return calling.Endpoint{}, fmt.Errorf("%w: %q", webhooks.ErrNotFound, name)
	}
	if err != nil {
		return calling.Endpoint{}, fmt.Errorf("read a webhook's endpoint: %w", sql.Unavailable(err))
	}
	if space != nil {
		out.Space = *space
	}
	if sealed != nil {
		secret, err := s.seal.OpenColumn(ctx, webhookSecret, []string{out.Account.UUID(), out.ID.UUID()}, sealed)
		if err != nil {
			return calling.Endpoint{}, fmt.Errorf("open a webhook's secret: %w", err)
		}
		out.Secret = &secret
	}
	out.Headers, err = s.secretHeaders(ctx, out.Account, out.ID)
	return out, err
}

func (s *Store) secretHeaders(ctx context.Context, account kernel.AccountID, webhook kernel.ULID) ([]webhooks.Header, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT name, value_sealed FROM webhook_secret_headers
WHERE account_id = $1 AND webhook_id = $2 ORDER BY name COLLATE "C"`, account, webhook)
	if err != nil {
		return nil, fmt.Errorf("read a webhook's headers: %w", sql.Unavailable(err))
	}
	type stored struct {
		Name   string
		Sealed []byte
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stored])
	if err != nil {
		return nil, fmt.Errorf("read a webhook's headers: %w", sql.Unavailable(err))
	}
	out := make([]webhooks.Header, 0, len(all))
	for _, h := range all {
		value, err := s.seal.OpenColumn(ctx, webhookHeader, []string{account.UUID(), webhook.UUID(), h.Name}, h.Sealed)
		if err != nil {
			return nil, fmt.Errorf("open a webhook's header: %w", err)
		}
		out = append(out, webhooks.Header{Name: h.Name, Value: value})
	}
	return out, nil
}

// Attempts counts the recorded attempts of delivery.
func (s *Store) Attempts(ctx context.Context, account kernel.AccountID, delivery kernel.ULID) (int, error) {
	var n int
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE account_id = $1 AND delivery_id = $2`,
		account, delivery).Scan(&n); err != nil {
		return 0, fmt.Errorf("count a delivery's attempts: %w", sql.Unavailable(err))
	}
	return n, nil
}

// RecordAttempt inserts a with its exchange sealed: a rule's headers and an
// endpoint's answer may hold what only the account should see.
func (s *Store) RecordAttempt(ctx context.Context, a calling.Attempt) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	plain, err := json.Marshal(a.Exchange)
	if err != nil {
		return fmt.Errorf("encode a webhook delivery: %w", err)
	}
	sealed, err := s.seal.SealColumn(ctx, webhookExchange, []string{a.Account.UUID(), a.ID.UUID()}, plain)
	if err != nil {
		return fmt.Errorf("seal a webhook delivery: %w", err)
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `
INSERT INTO webhook_deliveries (account_id, id, webhook_id, delivery_id, status, exchange_sealed, request_kept, response_kept, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		a.Account, a.ID, a.Webhook, a.Delivery, a.Status, sealed, a.RequestKept, a.ResponseKept, a.At); err != nil {
		return fmt.Errorf("record a webhook delivery: %w", sql.Unavailable(err))
	}
	return nil
}

// CountFailure locks the webhook before its count, in the order an update
// takes the two.
func (s *Store) CountFailure(ctx context.Context, account kernel.AccountID, webhook kernel.ULID) (int, error) {
	if !tx.In(ctx) {
		return 0, queue.ErrNoTransaction
	}
	var n int
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
WITH held AS (SELECT account_id, id FROM webhooks WHERE account_id = $1 AND id = $2 FOR UPDATE)
INSERT INTO webhook_failure_counts AS c (account_id, webhook_id, failures) SELECT account_id, id, 1 FROM held
ON CONFLICT (account_id, webhook_id) DO UPDATE SET failures = c.failures + 1 RETURNING failures`, account, webhook).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("count a webhook's failure: %w", sql.Unavailable(err))
	}
	return n, nil
}

// ClearFailures forgets webhook's failures.
func (s *Store) ClearFailures(ctx context.Context, account kernel.AccountID, webhook kernel.ULID) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM webhook_failure_counts WHERE account_id = $1 AND webhook_id = $2`, account, webhook); err != nil {
		return fmt.Errorf("clear a webhook's failures: %w", sql.Unavailable(err))
	}
	return nil
}

// SwitchOff disables webhook and forgets its failures.
func (s *Store) SwitchOff(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, at time.Time) (bool, error) {
	if !tx.In(ctx) {
		return false, queue.ErrNoTransaction
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE webhooks SET enabled = false, updated_at = $3, version = version + 1
WHERE account_id = $1 AND id = $2 AND enabled`, account, webhook, at)
	if err != nil {
		return false, fmt.Errorf("switch a webhook off: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected() != 0, s.ClearFailures(ctx, account, webhook)
}

var _ calling.Store = (*Store)(nil)

const attemptColumns = `account_id, id, webhook_id, delivery_id, status, request_kept, response_kept, created_at`

func scanAttempt(row pgx.Row, extra ...any) (calling.Attempt, error) {
	var a calling.Attempt
	err := row.Scan(append([]any{&a.Account, &a.ID, &a.Webhook, &a.Delivery, &a.Status, &a.RequestKept, &a.ResponseKept, &a.At}, extra...)...)
	return a, err //nolint:wrapcheck // each caller names its query
}

// attempts reads the attempts query answers.
func (s *Store) attempts(ctx context.Context, query string, args ...any) ([]calling.Attempt, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, query, args...)
	if err != nil {
		return nil, sql.Unavailable(err) //nolint:wrapcheck // each caller names its query
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (calling.Attempt, error) { return scanAttempt(row) })
	if err != nil {
		return nil, sql.Unavailable(err) //nolint:wrapcheck // as above
	}
	return out, nil
}

// ListAttempts reads webhook's attempts after a position, newest first.
func (s *Store) ListAttempts(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, after *kernel.Cursor[time.Time], limit int) ([]calling.Attempt, error) {
	query, args := `SELECT `+attemptColumns+` FROM webhook_deliveries WHERE account_id = $1 AND webhook_id = $2`, []any{account, webhook, limit}
	if after != nil {
		id, err := kernel.ParseULID(after.ID)
		if err != nil {
			return nil, fmt.Errorf("read a webhook's deliveries: %w", err)
		}
		query += ` AND (created_at, id) < ($4, $5)`
		args = append(args, after.Key, id)
	}
	out, err := s.attempts(ctx, query+` ORDER BY created_at DESC, id DESC LIMIT $3`, args...)
	if err != nil {
		return nil, fmt.Errorf("read a webhook's deliveries: %w", err)
	}
	return out, nil
}

// ReadAttempt reads one of webhook's attempts with its exchange.
func (s *Store) ReadAttempt(ctx context.Context, account kernel.AccountID, webhook, id kernel.ULID) (calling.Attempt, error) {
	var sealed []byte
	a, err := scanAttempt(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+attemptColumns+`, exchange_sealed FROM webhook_deliveries
WHERE account_id = $1 AND webhook_id = $2 AND id = $3`, account, webhook, id), &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return calling.Attempt{}, fmt.Errorf("%w: %s", calling.ErrNoAttempt, id)
	}
	if err != nil {
		return calling.Attempt{}, fmt.Errorf("read a webhook delivery: %w", sql.Unavailable(err))
	}
	plain, err := s.seal.OpenColumn(ctx, webhookExchange, []string{account.UUID(), id.UUID()}, sealed)
	if err != nil {
		return calling.Attempt{}, fmt.Errorf("open a webhook delivery: %w", err)
	}
	if err := json.Unmarshal(plain.Reveal(), &a.Exchange); err != nil {
		return calling.Attempt{}, fmt.Errorf("decode a webhook delivery: %w", err)
	}
	return a, nil
}

// PruneAttempts deletes at most limit attempts older than before.
func (s *Store) PruneAttempts(ctx context.Context, before time.Time, limit int) ([]calling.Attempt, error) {
	out, err := s.attempts(ctx, `DELETE FROM webhook_deliveries WHERE (account_id, id) IN (
	SELECT account_id, id FROM webhook_deliveries WHERE created_at < $1 ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED)
RETURNING `+attemptColumns, before, limit)
	if err != nil {
		return nil, fmt.Errorf("prune webhook deliveries: %w", err)
	}
	return out, nil
}

// PurgeAttempts deletes at most limit of account's attempts.
func (s *Store) PurgeAttempts(ctx context.Context, account kernel.AccountID, limit int) ([]calling.Attempt, error) {
	out, err := s.attempts(ctx, `DELETE FROM webhook_deliveries WHERE (account_id, id) IN (
	SELECT account_id, id FROM webhook_deliveries WHERE account_id = $1 LIMIT $2 FOR UPDATE)
RETURNING `+attemptColumns, account, limit)
	if err != nil {
		return nil, fmt.Errorf("purge webhook deliveries: %w", err)
	}
	return out, nil
}

var _ calling.Attempts = (*Store)(nil)

// WebhooksIn are the named webhooks in spaces, with their labels, by ID.
func (s *Store) WebhooksIn(ctx context.Context, account kernel.AccountID, spaces []kernel.ULID) ([]webhooks.Labelled, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT slug, labels FROM webhooks
WHERE account_id = $1 AND kind = 'named' AND space_id = ANY($2) ORDER BY slug`, account, spaces)
	if err != nil {
		return nil, fmt.Errorf("list webhooks: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[webhooks.Labelled])
	if err != nil {
		return nil, fmt.Errorf("list webhooks: %w", sql.Unavailable(err))
	}
	return out, nil
}
