package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/chat"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var _ chat.Store = (*Store)(nil)

const grantColumns = `SELECT account_id, id, name, system, channel_id, created_at, version FROM chat_channel_grants`

func scanGrant(row pgx.Row) (chat.Grant, error) {
	var g chat.Grant
	err := row.Scan(&g.Account, &g.ID, &g.Name, &g.System, &g.Channel, &g.CreatedAt, &g.Version)
	return g, err //nolint:wrapcheck // callers name the read
}

// ChatGrants lists acct's grants of system, of every system when empty.
func (s *Store) ChatGrants(ctx context.Context, acct kernel.AccountID, system accessapi.ChatSystem, after kernel.ULID, limit int) ([]chat.Grant, error) {
	rows, err := tx.Q(ctx, s.db).Query(ctx, grantColumns+`
		WHERE account_id = $1 AND ($2 = '' OR system = $2) AND ($3::uuid IS NULL OR id > $3) ORDER BY id LIMIT $4`,
		acct, string(system), after, limit)
	if err != nil {
		return nil, fmt.Errorf("access: list chat grants: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (chat.Grant, error) { return scanGrant(r) })
	if err != nil {
		return nil, fmt.Errorf("access: list chat grants: %w", sql.Unavailable(err))
	}
	return out, nil
}

// ChatGrant reads acct's grant id.
func (s *Store) ChatGrant(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (chat.Grant, error) {
	g, err := scanGrant(tx.Q(ctx, s.db).QueryRow(ctx, grantColumns+` WHERE account_id = $1 AND id = $2`, acct, id))
	return g, read(err, "managed user group integration", id)
}

// CreateChatGrant creates g and records e.
func (s *Store) CreateChatGrant(ctx context.Context, g chat.Grant, e kernel.AuditEntry) error {
	return s.recordAccount(ctx, e, func(ctx context.Context, q tx.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO chat_channel_grants (account_id, id, name, system, channel_id, created_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, g.Account, g.ID, g.Name, g.System, g.Channel, g.CreatedAt)
		return s.grantWritten(ctx, q, g, err)
	})
}

// UpdateChatGrant writes g's name and channel and records e, unless expect
// does not accept the grant's version.
func (s *Store) UpdateChatGrant(ctx context.Context, g chat.Grant, expect kernel.Expect, e kernel.AuditEntry) error {
	return s.recordAccount(ctx, e, func(ctx context.Context, q tx.Querier) error {
		if err := lockGrant(ctx, q, g.Account, g.ID, expect); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE chat_channel_grants SET name = $3, channel_id = $4, version = version + 1
			WHERE account_id = $1 AND id = $2`, g.Account, g.ID, g.Name, g.Channel)
		return s.grantWritten(ctx, q, g, err)
	})
}

func (s *Store) grantWritten(ctx context.Context, q tx.Querier, g chat.Grant, err error) error {
	if duplicate(err) {
		return &chat.Taken{System: g.System}
	}
	if err != nil {
		return fmt.Errorf("access: write chat grant: %w", sql.Unavailable(err))
	}
	return s.bumpAuthz(ctx, q, g.Account)
}

// DeleteChatGrant deletes acct's grant id with its bindings and records e,
// unless expect does not accept the grant's version.
func (s *Store) DeleteChatGrant(ctx context.Context, acct kernel.AccountID, id kernel.ULID, expect kernel.Expect, e kernel.AuditEntry) error {
	return s.recordAccount(ctx, e, func(ctx context.Context, q tx.Querier) error {
		if err := lockGrant(ctx, q, acct, id, expect); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM chat_channel_grants WHERE account_id = $1 AND id = $2`, acct, id); err != nil {
			return fmt.Errorf("access: delete chat grant: %w", sql.Unavailable(err))
		}
		if err := unbindActor(ctx, q, acct, binding.ActorChatChannel, id); err != nil {
			return err
		}
		return s.bumpAuthz(ctx, q, acct)
	})
}

func lockGrant(ctx context.Context, q tx.Querier, acct kernel.AccountID, id kernel.ULID, expect kernel.Expect) error {
	g, err := scanGrant(q.QueryRow(ctx, grantColumns+` WHERE account_id = $1 AND id = $2 FOR UPDATE`, acct, id))
	if err != nil {
		return read(err, "managed user group integration", id)
	}
	return expect.Check(g.Version) //nolint:wrapcheck // kernel.ErrStale, answered as it is
}

// ChannelGrant finds the grant of acct's channel, zero without one.
func (s *Store) ChannelGrant(ctx context.Context, acct kernel.AccountID, system accessapi.ChatSystem, channel string) (kernel.ULID, error) {
	g, err := scanGrant(tx.Q(ctx, s.db).QueryRow(ctx, grantColumns+`
		WHERE account_id = $1 AND system = $2 AND channel_id = $3`, acct, system, channel))
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.ULID{}, nil
	}
	return g.ID, read(err, "chat channel", channel)
}

// personColumns are the condition on account_users that finds a chat ID.
// Entra writes an object ID in either case.
var personColumns = map[accessapi.ChatSystem]string{
	accessapi.Slack:          `u.slack_member_id = $2`,
	accessapi.MicrosoftTeams: `lower(u.teams_user_id) = lower($2)`,
}

// ChatPerson finds acct's one active managed user with the chat ID.
func (s *Store) ChatPerson(ctx context.Context, acct kernel.AccountID, system accessapi.ChatSystem, id string) (chat.Person, bool, error) {
	where, ok := personColumns[system]
	if !ok || id == "" {
		return chat.Person{}, false, nil
	}
	rows, err := tx.Q(ctx, s.db).Query(ctx, `SELECT m.id, m.login, u.latest_groups
		FROM account_users u JOIN members m ON m.id = u.member_id
		WHERE u.account_id = $1 AND m.status = 'active' AND `+where+` LIMIT 2`, acct, id)
	if err != nil {
		return chat.Person{}, false, fmt.Errorf("access: find the managed user of a chat ID: %w", sql.Unavailable(err))
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (chat.Person, error) {
		var p chat.Person
		return p, r.Scan(&p.Member, &p.Login, &p.Groups)
	})
	if err != nil {
		return chat.Person{}, false, fmt.Errorf("access: find the managed user of a chat ID: %w", sql.Unavailable(err))
	}
	if len(found) != 1 {
		return chat.Person{}, false, nil
	}
	return found[0], true, nil
}

// ChatLogin evaluates the login policies of r's account on r. The account's
// lock orders it with changes of the policies and of the scheme.
func (s *Store) ChatLogin(ctx context.Context, r accessapi.ChatRequest) ([]binding.Binding, error) {
	var grants []binding.Binding
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		grants = nil
		scheme, err := lockAccount(ctx, tx.Q(ctx, s.db), r.Account)
		if errors.Is(err, port.ErrNotFound) || err == nil && (scheme != accessapi.LoginPolicies || s.login == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		spaces, roles, err := s.loginMetadata(ctx, r.Account)
		if err != nil {
			return err
		}
		decision, err := s.login.EvaluateLogin(ctx, accessapi.LoginRequest{Account: r.Account, At: r.At, Chat: &r, Spaces: spaces, Roles: roles})
		if err != nil {
			return err //nolint:wrapcheck // the evaluator names the operation
		}
		if !decision.HasPolicies || !decision.Allow {
			return nil
		}
		// A policy that names a role or space the account lacks grants nothing.
		if named, valid := loginGrants(r.Account, decision, spaces, roles); valid {
			grants = named
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("access: evaluate the login policies of a chat request: %w", sql.Unavailable(err))
	}
	return grants, nil
}
