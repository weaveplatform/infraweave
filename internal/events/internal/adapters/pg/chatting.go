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

// slackRequest is a kept request. The address in it takes answers from
// anybody.
//
// ref: decision 0013
var slackRequest = crypt.Column{Table: "slack_requests", Name: "request_sealed", Key: []string{"account_id", "digest"}}

func requestKey(key chatting.Key) []string { return []string{key.Account.UUID(), key.Digest} }

// Account implements chatting.Store.
func (s *Store) Account(ctx context.Context, app, team string) (kernel.AccountID, bool, error) {
	var account kernel.AccountID
	err := tx.Q(ctx, s.db).QueryRow(ctx, `SELECT account_id FROM slack_integrations WHERE app_id = $1 AND team_id = $2`, app, team).Scan(&account)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.AccountID{}, false, nil
	}
	if err != nil {
		return kernel.AccountID{}, false, fmt.Errorf("find the account of a Slack workspace: %w", sql.Unavailable(err))
	}
	return account, true, nil
}

// KeepRequest implements chatting.Store.
func (s *Store) KeepRequest(ctx context.Context, key chatting.Key, r chatting.Request, now time.Time) (bool, error) {
	if !tx.In(ctx) {
		return false, queue.ErrNoTransaction
	}
	plain, err := json.Marshal(r) //nolint:musttag // only this store reads it, by the fields' own names
	if err != nil {
		return false, fmt.Errorf("encode a Slack request: %w", err)
	}
	sealed, err := s.seal.SealColumn(ctx, slackRequest, requestKey(key), plain)
	if err != nil {
		return false, fmt.Errorf("seal a Slack request: %w", err)
	}
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `
INSERT INTO slack_requests (account_id, digest, request_sealed, created_at) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
		key.Account, key.Digest, sealed, now)
	if err != nil {
		return false, fmt.Errorf("keep a Slack request: %w", sql.Unavailable(err))
	}
	return tag.RowsAffected() == 1, nil
}

// Request implements chatting.Store.
func (s *Store) Request(ctx context.Context, key chatting.Key) (chatting.Request, *chatting.Answer, bool, error) {
	var r chatting.Request
	var sealed []byte
	var done bool
	var a chatting.Answer
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
SELECT request_sealed, done, answer, answer_public FROM slack_requests WHERE account_id = $1 AND digest = $2`, key.Account, key.Digest).
		Scan(&sealed, &done, &a.Text, &a.Public)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, nil, false, nil
	}
	if err != nil {
		return r, nil, false, fmt.Errorf("read a Slack request: %w", sql.Unavailable(err))
	}
	plain, err := s.seal.OpenColumn(ctx, slackRequest, requestKey(key), sealed)
	if err != nil {
		return r, nil, false, fmt.Errorf("open a Slack request: %w", err)
	}
	if err := json.Unmarshal(plain.Reveal(), &r); err != nil { //nolint:musttag // as KeepRequest writes it
		return r, nil, false, fmt.Errorf("decode a Slack request: %w", err)
	}
	if !done {
		return r, nil, true, nil
	}
	return r, &a, true, nil
}

// HoldRequest implements chatting.Store.
func (s *Store) HoldRequest(ctx context.Context, key chatting.Key) (*chatting.Answer, error) {
	if !tx.In(ctx) {
		return nil, queue.ErrNoTransaction
	}
	var done bool
	var a chatting.Answer
	if err := tx.Q(ctx, s.db).QueryRow(ctx, `
SELECT done, answer, answer_public FROM slack_requests WHERE account_id = $1 AND digest = $2 FOR UPDATE`, key.Account, key.Digest).
		Scan(&done, &a.Text, &a.Public); err != nil {
		return nil, fmt.Errorf("hold a Slack request: %w", sql.Unavailable(err))
	}
	if !done {
		return nil, nil //nolint:nilnil // documented by the port
	}
	return &a, nil
}

// AnswerRequest implements chatting.Store.
func (s *Store) AnswerRequest(ctx context.Context, key chatting.Key, a chatting.Answer) error {
	return s.write(ctx, "answer a Slack request", `
UPDATE slack_requests SET done = true, answer = $3, answer_public = $4 WHERE account_id = $1 AND digest = $2`, key.Account, key.Digest, a.Text, a.Public)
}

// PruneRequests implements chatting.Store.
func (s *Store) PruneRequests(ctx context.Context, before time.Time) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM slack_requests WHERE created_at < $1`, before); err != nil {
		return fmt.Errorf("prune the Slack requests: %w", sql.Unavailable(err))
	}
	return nil
}

var _ chatting.Store = (*Store)(nil)
