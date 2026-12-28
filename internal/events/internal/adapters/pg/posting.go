package pg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// subject is key's message within its channel. A thread's key is a digest,
// because a policy may write any text.
func subject(key posting.Key) string {
	if key.Thread == "" {
		return "run:" + key.Run.String()
	}
	sum := sha256.Sum256([]byte(key.Thread))
	return "thread:" + hex.EncodeToString(sum[:])
}

// here narrows a query on m to the workspace that account $1 is connected to.
const here = ` JOIN slack_integrations w ON w.account_id = m.account_id AND w.team_id = m.team_id WHERE m.account_id = $1`

// OpenMessage implements posting.Store.
func (s *Store) OpenMessage(ctx context.Context, key posting.Key, now time.Time) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `
INSERT INTO slack_messages (account_id, team_id, channel_id, subject, run_id, updated_at)
SELECT account_id, team_id, $2, $3, $4, $5 FROM slack_integrations WHERE account_id = $1
ON CONFLICT DO NOTHING`, key.Account, key.Channel, subject(key), optional(key.Run), now)
	if err != nil {
		return fmt.Errorf("open a Slack message: %w", sql.Unavailable(err))
	}
	if tag.RowsAffected() != 0 {
		return nil
	}
	var known bool
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT FROM slack_integrations WHERE account_id = $1)`, key.Account).Scan(&known); err != nil {
		return fmt.Errorf("read a Slack workspace: %w", sql.Unavailable(err))
	}
	if !known {
		return posting.ErrNotConnected
	}
	return nil
}

// HoldMessage implements posting.Store.
func (s *Store) HoldMessage(ctx context.Context, key posting.Key) (posting.Posted, error) {
	if !tx.In(ctx) {
		return posting.Posted{}, queue.ErrNoTransaction
	}
	var p posting.Posted
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
SELECT coalesce(m.ts, ''), m.last_state_version, m.show_changes, m.mention_users, m.mention_groups FROM slack_messages m`+here+`
AND m.channel_id = $2 AND m.subject = $3 FOR UPDATE OF m NOWAIT`, key.Account, key.Channel, subject(key)).
		Scan(&p.ID, &p.Sequence, &p.Shown, &p.Mentions.Users, &p.Mentions.Groups)
	if errors.Is(err, pgx.ErrNoRows) {
		return posting.Posted{}, posting.ErrNotConnected
	}
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == lockNotAvailable {
		return posting.Posted{}, posting.ErrBusy
	}
	if err != nil {
		return posting.Posted{}, fmt.Errorf("hold a Slack message: %w", sql.Unavailable(err))
	}
	return p, nil
}

// lockNotAvailable is the SQLSTATE of a NOWAIT that would have waited.
const lockNotAvailable = "55P03"

// SaveMessage implements posting.Store.
func (s *Store) SaveMessage(ctx context.Context, key posting.Key, p posting.Posted, now time.Time) error {
	return s.write(ctx, "keep a Slack message", `
UPDATE slack_messages m SET ts = nullif($4, ''), last_state_version = $5, show_changes = $6, mention_users = $7, mention_groups = $8, updated_at = $9
FROM slack_integrations w WHERE w.account_id = m.account_id AND w.team_id = m.team_id AND m.account_id = $1 AND m.channel_id = $2 AND m.subject = $3`,
		key.Account, key.Channel, subject(key), p.ID, p.Sequence, p.Shown, list(p.Mentions.Users), list(p.Mentions.Groups), now)
}

// list is l, or an empty one for nil, which a column of the kind refuses.
func list(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// ForgetMessage implements posting.Store.
func (s *Store) ForgetMessage(ctx context.Context, key posting.Key) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM slack_messages WHERE account_id = $1 AND channel_id = $2 AND subject = $3 AND ts IS NULL`,
		key.Account, key.Channel, subject(key)); err != nil {
		return fmt.Errorf("forget a Slack message: %w", sql.Unavailable(err))
	}
	return nil
}

// Channels implements posting.Store.
func (s *Store) Channels(ctx context.Context, account kernel.AccountID, owner, run kernel.ULID) ([]string, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `
SELECT m.channel_id FROM slack_messages m`+here+` AND m.run_id = $2
UNION SELECT m.channel_id FROM stack_slack_subscriptions m`+here+` AND (m.stack_id = $3 OR m.module_id = $3) ORDER BY 1`, account, run, owner)
	if err != nil {
		return nil, fmt.Errorf("list the Slack channels of a run: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list the Slack channels of a run: %w", sql.Unavailable(err))
	}
	return out, nil
}

// PruneMessages implements posting.Store.
func (s *Store) PruneMessages(ctx context.Context, before time.Time) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM slack_messages WHERE updated_at < $1`, before); err != nil {
		return fmt.Errorf("prune the Slack messages: %w", sql.Unavailable(err))
	}
	return nil
}

// Subscribe subscribes channel of account's workspace to owner, and renames
// it when it is subscribed.
func (s *Store) Subscribe(ctx context.Context, account kernel.AccountID, owner webhooks.Owner, channel posting.Channel, now time.Time) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	column := "stack_id"
	if owner.Module {
		column = "module_id"
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `
INSERT INTO stack_slack_subscriptions (account_id, team_id, channel_id, channel_name, `+column+`, created_at)
SELECT account_id, team_id, $2, $3, $4, $5 FROM slack_integrations WHERE account_id = $1
ON CONFLICT (account_id, `+column+`, team_id, channel_id) WHERE `+column+` IS NOT NULL DO UPDATE SET channel_name = excluded.channel_name`,
		account, channel.ID, channel.Name, owner.ID, now)
	if err != nil {
		return fmt.Errorf("subscribe a Slack channel: %w", sql.Unavailable(err))
	}
	if tag.RowsAffected() == 0 {
		return posting.ErrNotConnected
	}
	return nil
}

// Unsubscribe ends channel's subscription to owner, if it has one.
func (s *Store) Unsubscribe(ctx context.Context, account kernel.AccountID, owner webhooks.Owner, channel string) error {
	return s.write(ctx, "unsubscribe a Slack channel", `
DELETE FROM stack_slack_subscriptions m USING slack_integrations w WHERE w.account_id = m.account_id AND w.team_id = m.team_id
AND m.account_id = $1 AND m.channel_id = $2 AND (m.stack_id = $3 OR m.module_id = $3)`, account, channel, owner.ID)
}

// Subscribed are the names of the channels subscribed to each of account's
// stacks and modules owners, in order.
func (s *Store) Subscribed(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]string, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, `
SELECT coalesce(m.stack_id, m.module_id), m.channel_name FROM stack_slack_subscriptions m`+here+`
AND (m.stack_id = ANY($2) OR m.module_id = ANY($2)) ORDER BY m.channel_name, m.channel_id`, account, owners)
	if err != nil {
		return nil, fmt.Errorf("read the Slack subscriptions: %w", sql.Unavailable(err))
	}
	out := map[kernel.ULID][]string{}
	var owner kernel.ULID
	var name string
	if _, err := pgx.ForEachRow(rows, []any{&owner, &name}, func() error {
		out[owner] = append(out[owner], name)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read the Slack subscriptions: %w", sql.Unavailable(err))
	}
	return out, nil
}

var _ posting.Store = (*Store)(nil)
