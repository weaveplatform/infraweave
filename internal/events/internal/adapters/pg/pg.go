package pg

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

//go:embed migrations/*.sql
var files embed.FS

// Stream is the events domain's migration stream, after vcs.
func Stream() migrate.Stream {
	sub, _ := fs.Sub(files, "migrations")
	return migrate.Stream{Name: "events", Files: sub}
}

// Held names the account references the nightly orphan count checks.
// Event identities are retained history and deliberately survive pruning
// of the outbox's event, rather than holding that event alive.
func Held() []integrity.Held {
	return []integrity.Held{
		{Entity: "account", Table: "event_deliveries", Columns: []string{"account_id"}},
		{Entity: "account", Table: "routed_events", Columns: []string{"account_id"}},
		{Entity: "account", Table: "worker_usage_assessments", Columns: []string{"account_id"}},
		{Entity: "account", Table: "notifications", Columns: []string{"account_id"}},
		{Entity: "account", Table: "webhooks", Columns: []string{"account_id"}},
		{Entity: "account", Table: "webhook_secret_headers", Columns: []string{"account_id"}},
		{Entity: "account", Table: "webhook_deliveries", Columns: []string{"account_id"}},
		{Entity: "account", Table: "webhook_failure_counts", Columns: []string{"account_id"}},
		{Entity: "account", Table: "audit_ship_cursors", Columns: []string{"account_id"}},
		{Entity: "account", Table: "audit_trail_destinations", Columns: []string{"account_id"}},
		{Entity: "account", Table: "audit_run_state_changes", Columns: []string{"account_id"}},
		{Entity: "account", Table: "slack_app_config", Columns: []string{"account_id"}},
		{Entity: "account", Table: "slack_oauth_states", Columns: []string{"account_id"}},
		{Entity: "account", Table: "slack_integrations", Columns: []string{"account_id"}},
		{Entity: "account", Table: "slack_messages", Columns: []string{"account_id"}},
		{Entity: "account", Table: "stack_slack_subscriptions", Columns: []string{"account_id"}},
		{Entity: "account", Table: "slack_requests", Columns: []string{"account_id"}},
		{Entity: "account", Table: "teams_app_config", Columns: []string{"account_id"}},
		{Entity: "account", Table: "teams_connect_codes", Columns: []string{"account_id"}},
		{Entity: "account", Table: "teams_integrations", Columns: []string{"account_id"}},
		{Entity: "account", Table: "teams_channels", Columns: []string{"account_id"}},
		{Entity: "account", Table: "teams_messages", Columns: []string{"account_id"}},
		{Entity: "account", Table: "teams_requests", Columns: []string{"account_id"}},
		{Entity: "account", Table: "stack_teams_subscriptions", Columns: []string{"account_id"}},
		{Entity: "space", Table: "webhooks", Columns: []string{"account_id", "space_id"}},
		{Entity: "stack", Table: "webhooks", Columns: []string{"account_id", "stack_id"}},
		{Entity: "module", Table: "webhooks", Columns: []string{"account_id", "module_id"}},
		{Entity: "stack", Table: "stack_slack_subscriptions", Columns: []string{"account_id", "stack_id"}},
		{Entity: "module", Table: "stack_slack_subscriptions", Columns: []string{"account_id", "module_id"}},
		{Entity: "stack", Table: "stack_teams_subscriptions", Columns: []string{"account_id", "stack_id"}},
		{Entity: "module", Table: "stack_teams_subscriptions", Columns: []string{"account_id", "module_id"}},
	}
}

// occurrence is a routed event with its policy input and the rules it
// matched. A run's input holds its environment and a rule may hold a
// webhook's headers, so it is sealed to the event.
//
// ref: decision 0013
var occurrence = crypt.Column{Table: "routed_events", Name: "occurrence_sealed", Key: []string{"account_id", "event_id"}}

// SealedColumns are the events stream's sealed columns.
func SealedColumns() []crypt.Column {
	return []crypt.Column{
		occurrence,
		webhookSecret,
		webhookHeader,
		webhookExchange,
		destinationHeaders,
		slackClientSecret,
		slackSigningSecret,
		slackBotToken,
		slackRequest,
		teamsClientSecret,
		teamsRequest,
	}
}

// Sealer seals a column's values and opens them; crypt.Keyring is one.
type Sealer interface {
	SealColumn(ctx context.Context, c crypt.Column, pk []string, plaintext []byte) ([]byte, error)
	OpenColumn(ctx context.Context, c crypt.Column, pk []string, sealed []byte) (crypt.Value, error)
}

// Store owns delivery records and joins the transaction on each context.
type Store struct {
	db   tx.Querier
	seal Sealer
}

// New stores records in db, normally its primary pool, and seals what
// routed events hold under seal.
func New(db tx.Querier, seal Sealer) *Store { return &Store{db: db, seal: seal} }

// Insert records a previously unseen target in the enclosing transaction.
// A delivery that will not be sent is recorded as settled.
func (s *Store) Insert(ctx context.Context, d port.Delivery) (bool, error) {
	if !tx.In(ctx) {
		return false, queue.ErrNoTransaction
	}
	if d.State == "" {
		d.State = port.Enqueued
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `
INSERT INTO event_deliveries (account_id, event_id, sink, target_key, rule_index, policy_id, state, reason, created_at, settled_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, nullif($8, ''), $9, CASE WHEN $7 <> 'enqueued' THEN $9::timestamptz END) ON CONFLICT DO NOTHING`,
		d.Account, d.EventID, d.Sink, d.Target, d.RuleIndex, optional(d.Policy), string(d.State), d.Reason, d.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("insert event delivery: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected() != 0, nil
}

func optional(id kernel.ULID) *kernel.ULID {
	if id.IsZero() {
		return nil
	}
	return &id
}

// tables are the tables that hold an event's records, each with the
// column that dates them.
var tables = []string{"event_deliveries", "routed_events"}

// Prune deletes at most limit records of each table older than before, and
// answers the larger count, so a caller that is told fewer than limit has
// emptied both.
func (s *Store) Prune(ctx context.Context, before time.Time, limit int) (int64, error) {
	var most int64
	for _, table := range tables {
		tag, err := tx.Q(ctx, s.db).Exec(ctx, `
WITH old AS (
    SELECT ctid FROM `+table+` WHERE created_at < $1
    ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED)
DELETE FROM `+table+` d USING old WHERE d.ctid = old.ctid`, before, limit)
		if err != nil {
			return 0, fmt.Errorf("prune %s: %w", table, sql.Unavailable(err))
		}
		most = max(most, tag.RowsAffected())
	}
	return most, nil
}

// Purge deletes at most limit records of each table belonging to account,
// and answers the larger count, as Prune does.
func (s *Store) Purge(ctx context.Context, account kernel.ULID, limit int) (int64, error) {
	var most int64
	for _, table := range append([]string{
		"worker_usage_assessments", "notifications", "webhook_secret_headers", "webhook_failure_counts", "webhooks",
		"audit_ship_cursors", "audit_trail_destinations", "audit_run_state_changes",
		"slack_messages", "slack_requests", "stack_slack_subscriptions", "slack_oauth_states", "slack_integrations", "slack_app_config",
		"teams_messages", "teams_requests", "stack_teams_subscriptions", "teams_connect_codes", "teams_channels", "teams_integrations", "teams_app_config",
	}, tables...) {
		tag, err := tx.Q(ctx, s.db).Exec(ctx, `
WITH old AS (
    SELECT ctid FROM `+table+` WHERE account_id = $1
    LIMIT $2 FOR UPDATE)
DELETE FROM `+table+` d USING old WHERE d.ctid = old.ctid`, account, limit)
		if err != nil {
			return 0, fmt.Errorf("purge %s: %w", table, sql.Unavailable(err))
		}
		most = max(most, tag.RowsAffected())
	}
	return most, nil
}

var _ port.Store = (*Store)(nil)
