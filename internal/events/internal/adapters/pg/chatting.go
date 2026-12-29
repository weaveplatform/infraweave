package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// The kept requests. The address in one of Slack's takes answers from anybody.
//
// ref: decision 0013
var (
	slackRequest = crypt.Column{Table: "slack_requests", Name: "request_sealed", Key: []string{"account_id", "digest"}}
	teamsRequest = crypt.Column{Table: "teams_requests", Name: "request_sealed", Key: []string{"account_id", "digest"}}
)

func requestKey(key chatting.Key) []string { return []string{key.Account.UUID(), key.Digest} }

// Audit implements chatting.Store.
func (c *ChatStore) Audit(ctx context.Context, e kernel.AuditEntry) error { return c.s.Audit(ctx, e) }

// Account implements chatting.Store.
func (c *ChatStore) Account(ctx context.Context, app, team string) (kernel.AccountID, bool, error) {
	var account kernel.AccountID
	err := tx.Q(ctx, c.s.db).QueryRow(ctx, c.names.Replace(`SELECT account_id FROM {integrations} WHERE app_id = $1 AND team_id = $2`), app, team).Scan(&account)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.AccountID{}, false, nil
	}
	if err != nil {
		return kernel.AccountID{}, false, fmt.Errorf("find the account of a team in %s: %w", c.system, sql.Unavailable(err))
	}
	return account, true, nil
}

// KeepRequest implements chatting.Store.
func (c *ChatStore) KeepRequest(ctx context.Context, key chatting.Key, r chatting.Request, now time.Time) (bool, error) {
	if !tx.In(ctx) {
		return false, queue.ErrNoTransaction
	}
	plain, err := json.Marshal(r) //nolint:musttag // only this store reads it, by the fields' own names
	if err != nil {
		return false, fmt.Errorf("encode a request of %s: %w", c.system, err)
	}
	sealed, err := c.s.seal.SealColumn(ctx, c.requests, requestKey(key), plain)
	if err != nil {
		return false, fmt.Errorf("seal a request of %s: %w", c.system, err)
	}
	tag, err := tx.Q(ctx, c.s.db).Exec(ctx, c.names.Replace(`
INSERT INTO {requests} (account_id, digest, request_sealed, created_at) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`),
		key.Account, key.Digest, sealed, now)
	if err != nil {
		return false, fmt.Errorf("keep a request of %s: %w", c.system, sql.Unavailable(err))
	}
	return tag.RowsAffected() == 1, nil
}

// Request implements chatting.Store.
func (c *ChatStore) Request(ctx context.Context, key chatting.Key) (chatting.Request, *chatting.Answer, bool, error) {
	var r chatting.Request
	var sealed []byte
	var done bool
	var a chatting.Answer
	err := tx.Q(ctx, c.s.db).QueryRow(ctx, c.names.Replace(`
SELECT request_sealed, done, answer, answer_public FROM {requests} WHERE account_id = $1 AND digest = $2`), key.Account, key.Digest).
		Scan(&sealed, &done, &a.Text, &a.Public)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, nil, false, nil
	}
	if err != nil {
		return r, nil, false, fmt.Errorf("read a request of %s: %w", c.system, sql.Unavailable(err))
	}
	plain, err := c.s.seal.OpenColumn(ctx, c.requests, requestKey(key), sealed)
	if err != nil {
		return r, nil, false, fmt.Errorf("open a request of %s: %w", c.system, err)
	}
	if err := json.Unmarshal(plain.Reveal(), &r); err != nil { //nolint:musttag // as KeepRequest writes it
		return r, nil, false, fmt.Errorf("decode a request of %s: %w", c.system, err)
	}
	if !done {
		return r, nil, true, nil
	}
	return r, &a, true, nil
}

// HoldRequest implements chatting.Store.
func (c *ChatStore) HoldRequest(ctx context.Context, key chatting.Key) (*chatting.Answer, error) {
	if !tx.In(ctx) {
		return nil, queue.ErrNoTransaction
	}
	var done bool
	var a chatting.Answer
	if err := tx.Q(ctx, c.s.db).QueryRow(ctx, c.names.Replace(`
SELECT done, answer, answer_public FROM {requests} WHERE account_id = $1 AND digest = $2 FOR UPDATE`), key.Account, key.Digest).
		Scan(&done, &a.Text, &a.Public); err != nil {
		return nil, fmt.Errorf("hold a request of %s: %w", c.system, sql.Unavailable(err))
	}
	if !done {
		return nil, nil //nolint:nilnil // documented by the port
	}
	return &a, nil
}

// AnswerRequest implements chatting.Store.
func (c *ChatStore) AnswerRequest(ctx context.Context, key chatting.Key, a chatting.Answer) error {
	return c.s.write(ctx, "answer a request of "+c.system, c.names.Replace(`
UPDATE {requests} SET done = true, answer = $3, answer_public = $4 WHERE account_id = $1 AND digest = $2`), key.Account, key.Digest, a.Text, a.Public)
}

// PruneRequests implements chatting.Store.
func (c *ChatStore) PruneRequests(ctx context.Context, before time.Time) error {
	if _, err := tx.Q(ctx, c.s.db).Exec(ctx, c.names.Replace(`DELETE FROM {requests} WHERE created_at < $1`), before); err != nil {
		return fmt.Errorf("prune the requests of %s: %w", c.system, sql.Unavailable(err))
	}
	return nil
}

var _ chatting.Store = (*ChatStore)(nil)
