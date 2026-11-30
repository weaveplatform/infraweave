package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// scimClientColumns are what scanSCIMClient reads, in its order.
const scimClientColumns = `organization_id, id, identity_provider_id, secret_hash, created_at`

func scanSCIMClient(r pgx.Row) (scim.Client, error) {
	var c scim.Client
	err := r.Scan(&c.OrganizationID, &c.ID, &c.ProviderID, &c.SecretHash, &c.CreatedAt)
	return c, err //nolint:wrapcheck // the caller names the read
}

// SCIMClient reads the SCIM client of org's provider.
func (s *Store) SCIMClient(ctx context.Context, org kernel.OrganizationID, provider kernel.ULID) (scim.Client, error) {
	c, err := scanSCIMClient(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+scimClientColumns+`
		FROM scim_clients WHERE organization_id = $1 AND identity_provider_id = $2`, org, provider))
	return c, read(err, "SCIM client of identity provider", provider)
}

// SCIMClientByID reads the SCIM client id.
func (s *Store) SCIMClientByID(ctx context.Context, id kernel.ULID) (scim.Client, error) {
	c, err := scanSCIMClient(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+scimClientColumns+`
		FROM scim_clients WHERE id = $1`, id))
	return c, read(err, "SCIM client", id)
}

// CreateSCIMClient inserts c and records e; a provider with a client is
// scim.ErrExists.
func (s *Store) CreateSCIMClient(ctx context.Context, c scim.Client, e kernel.OrganizationAuditEntry) error {
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO scim_clients
			(organization_id, id, identity_provider_id, secret_hash, created_at)
			VALUES ($1, $2, $3, $4, $5)`, c.OrganizationID, c.ID, c.ProviderID, c.SecretHash, c.CreatedAt)
		if unique(err) {
			return fmt.Errorf("%w: the identity provider has a SCIM client", scim.ErrExists)
		}
		if err != nil {
			return fmt.Errorf("access: create SCIM client: %w", sql.Unavailable(err))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("create SCIM client: %w", err)
	}
	return nil
}

// ReplaceSCIMClient replaces next's provider's client with next and
// records e, revoking the old client's sessions, which it returns.
func (s *Store) ReplaceSCIMClient(ctx context.Context, next scim.Client, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	var ids []kernel.ULID
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		var old kernel.ULID
		if err := q.QueryRow(ctx, `SELECT id FROM scim_clients
			WHERE organization_id = $1 AND identity_provider_id = $2 FOR UPDATE`,
			next.OrganizationID, next.ProviderID).Scan(&old); err != nil {
			return read(err, "SCIM client of identity provider", next.ProviderID)
		}
		var err error
		if ids, err = revokeSCIMClient(ctx, q, next.OrganizationID, old); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE scim_clients SET id = $2, secret_hash = $3, created_at = $4
			WHERE id = $1`, old, next.ID, next.SecretHash, next.CreatedAt); err != nil {
			return fmt.Errorf("access: reset SCIM client: %w", sql.Unavailable(err))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reset SCIM client: %w", err)
	}
	return ids, nil
}

// DeleteSCIMClient deletes org's provider's client and records e,
// revoking its sessions, which it returns.
func (s *Store) DeleteSCIMClient(ctx context.Context, org kernel.OrganizationID, provider kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	var ids []kernel.ULID
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		var id kernel.ULID
		if err := q.QueryRow(ctx, `DELETE FROM scim_clients
			WHERE organization_id = $1 AND identity_provider_id = $2 RETURNING id`, org, provider).
			Scan(&id); err != nil {
			return read(err, "SCIM client of identity provider", provider)
		}
		var err error
		ids, err = revokeSCIMClient(ctx, q, org, id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("delete SCIM client: %w", err)
	}
	return ids, nil
}

// revokeSCIMClient revokes the client id's live sessions on every
// replica and returns them.
func revokeSCIMClient(ctx context.Context, q tx.Querier, org kernel.OrganizationID, id kernel.ULID) ([]kernel.ULID, error) {
	revoked, err := revoke(ctx, q, `organization_id = $1 AND actor_kind = 'scim' AND actor_id = $2`, org, id)
	ids := make([]kernel.ULID, 0, len(revoked))
	for _, ss := range revoked {
		ids = append(ids, ss.ID)
	}
	return ids, err
}

// unique reports a unique violation.
func unique(err error) bool {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pe.Code == "23505"
}

// scimUserColumns are what scanSCIMUser reads, in its order, from
// scim_users as u.
const scimUserColumns = `u.id, u.member_id, u.subject, coalesce(u.external_id, ''), u.user_name,
	u.given_name, u.family_name, u.formatted_name, u.display_name, u.email, u.active,
	u.provisioned_at, u.updated_at, u.version`

func scanSCIMUser(r pgx.Row) (scim.User, error) {
	var u scim.User
	err := r.Scan(&u.ID, &u.MemberID, &u.Subject, &u.ExternalID, &u.UserName, &u.Name.Given,
		&u.Name.Family, &u.Name.Formatted, &u.DisplayName, &u.Email, &u.Active, &u.ProvisionedAt,
		&u.UpdatedAt, &u.Version)
	return u, err //nolint:wrapcheck // the caller names the read
}

// nullable is s, or NULL when it is empty.
func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// CreateSCIMUser provisions u at sc's provider and records e, in one
// transaction under the organization's row lock, which sign-ins and
// invites take too, so a sign-in and a provisioning of one identity never
// both create its member. It adopts the member holding the identity
// u.Subject when no user of the provider is it, else the one pending
// member invited under u.UserName, which keeps the accounts its invites
// admit it to, else creates a pending member; an adopted member follows
// u.Active, and a created one is deactivated when u is not active.
func (s *Store) CreateSCIMUser(ctx context.Context, sc scim.Scope, u scim.User, e kernel.OrganizationAuditEntry) (scim.User, []kernel.ULID, error) {
	org, p := sc.Client.OrganizationID, sc.Provider.ID
	var ids []kernel.ULID
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		if _, err := q.Exec(ctx, `SELECT 1 FROM organizations WHERE id = $1 FOR NO KEY UPDATE`,
			org); err != nil {
			return fmt.Errorf("access: lock organization: %w", sql.Unavailable(err))
		}
		var (
			m      kernel.MemberID
			status string
		)
		err := q.QueryRow(ctx, `SELECT m.id, m.status FROM member_identities i
			JOIN members m ON m.organization_id = i.organization_id AND m.id = i.member_id
			WHERE i.identity_provider_id = $1 AND i.subject = $2 FOR UPDATE OF m`, p, u.Subject).
			Scan(&m, &status)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			invited, err := invitedMember(ctx, q, org, u.UserName)
			if err != nil {
				return err
			}
			m, status = invited, "pending"
			if m.IsZero() {
				if m = kernel.NewMemberID(); !u.Active {
					status = "deactivated"
				}
				if _, err := q.Exec(ctx, `INSERT INTO members (organization_id, id, login, name, email, status)
					VALUES ($1, $2, $3, $4, $5, $6)`, org, m, u.UserName, u.MemberName(), u.Email, status); err != nil {
					return fmt.Errorf("access: create member: %w", sql.Unavailable(err))
				}
			}
			if _, err := q.Exec(ctx, `INSERT INTO member_identities
					(organization_id, member_id, identity_provider_id, subject, login)
				VALUES ($1, $2, $3, $4, $5)`, org, m, p, u.Subject, u.UserName); err != nil {
				return fmt.Errorf("access: record identity: %w", sql.Unavailable(err))
			}
		case err != nil:
			return fmt.Errorf("access: read identity: %w", sql.Unavailable(err))
		}
		u.MemberID = m
		if err := insertSCIMUser(ctx, q, org, p, u); err != nil {
			return err
		}
		if ids, err = s.follow(ctx, q, org, m, status, u.Active); err != nil {
			return err
		}
		created, err := scanSCIMUser(q.QueryRow(ctx, `SELECT `+scimUserColumns+` FROM scim_users u
			WHERE u.id = $1`, u.ID))
		u = created
		return read(err, "SCIM user", u.ID)
	})
	if err != nil {
		return scim.User{}, nil, fmt.Errorf("provision SCIM user: %w", err)
	}
	return u, ids, nil
}

// invitedMember is the pending member invited under login, locked, or
// the zero ID when none or several are, as a sign-in reads them; several
// leave the choice to the member's own sign-in.
func invitedMember(ctx context.Context, q tx.Querier, org kernel.OrganizationID, login string) (kernel.MemberID, error) {
	rows, err := q.Query(ctx, `SELECT id FROM members
		WHERE organization_id = $1 AND login = $2 AND status = 'pending'
		ORDER BY id LIMIT 2 FOR UPDATE`, org, login)
	if err != nil {
		return kernel.MemberID{}, fmt.Errorf("access: read pending members: %w", sql.Unavailable(err))
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[kernel.MemberID])
	if err != nil {
		return kernel.MemberID{}, fmt.Errorf("access: read pending members: %w", sql.Unavailable(err))
	}
	if len(ids) != 1 {
		return kernel.MemberID{}, nil
	}
	return ids[0], nil
}

func insertSCIMUser(ctx context.Context, q tx.Querier, org kernel.OrganizationID, p kernel.ULID, u scim.User) error {
	_, err := q.Exec(ctx, `INSERT INTO scim_users (organization_id, member_id, identity_provider_id,
			id, subject, external_id, user_name, given_name, family_name, formatted_name, display_name,
			email, active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		org, u.MemberID, p, u.ID, u.Subject, nullable(u.ExternalID), u.UserName, u.Name.Given,
		u.Name.Family, u.Name.Formatted, u.DisplayName, u.Email, u.Active)
	if unique(err) {
		return fmt.Errorf("%w: a user of the identity provider has the userName %q or is its member",
			scim.ErrUniqueness, u.UserName)
	}
	if err != nil {
		return fmt.Errorf("access: create SCIM user: %w", sql.Unavailable(err))
	}
	return nil
}

// follow makes the member m, whose status is status, follow active: a
// member that is not deactivated is deactivated when active is false, and
// a deactivated one is restored when it is true. It returns the sessions
// a deactivation revoked.
func (s *Store) follow(ctx context.Context, q tx.Querier, org kernel.OrganizationID, m kernel.MemberID, status string, active bool) ([]kernel.ULID, error) {
	switch {
	case !active && status != "deactivated":
		return deactivate(ctx, q, org, m)
	case active && status == "deactivated":
		return nil, reactivate(ctx, q, org, m)
	}
	return nil, nil
}

// deactivate deactivates org's member id, disables its personal keys as
// DEPROVISIONED and revokes its sessions and its keys' on every replica,
// returning them. A member that does not exist is port.ErrNotFound.
func deactivate(ctx context.Context, q tx.Querier, org kernel.OrganizationID, id kernel.MemberID) ([]kernel.ULID, error) {
	tag, err := q.Exec(ctx, `UPDATE members SET status = 'deactivated'
		WHERE organization_id = $1 AND id = $2`, org, id)
	if err != nil {
		return nil, fmt.Errorf("access: deactivate member: %w", sql.Unavailable(err))
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("%w: member %s", port.ErrNotFound, id)
	}
	rows, err := q.Query(ctx, `UPDATE api_keys SET disabled_at = coalesce(disabled_at, now()),
			disabled_reason = coalesce(disabled_reason, 'DEPROVISIONED'), version = version + 1
		WHERE owner_user_id = $1 AND deleted_at IS NULL RETURNING id`, id)
	if err != nil {
		return nil, fmt.Errorf("access: disable personal keys: %w", sql.Unavailable(err))
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[kernel.ULID])
	if err != nil {
		return nil, fmt.Errorf("access: disable personal keys: %w", sql.Unavailable(err))
	}
	revoked, err := revoke(ctx, q, `organization_id = $1 AND (member_id = $2
		OR (actor_kind = 'api_key' AND actor_id = ANY($3)))`, org, id, keys)
	ids := make([]kernel.ULID, 0, len(revoked))
	for _, ss := range revoked {
		ids = append(ids, ss.ID)
	}
	return ids, err
}

// reactivate restores org's deactivated member id: active when it has
// signed in, else pending until it does. Its personal keys stay disabled,
// as their owner re-enables the ones it still wants.
func reactivate(ctx context.Context, q tx.Querier, org kernel.OrganizationID, id kernel.MemberID) error {
	if _, err := q.Exec(ctx, `UPDATE members
		SET status = CASE WHEN last_seen_at IS NULL THEN 'pending' ELSE 'active' END
		WHERE organization_id = $1 AND id = $2 AND status = 'deactivated'`, org, id); err != nil {
		return fmt.Errorf("access: reactivate member: %w", sql.Unavailable(err))
	}
	return nil
}

// SCIMUser reads sc's provider's user id.
func (s *Store) SCIMUser(ctx context.Context, sc scim.Scope, id kernel.ULID) (scim.User, error) {
	u, err := scanSCIMUser(tx.Q(ctx, s.db).QueryRow(ctx, `SELECT `+scimUserColumns+`
		FROM scim_users u WHERE u.identity_provider_id = $1 AND u.id = $2`, sc.Provider.ID, id))
	return u, read(err, "SCIM user", id)
}

// userFilters are each user filter's condition on scim_users as u, its
// value $2.
var userFilters = map[string]string{
	scim.FilterUserName:    `lower(u.user_name) = lower($2)`,
	scim.FilterExternalID:  `u.external_id = $2`,
	scim.FilterDisplayName: `u.display_name = $2`,
	scim.FilterID:          `u.id = $2::uuid`,
}

// groupFilters are each group filter's condition on scim_groups as g.
var groupFilters = map[string]string{
	scim.FilterDisplayName: `g.display_name = $2`,
	scim.FilterExternalID:  `g.external_id = $2`,
	scim.FilterID:          `g.id = $2::uuid`,
	scim.FilterMember: `EXISTS (SELECT 1 FROM scim_group_members gm
		JOIN scim_users u ON u.member_id = gm.member_id AND u.identity_provider_id = g.identity_provider_id
		WHERE gm.group_id = g.id AND u.id = $2::uuid)`,
}

// where is f's condition from conds and its value, TRUE for no filter. An
// id that cannot be one matches nothing, and an attribute conds lacks is
// scim.ErrInvalidFilter.
func where(conds map[string]string, f *scim.Filter) (string, any, error) {
	if f == nil {
		return `$2::text IS NULL`, nil, nil
	}
	cond, ok := conds[f.Attr]
	if !ok {
		return "", nil, fmt.Errorf("%w: %s", scim.ErrInvalidFilter, f.Attr)
	}
	if f.Attr != scim.FilterID && f.Attr != scim.FilterMember {
		return cond, f.Value, nil
	}
	id, err := kernel.ParseULID(f.Value)
	if err != nil {
		return `FALSE AND $2::uuid IS NULL`, nil, nil
	}
	return cond, id, nil
}

// SCIMUsers are up to limit of sc's provider's users f matches, in id
// order from offset, and how many match.
func (s *Store) SCIMUsers(ctx context.Context, sc scim.Scope, f *scim.Filter, offset, limit int) ([]scim.User, int, error) {
	cond, arg, err := where(userFilters, f)
	if err != nil {
		return nil, 0, err
	}
	q := tx.Q(ctx, s.db)
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM scim_users u
		WHERE u.identity_provider_id = $1 AND `+cond, sc.Provider.ID, arg).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("access: count SCIM users: %w", sql.Unavailable(err))
	}
	rows, err := q.Query(ctx, `SELECT `+scimUserColumns+` FROM scim_users u
		WHERE u.identity_provider_id = $1 AND `+cond+` ORDER BY u.id OFFSET $3 LIMIT $4`,
		sc.Provider.ID, arg, offset, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("access: list SCIM users: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (scim.User, error) { return scanSCIMUser(r) })
	if err != nil {
		return nil, 0, fmt.Errorf("access: list SCIM users: %w", sql.Unavailable(err))
	}
	return out, total, nil
}

// UpdateSCIMUser writes u, of version, and records e. A subject change moves the member's identity, refused with
// scim.ErrUniqueness when another member holds the new one.
func (s *Store) UpdateSCIMUser(ctx context.Context, sc scim.Scope, u scim.User, version int64, e kernel.OrganizationAuditEntry) (scim.User, []kernel.ULID, error) {
	org, p := sc.Client.OrganizationID, sc.Provider.ID
	var ids []kernel.ULID
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		cur, err := scanSCIMUser(q.QueryRow(ctx, `SELECT `+scimUserColumns+` FROM scim_users u
			WHERE u.identity_provider_id = $1 AND u.id = $2 FOR UPDATE`, p, u.ID))
		if err != nil {
			return read(err, "SCIM user", u.ID)
		}
		if cur.Version != version {
			return fmt.Errorf("%w: SCIM user %s", scim.ErrConflict, u.ID)
		}
		if u.Subject != cur.Subject {
			_, err := q.Exec(ctx, `UPDATE member_identities SET subject = $3, login = $4
				WHERE identity_provider_id = $1 AND subject = $2`, p, cur.Subject, u.Subject, u.UserName)
			if unique(err) {
				return fmt.Errorf("%w: another member holds the subject %q", scim.ErrUniqueness, u.Subject)
			}
			if err != nil {
				return fmt.Errorf("access: move identity: %w", sql.Unavailable(err))
			}
		}
		_, err = q.Exec(ctx, `UPDATE scim_users SET subject = $2, external_id = $3, user_name = $4,
				given_name = $5, family_name = $6, formatted_name = $7, display_name = $8, email = $9,
				active = $10, updated_at = now(), version = version + 1
			WHERE id = $1`, u.ID, u.Subject, nullable(u.ExternalID), u.UserName, u.Name.Given,
			u.Name.Family, u.Name.Formatted, u.DisplayName, u.Email, u.Active)
		if unique(err) {
			return fmt.Errorf("%w: a user of the identity provider has the userName %q", scim.ErrUniqueness, u.UserName)
		}
		if err != nil {
			return fmt.Errorf("access: update SCIM user: %w", sql.Unavailable(err))
		}
		if _, err := q.Exec(ctx, `UPDATE members SET name = $3, email = $4
			WHERE organization_id = $1 AND id = $2`, org, cur.MemberID, u.MemberName(), u.Email); err != nil {
			return fmt.Errorf("access: update member: %w", sql.Unavailable(err))
		}
		if u.Active != cur.Active {
			status := "deactivated"
			if cur.Active {
				status = "active"
			}
			if ids, err = s.follow(ctx, q, org, cur.MemberID, status, u.Active); err != nil {
				return err
			}
		}
		updated, err := scanSCIMUser(q.QueryRow(ctx, `SELECT `+scimUserColumns+` FROM scim_users u
			WHERE u.id = $1`, u.ID))
		u = updated
		return read(err, "SCIM user", u.ID)
	})
	if err != nil {
		return scim.User{}, nil, fmt.Errorf("update SCIM user: %w", err)
	}
	return u, ids, nil
}

// DeleteSCIMUser deactivates the member of sc's provider's user id,
// removes it from the provider's groups, deletes the user and records e.
// The identity stays, so a sign-in through
// it reaches the deactivated member and is refused.
func (s *Store) DeleteSCIMUser(ctx context.Context, sc scim.Scope, id kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	org, p := sc.Client.OrganizationID, sc.Provider.ID
	var ids []kernel.ULID
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		var m kernel.MemberID
		if err := q.QueryRow(ctx, `DELETE FROM scim_users WHERE identity_provider_id = $1 AND id = $2
			RETURNING member_id`, p, id).Scan(&m); err != nil {
			return read(err, "SCIM user", id)
		}
		if _, err := q.Exec(ctx, `DELETE FROM scim_group_members WHERE member_id = $2
			AND group_id IN (SELECT id FROM scim_groups WHERE identity_provider_id = $1)`, p, m); err != nil {
			return fmt.Errorf("access: remove SCIM group memberships: %w", sql.Unavailable(err))
		}
		var err error
		ids, err = deactivate(ctx, q, org, m)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("delete SCIM user %s: %w", id, err)
	}
	return ids, nil
}

// scimGroupColumns are what scanSCIMGroup reads, in its order, from
// scim_groups as g.
const scimGroupColumns = `g.id, g.display_name, coalesce(g.external_id, ''), g.created_at,
	g.updated_at, g.version`

func scanSCIMGroup(r pgx.Row) (scim.Group, error) {
	var g scim.Group
	err := r.Scan(&g.ID, &g.DisplayName, &g.ExternalID, &g.CreatedAt, &g.UpdatedAt, &g.Version)
	return g, err //nolint:wrapcheck // the caller names the read
}

// groupMembers reads the members of each of groups, by the users of the
// provider p, in user id order.
func groupMembers(ctx context.Context, q tx.Querier, p kernel.ULID, groups []scim.Group) error {
	if len(groups) == 0 {
		return nil
	}
	ids := make([]kernel.ULID, len(groups))
	at := make(map[kernel.ULID]int, len(groups))
	for i, g := range groups {
		ids[i], at[g.ID] = g.ID, i
		groups[i].Members = []scim.GroupMember{}
	}
	rows, err := q.Query(ctx, `SELECT gm.group_id, u.id,
			CASE WHEN u.display_name <> '' THEN u.display_name ELSE u.user_name END
		FROM scim_group_members gm
		JOIN scim_users u ON u.member_id = gm.member_id AND u.identity_provider_id = $1
		WHERE gm.group_id = ANY($2) ORDER BY u.id`, p, ids)
	if err != nil {
		return fmt.Errorf("access: read SCIM group members: %w", sql.Unavailable(err))
	}
	defer rows.Close()
	for rows.Next() {
		var (
			g, u    kernel.ULID
			display string
		)
		if err := rows.Scan(&g, &u, &display); err != nil {
			return fmt.Errorf("access: read SCIM group members: %w", sql.Unavailable(err))
		}
		i := at[g]
		groups[i].Members = append(groups[i].Members, scim.GroupMember{Value: u.String(), Display: display})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("access: read SCIM group members: %w", sql.Unavailable(err))
	}
	return nil
}

// memberIDs are the members of the provider p's users ms names; a value
// that names none is scim.ErrInvalidValue.
func memberIDs(ctx context.Context, q tx.Querier, p kernel.ULID, ms []scim.GroupMember) ([]kernel.MemberID, error) {
	users := make([]kernel.ULID, 0, len(ms))
	for _, m := range ms {
		u, err := kernel.ParseULID(m.Value)
		if err != nil {
			return nil, fmt.Errorf("%w: no user %q", scim.ErrInvalidValue, m.Value)
		}
		users = append(users, u)
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT member_id FROM scim_users
		WHERE identity_provider_id = $1 AND id = ANY($2)`, p, users)
	if err != nil {
		return nil, fmt.Errorf("access: read SCIM users: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[kernel.MemberID])
	if err != nil {
		return nil, fmt.Errorf("access: read SCIM users: %w", sql.Unavailable(err))
	}
	distinct := map[kernel.ULID]bool{}
	for _, u := range users {
		distinct[u] = true
	}
	if len(out) != len(distinct) {
		return nil, fmt.Errorf("%w: a member is no user of the identity provider", scim.ErrInvalidValue)
	}
	return out, nil
}

// setGroupMembers replaces the group id's members with ms.
func setGroupMembers(ctx context.Context, q tx.Querier, p, id kernel.ULID, ms []scim.GroupMember) error {
	members, err := memberIDs(ctx, q, p, ms)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `DELETE FROM scim_group_members WHERE group_id = $1`, id); err != nil {
		return fmt.Errorf("access: replace SCIM group members: %w", sql.Unavailable(err))
	}
	if _, err := q.Exec(ctx, `INSERT INTO scim_group_members (group_id, member_id)
		SELECT $1, unnest($2::uuid[])`, id, members); err != nil {
		return fmt.Errorf("access: replace SCIM group members: %w", sql.Unavailable(err))
	}
	return nil
}

// readGroup reads the provider p's group id with its members.
func readGroup(ctx context.Context, q tx.Querier, p, id kernel.ULID, lock string) (scim.Group, error) {
	g, err := scanSCIMGroup(q.QueryRow(ctx, `SELECT `+scimGroupColumns+` FROM scim_groups g
		WHERE g.identity_provider_id = $1 AND g.id = $2 `+lock, p, id))
	if err != nil {
		return scim.Group{}, read(err, "SCIM group", id)
	}
	gs := []scim.Group{g}
	if err := groupMembers(ctx, q, p, gs); err != nil {
		return scim.Group{}, err
	}
	return gs[0], nil
}

// CreateSCIMGroup inserts g at sc's provider with its members and records
// e.
func (s *Store) CreateSCIMGroup(ctx context.Context, sc scim.Scope, g scim.Group, e kernel.OrganizationAuditEntry) (scim.Group, error) {
	p := sc.Provider.ID
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO scim_groups (organization_id, identity_provider_id, id,
			display_name, external_id) VALUES ($1, $2, $3, $4, $5)`,
			sc.Client.OrganizationID, p, g.ID, g.DisplayName, nullable(g.ExternalID))
		if unique(err) {
			return fmt.Errorf("%w: a group of the identity provider has the displayName %q",
				scim.ErrUniqueness, g.DisplayName)
		}
		if err != nil {
			return fmt.Errorf("access: create SCIM group: %w", sql.Unavailable(err))
		}
		if err := setGroupMembers(ctx, q, p, g.ID, g.Members); err != nil {
			return err
		}
		g, err = readGroup(ctx, q, p, g.ID, "")
		return err
	})
	if err != nil {
		return scim.Group{}, fmt.Errorf("provision SCIM group: %w", err)
	}
	return g, nil
}

// SCIMGroup reads sc's provider's group id; it is scim.Store's Group.
func (s *Store) SCIMGroup(ctx context.Context, sc scim.Scope, id kernel.ULID) (scim.Group, error) {
	return readGroup(ctx, tx.Q(ctx, s.db), sc.Provider.ID, id, "")
}

// SCIMGroups are as SCIMUsers are, for groups; it is scim.Store's Groups.
func (s *Store) SCIMGroups(ctx context.Context, sc scim.Scope, f *scim.Filter, offset, limit int) ([]scim.Group, int, error) {
	cond, arg, err := where(groupFilters, f)
	if err != nil {
		return nil, 0, err
	}
	q := tx.Q(ctx, s.db)
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM scim_groups g
		WHERE g.identity_provider_id = $1 AND `+cond, sc.Provider.ID, arg).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("access: count SCIM groups: %w", sql.Unavailable(err))
	}
	rows, err := q.Query(ctx, `SELECT `+scimGroupColumns+` FROM scim_groups g
		WHERE g.identity_provider_id = $1 AND `+cond+` ORDER BY g.id OFFSET $3 LIMIT $4`,
		sc.Provider.ID, arg, offset, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("access: list SCIM groups: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (scim.Group, error) { return scanSCIMGroup(r) })
	if err != nil {
		return nil, 0, fmt.Errorf("access: list SCIM groups: %w", sql.Unavailable(err))
	}
	if err := groupMembers(ctx, q, sc.Provider.ID, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// UpdateSCIMGroup writes g, of version, with its members, and records e.
func (s *Store) UpdateSCIMGroup(ctx context.Context, sc scim.Scope, g scim.Group, version int64, e kernel.OrganizationAuditEntry) (scim.Group, error) {
	p := sc.Provider.ID
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		cur, err := scanSCIMGroup(q.QueryRow(ctx, `SELECT `+scimGroupColumns+` FROM scim_groups g
			WHERE g.identity_provider_id = $1 AND g.id = $2 FOR UPDATE`, p, g.ID))
		if err != nil {
			return read(err, "SCIM group", g.ID)
		}
		if cur.Version != version {
			return fmt.Errorf("%w: SCIM group %s", scim.ErrConflict, g.ID)
		}
		_, err = q.Exec(ctx, `UPDATE scim_groups SET display_name = $2, external_id = $3,
			updated_at = now(), version = version + 1 WHERE id = $1`, g.ID, g.DisplayName, nullable(g.ExternalID))
		if unique(err) {
			return fmt.Errorf("%w: a group of the identity provider has the displayName %q",
				scim.ErrUniqueness, g.DisplayName)
		}
		if err != nil {
			return fmt.Errorf("access: update SCIM group: %w", sql.Unavailable(err))
		}
		if err := setGroupMembers(ctx, q, p, g.ID, g.Members); err != nil {
			return err
		}
		g, err = readGroup(ctx, q, p, g.ID, "")
		return err
	})
	if err != nil {
		return scim.Group{}, fmt.Errorf("update SCIM group: %w", err)
	}
	return g, nil
}

// DeleteSCIMGroup deletes sc's provider's group id with its members and
// records e.
func (s *Store) DeleteSCIMGroup(ctx context.Context, sc scim.Scope, id kernel.ULID, e kernel.OrganizationAuditEntry) error {
	err := s.record(ctx, e, func(ctx context.Context, q tx.Querier) error {
		tag, err := q.Exec(ctx, `DELETE FROM scim_groups WHERE identity_provider_id = $1 AND id = $2`,
			sc.Provider.ID, id)
		if err != nil {
			return fmt.Errorf("access: delete SCIM group: %w", sql.Unavailable(err))
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: SCIM group %s", port.ErrNotFound, id)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("delete SCIM group %s: %w", id, err)
	}
	return nil
}

// deleteSCIMOfProvider deletes the provider p's SCIM client, users and
// groups, revoking the client's sessions, which it returns; the members
// stay.
func deleteSCIMOfProvider(ctx context.Context, q tx.Querier, org kernel.OrganizationID, p kernel.ULID) ([]kernel.ULID, error) {
	var ids []kernel.ULID
	var client kernel.ULID
	err := q.QueryRow(ctx, `DELETE FROM scim_clients WHERE organization_id = $1 AND identity_provider_id = $2
		RETURNING id`, org, p).Scan(&client)
	switch {
	case err == nil:
		if ids, err = revokeSCIMClient(ctx, q, org, client); err != nil {
			return nil, err
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("access: delete SCIM client: %w", sql.Unavailable(err))
	}
	for _, stmt := range []string{
		`DELETE FROM scim_groups WHERE organization_id = $1 AND identity_provider_id = $2`,
		`DELETE FROM scim_users WHERE organization_id = $1 AND identity_provider_id = $2`,
	} {
		if _, err := q.Exec(ctx, stmt, org, p); err != nil {
			return nil, fmt.Errorf("access: delete SCIM resources: %w", sql.Unavailable(err))
		}
	}
	return ids, nil
}

// scimManaged reports whether a SCIM client manages the provider p.
func scimManaged(ctx context.Context, q tx.Querier, p kernel.ULID) (bool, error) {
	var managed bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scim_clients WHERE identity_provider_id = $1)`,
		p).Scan(&managed); err != nil {
		return false, fmt.Errorf("access: read SCIM client: %w", sql.Unavailable(err))
	}
	return managed, nil
}

var (
	_ scim.Store       = (*Store)(nil)
	_ scim.ClientStore = (*Store)(nil)
)
