package pg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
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

// ChatStore keeps what posting.Store and chatting.Store say of one chat system, in that system's
// tables. names puts them, and what else differs, into each query.
type ChatStore struct {
	s      *Store
	system string
	names  *strings.Replacer
	// requests is the sealed column of what people asked.
	requests crypt.Column
	// none is what a channel the account has no connection to is refused with.
	none error
}

// SlackChat keeps the messages and subscriptions of Slack. Channel IDs are
// unique within a workspace, so each row names the one it is in and counts only
// while the account is connected to it.
func (s *Store) SlackChat() *ChatStore {
	return &ChatStore{s: s, system: "Slack", requests: slackRequest, none: posting.ErrNotConnected, names: strings.NewReplacer(
		"{integrations}",
		"slack_integrations",
		"{requests}",
		"slack_requests",
		"{messages}",
		"slack_messages",
		"{subscriptions}",
		"stack_slack_subscriptions",
		"{id}",
		"ts",
		"{team}",
		"team_id, ",
		"{place}",
		"slack_integrations WHERE account_id = @account",
		"{connected}",
		"EXISTS (SELECT FROM slack_integrations w WHERE w.account_id = m.account_id AND w.team_id = m.team_id)",
		"{groups}",
		"m.mention_groups",
		"{keep groups}",
		"mention_groups = @groups, ",
		"{label}",
		"channel_name, ",
		"{name}",
		"@name, ",
		"{rename}",
		"channel_name = excluded.channel_name",
		"{label of}",
		"m.channel_name",
	)}
}

// TeamsChat keeps the messages and subscriptions of Microsoft Teams. A channel's
// ID is unique in all of Teams, so a row counts while any team of the account's
// has the channel, whose present name teams_channels holds. Nothing mentions a
// group there.
func (s *Store) TeamsChat() *ChatStore {
	return &ChatStore{s: s, system: "Microsoft Teams", requests: teamsRequest, none: posting.ErrNoChannel, names: strings.NewReplacer(
		"{integrations}",
		"teams_integrations",
		"{requests}",
		"teams_requests",
		"{messages}",
		"teams_messages",
		"{subscriptions}",
		"stack_teams_subscriptions",
		"{id}",
		"message_id",
		"{team}",
		"",
		"{place}",
		"teams_channels WHERE account_id = @account AND channel_id = @channel",
		"{connected}",
		"EXISTS (SELECT FROM teams_channels w WHERE w.account_id = m.account_id AND w.channel_id = m.channel_id)",
		"{groups}",
		"'{}'::text[]",
		"{keep groups}",
		"",
		"{label}",
		"",
		"{name}",
		"",
		"{rename}",
		"created_at = m.created_at",
		"{label of}",
		"(SELECT min(w.name) FROM teams_channels w WHERE w.account_id = m.account_id AND w.channel_id = m.channel_id)",
	)}
}

func (*ChatStore) args(key posting.Key) pgx.NamedArgs {
	return pgx.NamedArgs{"account": key.Account, "channel": key.Channel, "subject": subject(key)}
}

// OpenMessage implements posting.Store.
func (c *ChatStore) OpenMessage(ctx context.Context, key posting.Key, now time.Time) error {
	args := c.args(key)
	args["run"], args["now"] = optional(key.Run), now
	tag, err := tx.Q(ctx, c.s.db).Exec(ctx, c.names.Replace(`
INSERT INTO {messages} (account_id, {team}channel_id, subject, run_id, updated_at)
SELECT account_id, {team}@channel, @subject, @run, @now FROM {place} LIMIT 1
ON CONFLICT DO NOTHING`), args)
	if err != nil {
		return fmt.Errorf("open a message of %s: %w", c.system, sql.Unavailable(err))
	}
	if tag.RowsAffected() != 0 {
		return nil
	}
	var known bool
	if err := tx.Q(ctx, c.s.db).QueryRow(ctx, c.names.Replace(`SELECT EXISTS (SELECT FROM {place})`), args).Scan(&known); err != nil {
		return fmt.Errorf("read the account's connection to %s: %w", c.system, sql.Unavailable(err))
	}
	if !known {
		return c.none
	}
	return nil
}

// HoldMessage implements posting.Store.
func (c *ChatStore) HoldMessage(ctx context.Context, key posting.Key) (posting.Posted, error) {
	if !tx.In(ctx) {
		return posting.Posted{}, queue.ErrNoTransaction
	}
	var p posting.Posted
	err := tx.Q(ctx, c.s.db).QueryRow(ctx, c.names.Replace(`
SELECT coalesce(m.{id}, ''), m.last_state_version, m.show_changes, m.mention_users, {groups} FROM {messages} m WHERE {connected}
AND m.account_id = @account AND m.channel_id = @channel AND m.subject = @subject FOR UPDATE OF m NOWAIT`), c.args(key)).
		Scan(&p.ID, &p.Sequence, &p.Shown, &p.Mentions.Users, &p.Mentions.Groups)
	if errors.Is(err, pgx.ErrNoRows) {
		return posting.Posted{}, c.none
	}
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == lockNotAvailable {
		return posting.Posted{}, posting.ErrBusy
	}
	if err != nil {
		return posting.Posted{}, fmt.Errorf("hold a message of %s: %w", c.system, sql.Unavailable(err))
	}
	return p, nil
}

// lockNotAvailable is the SQLSTATE of a NOWAIT that would have waited.
const lockNotAvailable = "55P03"

// SaveMessage implements posting.Store.
func (c *ChatStore) SaveMessage(ctx context.Context, key posting.Key, p posting.Posted, now time.Time) error {
	args := c.args(key)
	args["id"], args["sequence"], args["shown"], args["users"], args["groups"], args["now"] = p.ID, p.Sequence, p.Shown, list(p.Mentions.Users), list(p.Mentions.Groups), now
	return c.s.write(ctx, "keep a message of "+c.system, c.names.Replace(`
UPDATE {messages} m SET {id} = nullif(@id, ''), last_state_version = @sequence, show_changes = @shown, mention_users = @users, {keep groups}updated_at = @now
WHERE {connected} AND m.account_id = @account AND m.channel_id = @channel AND m.subject = @subject`), args)
}

// list is l, or an empty one for nil, which a column of the kind refuses.
func list(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// ForgetMessage implements posting.Store.
func (c *ChatStore) ForgetMessage(ctx context.Context, key posting.Key) error {
	if _, err := tx.Q(ctx, c.s.db).Exec(ctx, c.names.Replace(
		`DELETE FROM {messages} WHERE account_id = @account AND channel_id = @channel AND subject = @subject AND {id} IS NULL`), c.args(key)); err != nil {
		return fmt.Errorf("forget a message of %s: %w", c.system, sql.Unavailable(err))
	}
	return nil
}

// Channels implements posting.Store.
func (c *ChatStore) Channels(ctx context.Context, account kernel.AccountID, owner, run kernel.ULID) ([]string, error) {
	rows, err := tx.Q(ctx, c.s.db).Query(ctx, c.names.Replace(`
SELECT m.channel_id FROM {messages} m WHERE {connected} AND m.account_id = @account AND m.run_id = @run
UNION SELECT m.channel_id FROM {subscriptions} m WHERE {connected} AND m.account_id = @account AND (m.stack_id = @owner OR m.module_id = @owner) ORDER BY 1`),
		pgx.NamedArgs{"account": account, "run": run, "owner": owner})
	if err != nil {
		return nil, fmt.Errorf("list the channels of a run in %s: %w", c.system, sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list the channels of a run in %s: %w", c.system, sql.Unavailable(err))
	}
	return out, nil
}

// PruneMessages implements posting.Store.
func (c *ChatStore) PruneMessages(ctx context.Context, before time.Time) error {
	if _, err := tx.Q(ctx, c.s.db).Exec(ctx, c.names.Replace(`DELETE FROM {messages} WHERE updated_at < $1`), before); err != nil {
		return fmt.Errorf("prune the messages of %s: %w", c.system, sql.Unavailable(err))
	}
	return nil
}

// Subscribe subscribes channel to owner, and renames it when it is subscribed.
func (c *ChatStore) Subscribe(ctx context.Context, account kernel.AccountID, owner webhooks.Owner, channel posting.Channel, now time.Time) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	column := "stack_id"
	if owner.Module {
		column = "module_id"
	}
	tag, err := tx.Q(ctx, c.s.db).Exec(ctx, c.names.Replace(`
INSERT INTO {subscriptions} AS m (account_id, {team}channel_id, {label}`+column+`, created_at)
SELECT account_id, {team}@channel, {name}@owner, @now FROM {place} LIMIT 1
ON CONFLICT (account_id, `+column+`, {team}channel_id) WHERE `+column+` IS NOT NULL DO UPDATE SET {rename}`),
		pgx.NamedArgs{"account": account, "channel": channel.ID, "name": channel.Name, "owner": owner.ID, "now": now})
	if err != nil {
		return fmt.Errorf("subscribe a channel of %s: %w", c.system, sql.Unavailable(err))
	}
	if tag.RowsAffected() == 0 {
		return c.none
	}
	return nil
}

// Unsubscribe ends channel's subscription to owner, if it has one.
func (c *ChatStore) Unsubscribe(ctx context.Context, account kernel.AccountID, owner webhooks.Owner, channel string) error {
	return c.s.write(ctx, "unsubscribe a channel of "+c.system, c.names.Replace(`
DELETE FROM {subscriptions} m WHERE {connected} AND m.account_id = $1 AND m.channel_id = $2 AND (m.stack_id = $3 OR m.module_id = $3)`), account, channel, owner.ID)
}

// Subscribed are the names of the channels subscribed to each of account's
// stacks and modules owners, in order.
func (c *ChatStore) Subscribed(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]string, error) {
	rows, err := tx.Q(ctx, c.s.db).Query(ctx, c.names.Replace(`
SELECT coalesce(m.stack_id, m.module_id), {label of} FROM {subscriptions} m WHERE {connected} AND m.account_id = $1
AND (m.stack_id = ANY($2) OR m.module_id = ANY($2)) ORDER BY 2, m.channel_id`), account, owners)
	if err != nil {
		return nil, fmt.Errorf("read the subscriptions of %s: %w", c.system, sql.Unavailable(err))
	}
	out := map[kernel.ULID][]string{}
	var owner kernel.ULID
	var name string
	if _, err := pgx.ForEachRow(rows, []any{&owner, &name}, func() error {
		out[owner] = append(out[owner], name)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read the subscriptions of %s: %w", c.system, sql.Unavailable(err))
	}
	return out, nil
}

var _ posting.Store = (*ChatStore)(nil)
