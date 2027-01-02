package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// The sealed columns of an account's Slack app and workspace.
//
// ref: decision 0013
var (
	slackClientSecret  = crypt.Column{Table: "slack_app_config", Name: "client_secret_sealed", Key: []string{"account_id"}}
	slackSigningSecret = crypt.Column{Table: "slack_app_config", Name: "signing_secret_sealed", Key: []string{"account_id"}}
	slackBotToken      = crypt.Column{Table: "slack_integrations", Name: "bot_token_sealed", Key: []string{"account_id"}}
)

// write runs one statement in the enclosing transaction; what names it in an
// error.
func (s *Store) write(ctx context.Context, what, query string, args ...any) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("%s: %w", what, sql.Unavailable(err))
	}
	return nil
}

// connections are the rows that make up an account's integration with a chat
// system, and its kind.
type connections struct{ table, kind string }

var (
	slackConnections = connections{"slack_integrations", internalerror.SlackIntegration}
	teamsConnections = connections{"teams_integrations", internalerror.TeamsIntegration}
)

// disconnect runs query, which deletes some of c and answers their accounts.
// It forgets the health of an integration that has no connection left.
func (s *Store) disconnect(ctx context.Context, what string, c connections, query string, args ...any) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, query, args...)
	var accounts []kernel.AccountID
	if err == nil {
		accounts, err = pgx.CollectRows(rows, pgx.RowTo[kernel.AccountID])
	}
	for _, account := range accounts {
		var left bool
		if err = tx.Q(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT FROM `+c.table+` WHERE account_id = $1)`, account).Scan(&left); err != nil {
			break
		}
		if !left {
			if err := health.Delete(ctx, s.db, account, c.kind, account.ULID); err != nil {
				return err //nolint:wrapcheck // names the write
			}
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, sql.Unavailable(err))
	}
	return nil
}

// AppID is the ID of account's Slack app, fresh when it had none.
func (s *Store) AppID(ctx context.Context, account kernel.AccountID, fresh kernel.ULID) (kernel.ULID, error) {
	return s.nameApp(ctx, "slack_app_config", account, fresh)
}

// nameApp is the ID of account's row in table, fresh when it had none.
func (s *Store) nameApp(ctx context.Context, table string, account kernel.AccountID, fresh kernel.ULID) (kernel.ULID, error) {
	if !tx.In(ctx) {
		return kernel.ULID{}, queue.ErrNoTransaction
	}
	var id kernel.ULID
	// The update changes nothing: without it a conflict would return no row.
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
INSERT INTO `+table+` (account_id, id) VALUES ($1, $2)
ON CONFLICT (account_id) DO UPDATE SET account_id = excluded.account_id RETURNING id`, account, fresh).Scan(&id)
	if err != nil {
		return kernel.ULID{}, fmt.Errorf("name the app of an account in %s: %w", table, sql.Unavailable(err))
	}
	return id, nil
}

// OwnApp is account's own Slack app, false when it has entered none.
func (s *Store) OwnApp(ctx context.Context, account kernel.AccountID) (connecting.App, bool, error) {
	return s.slackApp(ctx, "account_id", account)
}

// AppByID is the account's Slack app id, false when it has no credentials.
func (s *Store) AppByID(ctx context.Context, id kernel.ULID) (connecting.App, bool, error) {
	return s.slackApp(ctx, "id", id)
}

func (s *Store) slackApp(ctx context.Context, column string, value any) (connecting.App, bool, error) {
	var app connecting.App
	var id kernel.ULID
	var client, signing []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
SELECT account_id, id, client_id, client_secret_sealed, signing_secret_sealed FROM slack_app_config
WHERE `+column+` = $1 AND client_id IS NOT NULL`, value).Scan(&app.Account, &id, &app.ClientID, &client, &signing)
	if errors.Is(err, pgx.ErrNoRows) {
		return connecting.App{}, false, nil
	}
	if err != nil {
		return connecting.App{}, false, fmt.Errorf("read a Slack app: %w", sql.Unavailable(err))
	}
	app.ID = id.String()
	key := []string{app.Account.UUID()}
	if app.ClientSecret, err = s.seal.OpenColumn(ctx, slackClientSecret, key, client); err == nil {
		app.SigningSecret, err = s.seal.OpenColumn(ctx, slackSigningSecret, key, signing)
	}
	if err != nil {
		return connecting.App{}, false, fmt.Errorf("open the secrets of a Slack app: %w", err)
	}
	return app, true, nil
}

// SetApp sets the credentials of the app AppID answered.
func (s *Store) SetApp(ctx context.Context, account kernel.AccountID, c connecting.Credentials) error {
	client, err := s.seal.SealColumn(ctx, slackClientSecret, []string{account.UUID()}, c.ClientSecret.Reveal())
	if err != nil {
		return fmt.Errorf("seal the client secret of a Slack app: %w", err)
	}
	signing, err := s.seal.SealColumn(ctx, slackSigningSecret, []string{account.UUID()}, c.SigningSecret.Reveal())
	if err != nil {
		return fmt.Errorf("seal the signing secret of a Slack app: %w", err)
	}
	return s.write(ctx, "write a Slack app", `
UPDATE slack_app_config SET client_id = $2, client_secret_sealed = $3, signing_secret_sealed = $4 WHERE account_id = $1`,
		account, c.ClientID, client, signing)
}

// ClearApp forgets the credentials of account's Slack app and keeps its ID.
func (s *Store) ClearApp(ctx context.Context, account kernel.AccountID) error {
	return s.write(ctx, "forget a Slack app", `
UPDATE slack_app_config SET client_id = NULL, client_secret_sealed = NULL, signing_secret_sealed = NULL WHERE account_id = $1`, account)
}

// SaveState keeps an attempt to connect a workspace.
func (s *Store) SaveState(ctx context.Context, st connecting.State) error {
	return s.write(ctx, "keep an attempt to connect Slack", `
INSERT INTO slack_oauth_states (state_hash, account_id, actor_id, app_id, environment, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		st.Hash, st.Account, st.Actor, st.App, string(st.Environment), st.Expires)
}

// TakeState deletes the attempt hash names and answers it, false for one
// that is gone, expired by now, or not actor's in account.
func (s *Store) TakeState(ctx context.Context, hash []byte, account kernel.AccountID, actor kernel.ULID, now time.Time) (connecting.State, bool, error) {
	if !tx.In(ctx) {
		return connecting.State{}, false, queue.ErrNoTransaction
	}
	st := connecting.State{Hash: hash, Account: account, Actor: actor}
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
DELETE FROM slack_oauth_states WHERE state_hash = $1 AND account_id = $2 AND actor_id = $3 AND expires_at > $4
RETURNING app_id, environment, expires_at`, hash, account, actor, now).Scan(&st.App, &st.Environment, &st.Expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return connecting.State{}, false, nil
	}
	if err != nil {
		return connecting.State{}, false, fmt.Errorf("take an attempt to connect Slack: %w", sql.Unavailable(err))
	}
	return st, true, nil
}

// PruneStates deletes the attempts that have expired by now.
func (s *Store) PruneStates(ctx context.Context, now time.Time) error {
	return s.write(ctx, "prune the attempts to connect Slack", `DELETE FROM slack_oauth_states WHERE expires_at <= $1`, now)
}

// Connect replaces the workspace of w's account.
func (s *Store) Connect(ctx context.Context, w connecting.Workspace, token crypt.Value) error {
	sealed, err := s.seal.SealColumn(ctx, slackBotToken, []string{w.Account.UUID()}, token.Reveal())
	if err != nil {
		return fmt.Errorf("seal the token of a Slack workspace: %w", err)
	}
	err = s.write(ctx, "connect a Slack workspace", `
INSERT INTO slack_integrations (account_id, app_id, environment, team_id, team_name, bot_token_sealed, connected_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (account_id) DO UPDATE SET app_id = excluded.app_id, environment = excluded.environment, team_id = excluded.team_id,
    team_name = excluded.team_name, bot_token_sealed = excluded.bot_token_sealed, connected_at = excluded.connected_at`,
		w.Account, w.App, string(w.Environment), w.TeamID, w.TeamName, sealed, w.ConnectedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.ConstraintName == "slack_integrations_workspace" {
		return connecting.ErrTaken
	}
	return err
}

// Connection is account's workspace with its token.
func (s *Store) Connection(ctx context.Context, account kernel.AccountID) (connecting.Connected, error) {
	c := connecting.Connected{Workspace: connecting.Workspace{Account: account}}
	var sealed []byte
	err := tx.Q(ctx, s.db).QueryRow(ctx, `
SELECT app_id, environment, team_id, team_name, bot_token_sealed, connected_at FROM slack_integrations WHERE account_id = $1`, account).
		Scan(&c.App, &c.Environment, &c.TeamID, &c.TeamName, &sealed, &c.ConnectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return connecting.Connected{}, connecting.ErrNotConnected
	}
	if err != nil {
		return connecting.Connected{}, fmt.Errorf("read a Slack workspace: %w", sql.Unavailable(err))
	}
	if c.Token, err = s.seal.OpenColumn(ctx, slackBotToken, []string{account.UUID()}, sealed); err != nil {
		return connecting.Connected{}, fmt.Errorf("open the token of a Slack workspace: %w", err)
	}
	return c, nil
}

// Disconnect forgets the workspace team that was connected with app by at,
// which Slack dates in whole seconds.
func (s *Store) Disconnect(ctx context.Context, app, team string, at time.Time) error {
	return s.disconnect(ctx, "disconnect a Slack workspace", slackConnections, `
DELETE FROM slack_integrations WHERE app_id = $1 AND team_id = $2 AND date_trunc('second', connected_at) <= $3 RETURNING account_id`, app, team, at)
}

// DisconnectOwn forgets account's workspace when it was connected with app.
func (s *Store) DisconnectOwn(ctx context.Context, account kernel.AccountID, app string) error {
	return s.disconnect(ctx, "disconnect a Slack app", slackConnections,
		`DELETE FROM slack_integrations WHERE account_id = $1 AND app_id = $2 RETURNING account_id`, account, app)
}

var _ connecting.Store = (*Store)(nil)
