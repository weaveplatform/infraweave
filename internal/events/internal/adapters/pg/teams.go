package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// teamsClientSecret is the sealed secret of an account's Teams bot.
//
// ref: decision 0013
var teamsClientSecret = crypt.Column{Table: "teams_app_config", Name: "client_secret_sealed", Key: []string{"account_id"}}

// TeamsStore keeps what joining.Store says. It is a type of its own because a
// Slack app and a Teams bot are kept under the same names.
type TeamsStore struct{ s *Store }

// Teams is the store of Teams bots and teams in the same database.
func (s *Store) Teams() *TeamsStore { return &TeamsStore{s: s} }

// Audit records e in the enclosing transaction.
func (t *TeamsStore) Audit(ctx context.Context, e kernel.AuditEntry) error { return t.s.Audit(ctx, e) }

// AppID is the ID of account's bot, fresh when it had none.
func (t *TeamsStore) AppID(ctx context.Context, account kernel.AccountID, fresh kernel.ULID) (kernel.ULID, error) {
	return t.s.nameApp(ctx, "teams_app_config", account, fresh)
}

// OwnApp is account's own bot, false when it has entered none.
func (t *TeamsStore) OwnApp(ctx context.Context, account kernel.AccountID) (joining.App, bool, error) {
	return t.app(ctx, "account_id", account)
}

// AppByID is the account's bot id, false when it has no credentials.
func (t *TeamsStore) AppByID(ctx context.Context, id kernel.ULID) (joining.App, bool, error) {
	return t.app(ctx, "id", id)
}

func (t *TeamsStore) app(ctx context.Context, column string, value any) (joining.App, bool, error) {
	var app joining.App
	var id kernel.ULID
	var secret []byte
	err := tx.Q(ctx, t.s.db).QueryRow(ctx, `
SELECT account_id, id, tenant_id, app_id, client_secret_sealed, cloud FROM teams_app_config
WHERE `+column+` = $1 AND app_id IS NOT NULL`, value).Scan(&app.Account, &id, &app.Tenant, &app.AppID, &secret, &app.Cloud)
	if errors.Is(err, pgx.ErrNoRows) {
		return joining.App{}, false, nil
	}
	if err != nil {
		return joining.App{}, false, fmt.Errorf("read a Teams bot: %w", sql.Unavailable(err))
	}
	app.ID = id.String()
	if app.Secret, err = t.s.seal.OpenColumn(ctx, teamsClientSecret, []string{app.Account.UUID()}, secret); err != nil {
		return joining.App{}, false, fmt.Errorf("open the secret of a Teams bot: %w", err)
	}
	return app, true, nil
}

// SetApp sets the credentials of the bot AppID answered.
func (t *TeamsStore) SetApp(ctx context.Context, account kernel.AccountID, c joining.Credentials) error {
	secret, err := t.s.seal.SealColumn(ctx, teamsClientSecret, []string{account.UUID()}, c.Secret.Reveal())
	if err != nil {
		return fmt.Errorf("seal the secret of a Teams bot: %w", err)
	}
	return t.s.write(ctx, "write a Teams bot", `
UPDATE teams_app_config SET tenant_id = $2, app_id = $3, client_secret_sealed = $4, cloud = $5 WHERE account_id = $1`,
		account, c.Tenant, c.AppID, secret, string(c.Cloud))
}

// ClearApp forgets the credentials of account's bot and keeps its ID.
func (t *TeamsStore) ClearApp(ctx context.Context, account kernel.AccountID) error {
	return t.s.write(ctx, "forget a Teams bot", `
UPDATE teams_app_config SET tenant_id = NULL, app_id = NULL, client_secret_sealed = NULL, cloud = NULL WHERE account_id = $1`, account)
}

// DisconnectOwn forgets the teams of account that app connected.
func (t *TeamsStore) DisconnectOwn(ctx context.Context, account kernel.AccountID, app string) error {
	return t.s.disconnect(ctx, "disconnect a Teams bot", teamsConnections,
		`DELETE FROM teams_integrations WHERE account_id = $1 AND app_id = $2 RETURNING account_id`, account, app)
}

// SaveCode keeps the hash of a code that connects a team to account.
func (t *TeamsStore) SaveCode(ctx context.Context, hash []byte, account kernel.AccountID, expires time.Time) error {
	return t.s.write(ctx, "keep a code that connects a team", `
INSERT INTO teams_connect_codes (code_hash, account_id, expires_at) VALUES ($1, $2, $3)`, hash, account, expires)
}

// TakeCode deletes the code hash names and answers its account, false for one
// that is gone or expired by now.
func (t *TeamsStore) TakeCode(ctx context.Context, hash []byte, now time.Time) (kernel.AccountID, bool, error) {
	if !tx.In(ctx) {
		return kernel.AccountID{}, false, queue.ErrNoTransaction
	}
	var account kernel.AccountID
	err := tx.Q(ctx, t.s.db).QueryRow(ctx, `
DELETE FROM teams_connect_codes WHERE code_hash = $1 AND expires_at > $2 RETURNING account_id`, hash, now).Scan(&account)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.AccountID{}, false, nil
	}
	if err != nil {
		return kernel.AccountID{}, false, fmt.Errorf("take a code that connects a team: %w", sql.Unavailable(err))
	}
	return account, true, nil
}

// PruneCodes deletes the codes that have expired by now.
func (t *TeamsStore) PruneCodes(ctx context.Context, now time.Time) error {
	return t.s.write(ctx, "prune the codes that connect a team", `DELETE FROM teams_connect_codes WHERE expires_at <= $1`, now)
}

// ConnectTeam connects tm to its account, or changes the bot and the address the
// account reaches it by.
func (t *TeamsStore) ConnectTeam(ctx context.Context, tm joining.Team) error {
	err := t.s.write(ctx, "connect a team", `
INSERT INTO teams_integrations (account_id, team_id, app_id, name, renamed_at, service_url, connected_at)
VALUES ($1, $2, $3, $4, $6, $5, $6)
ON CONFLICT (account_id, team_id) DO UPDATE SET app_id = excluded.app_id, name = excluded.name, renamed_at = excluded.renamed_at,
    service_url = excluded.service_url, connected_at = excluded.connected_at`,
		tm.Account, tm.ID, tm.App, tm.Name, tm.Address, tm.ConnectedAt)
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.ConstraintName == "teams_integrations_team" {
		return joining.ErrTaken
	}
	return err
}

const selectTeam = `SELECT account_id, app_id, team_id, name, service_url, connected_at FROM teams_integrations `

// team is the one that where selects.
func (t *TeamsStore) team(ctx context.Context, where string, args ...any) (joining.Team, bool, error) {
	tm, err := scanTeam(tx.Q(ctx, t.s.db).QueryRow(ctx, selectTeam+where, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return joining.Team{}, false, nil
	}
	if err != nil {
		return joining.Team{}, false, fmt.Errorf("read a team: %w", sql.Unavailable(err))
	}
	return tm, true, nil
}

func scanTeam(row pgx.Row) (joining.Team, error) {
	var tm joining.Team
	err := row.Scan(&tm.Account, &tm.App, &tm.ID, &tm.Name, &tm.Address, &tm.ConnectedAt)
	return tm, err //nolint:wrapcheck // the callers name the read
}

// TeamOf is the team id that app connects, without its channels.
func (t *TeamsStore) TeamOf(ctx context.Context, app, id string) (joining.Team, bool, error) {
	return t.team(ctx, `WHERE app_id = $1 AND team_id = $2`, app, id)
}

// TeamWith is the first team of account's that has channel, without its
// channels.
func (t *TeamsStore) TeamWith(ctx context.Context, account kernel.AccountID, channel string) (joining.Team, bool, error) {
	return t.team(ctx, `WHERE account_id = $1 AND team_id IN (SELECT team_id FROM teams_channels WHERE account_id = $1 AND channel_id = $2)
ORDER BY team_id LIMIT 1`, account, channel)
}

// HoldTeam reads a team and keeps others from changing its channels until the
// caller's transaction ends.
func (t *TeamsStore) HoldTeam(ctx context.Context, key joining.Key) (joining.Team, bool, error) {
	if !tx.In(ctx) {
		return joining.Team{}, false, queue.ErrNoTransaction
	}
	return t.team(ctx, `WHERE account_id = $1 AND team_id = $2 FOR UPDATE`, key.Account, key.Team)
}

// Teams are account's, with their channels, each by name.
func (t *TeamsStore) Teams(ctx context.Context, account kernel.AccountID) ([]joining.Team, error) {
	// "C" makes the order the same whatever the database's collation is.
	//
	// The channels are read first: one of a team that is gone by the second
	// read is dropped, and no team is answered that has none only because it
	// was connected in between.
	rows, _ := tx.Q(ctx, t.s.db).Query(ctx, `
SELECT team_id, channel_id, name FROM teams_channels WHERE account_id = $1 ORDER BY lower(name) COLLATE "C", channel_id`, account)
	channels := map[string][]joining.Channel{}
	var id string
	var c joining.Channel
	if _, err := pgx.ForEachRow(rows, []any{&id, &c.ID, &c.Name}, func() error {
		channels[id] = append(channels[id], c)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read the channels of an account's teams: %w", sql.Unavailable(err))
	}
	rows, _ = tx.Q(ctx, t.s.db).Query(ctx, selectTeam+`WHERE account_id = $1 ORDER BY lower(name) COLLATE "C", team_id`, account)
	teams, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (joining.Team, error) { return scanTeam(row) })
	if err != nil {
		return nil, fmt.Errorf("read an account's teams: %w", sql.Unavailable(err))
	}
	for i := range teams {
		teams[i].Channels = channels[teams[i].ID]
	}
	return teams, nil
}

// MoveTeam sets the address of the team's bot API.
func (t *TeamsStore) MoveTeam(ctx context.Context, tm joining.Team) error {
	return t.s.write(ctx, "move a team", `UPDATE teams_integrations SET service_url = $3 WHERE account_id = $1 AND team_id = $2`,
		tm.Account, tm.ID, tm.Address)
}

// RenameTeam names the team, unless its name changed after at.
func (t *TeamsStore) RenameTeam(ctx context.Context, tm joining.Team, at time.Time) error {
	return t.s.write(ctx, "rename a team", `
UPDATE teams_integrations SET name = $3, renamed_at = $4 WHERE account_id = $1 AND team_id = $2 AND renamed_at <= $4`,
		tm.Account, tm.ID, tm.Name, at)
}

// DescribeTeam names a team that HoldTeam holds and makes channels all it has.
// The times of the changes stay as they are: an event that is under way may be
// newer than what Microsoft answered.
func (t *TeamsStore) DescribeTeam(ctx context.Context, tm joining.Team, channels []joining.Channel) error {
	ids, names := make([]string, 0, len(channels)), make([]string, 0, len(channels))
	for _, c := range channels {
		ids, names = append(ids, c.ID), append(names, c.Name)
	}
	if err := t.s.write(ctx, "name a team", `UPDATE teams_integrations SET name = $3 WHERE account_id = $1 AND team_id = $2`,
		tm.Account, tm.ID, tm.Name); err != nil {
		return err
	}
	if err := t.s.write(ctx, "forget the channels a team no longer has", `
DELETE FROM teams_channels WHERE account_id = $1 AND team_id = $2 AND channel_id <> ALL ($3::text[])`, tm.Account, tm.ID, ids); err != nil {
		return err
	}
	return t.s.write(ctx, "write a team's channels", `
INSERT INTO teams_channels (account_id, team_id, channel_id, name, changed_at)
SELECT $1, $2, c.id, c.name, $5 FROM unnest($3::text[], $4::text[]) AS c (id, name)
ON CONFLICT (account_id, channel_id, team_id) DO UPDATE SET name = excluded.name`, tm.Account, tm.ID, ids, names, tm.ConnectedAt)
}

// SetChannel adds or renames a channel of the team, unless it changed after at.
// A team that is no longer connected gets none.
func (t *TeamsStore) SetChannel(ctx context.Context, tm joining.Team, c joining.Channel, at time.Time) error {
	return t.s.write(ctx, "write a team's channel", `
WITH held AS (SELECT account_id, team_id FROM teams_integrations WHERE account_id = $1 AND team_id = $2 FOR UPDATE)
INSERT INTO teams_channels AS c (account_id, team_id, channel_id, name, changed_at) SELECT account_id, team_id, $3, $4, $5 FROM held
ON CONFLICT (account_id, channel_id, team_id) DO UPDATE SET name = excluded.name, changed_at = excluded.changed_at
WHERE c.changed_at <= excluded.changed_at`, tm.Account, tm.ID, c.ID, c.Name, at)
}

// DeleteChannel forgets a channel of the team.
func (t *TeamsStore) DeleteChannel(ctx context.Context, tm joining.Team, channel string) error {
	return t.s.write(ctx, "forget a team's channel", `
WITH held AS (SELECT account_id, team_id FROM teams_integrations WHERE account_id = $1 AND team_id = $2 FOR UPDATE)
DELETE FROM teams_channels c USING held WHERE c.account_id = held.account_id AND c.team_id = held.team_id AND c.channel_id = $3`,
		tm.Account, tm.ID, channel)
}

// DisconnectTeam forgets the team id that was connected with app by at.
func (t *TeamsStore) DisconnectTeam(ctx context.Context, app, id string, at time.Time) error {
	return t.s.disconnect(ctx, "disconnect a team", teamsConnections,
		`DELETE FROM teams_integrations WHERE app_id = $1 AND team_id = $2 AND connected_at <= $3 RETURNING account_id`, app, id, at)
}

var _ joining.Store = (*TeamsStore)(nil)
