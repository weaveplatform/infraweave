package pg

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var _ mfa.Store = (*Store)(nil)

// securityKeyColumns are what scanKey reads of the key k and its member m.
const securityKeyColumns = `k.organization_id, k.member_id, k.id, m.login, k.name, k.credential_id,
	k.public_key, k.sign_count, k.backup_eligible, k.created_at, k.last_used_at`

// securityKeysFrom joins each key to its member.
const securityKeysFrom = ` FROM security_keys k
	JOIN members m ON m.organization_id = k.organization_id AND m.id = k.member_id`

func scanSecurityKey(r pgx.Row) (mfa.Key, error) {
	var (
		k     mfa.Key
		count int64
		used  *time.Time
	)
	err := r.Scan(&k.OrganizationID, &k.MemberID, &k.ID, &k.Owner, &k.Name, &k.CredentialID,
		&k.PublicKey, &count, &k.BackupEligible, &k.CreatedAt, &used)
	k.SignCount, k.LastUsedAt = uint32(count), deref(used) //nolint:gosec // the column's CHECK bounds it to uint32
	return k, err                                          //nolint:wrapcheck // the callers name the read
}

func (s *Store) securityKeys(ctx context.Context, q tx.Querier, where string, args ...any) ([]mfa.Key, error) {
	rows, err := q.Query(ctx, `SELECT `+securityKeyColumns+securityKeysFrom+` WHERE `+where+` ORDER BY k.created_at, k.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("access: list security keys: %w", sql.Unavailable(err))
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (mfa.Key, error) { return scanSecurityKey(r) })
	if err != nil {
		return nil, fmt.Errorf("access: list security keys: %w", sql.Unavailable(err))
	}
	return out, nil
}

// MemberKeys are the member's keys, oldest first.
func (s *Store) MemberKeys(ctx context.Context, org kernel.OrganizationID, m kernel.MemberID) ([]mfa.Key, error) {
	return s.securityKeys(ctx, tx.Q(ctx, s.db), `k.organization_id = $1 AND k.member_id = $2`, org, m)
}

// Keys are every key of org, oldest first.
func (s *Store) Keys(ctx context.Context, org kernel.OrganizationID) ([]mfa.Key, error) {
	return s.securityKeys(ctx, tx.Q(ctx, s.db), `k.organization_id = $1`, org)
}

// AddKey stores k and records e in one transaction; a credential org
// holds already is mfa.ErrDuplicate.
func (s *Store) AddKey(ctx context.Context, k mfa.Key, e kernel.OrganizationAuditEntry) error {
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		tag, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO security_keys (organization_id, member_id, id,
				name, credential_id, public_key, sign_count, backup_eligible, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (organization_id, credential_id) DO NOTHING`,
			k.OrganizationID, k.MemberID, k.ID, k.Name, k.CredentialID, k.PublicKey, int64(k.SignCount),
			k.BackupEligible, k.CreatedAt)
		if err != nil {
			return fmt.Errorf("access: insert security key: %w", sql.Unavailable(err))
		}
		if tag.RowsAffected() == 0 {
			return mfa.ErrDuplicate
		}
		_, err = audit.RecordOrganization(ctx, e)
		return err //nolint:wrapcheck // names itself
	})
	if err != nil {
		return fmt.Errorf("add security key %s: %w", k.ID, sql.Unavailable(err))
	}
	return nil
}

// UseKey records k's assertion at at with its counter, when the stored
// counter is still was; another assertion that moved it meanwhile makes
// this one a clone's, mfa.ErrClone.
func (s *Store) UseKey(ctx context.Context, k mfa.Key, was uint32, at time.Time) error {
	tag, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE security_keys SET sign_count = $4, last_used_at = $5
		WHERE organization_id = $1 AND id = $2 AND sign_count = $3`,
		k.OrganizationID, k.ID, int64(was), int64(k.SignCount), at)
	if err != nil {
		return fmt.Errorf("access: use security key %s: %w", k.ID, sql.Unavailable(err))
	}
	if tag.RowsAffected() == 0 {
		return mfa.ErrClone
	}
	return nil
}

// DeleteKeys deletes org's keys ids, recording e for each, under the
// organization's row lock, which a change of its enforcement takes too,
// and returns them. With last, leaving the member m no key while org
// enforces MFA is mfa.ErrLastKey.
func (s *Store) DeleteKeys(
	ctx context.Context,
	org kernel.OrganizationID,
	m kernel.MemberID,
	ids []kernel.ULID,
	last bool,
	e func(mfa.Key) kernel.OrganizationAuditEntry,
) ([]mfa.Key, error) {
	var out []mfa.Key
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		var enforced bool
		if err := q.QueryRow(ctx, `SELECT mfa_enforced FROM organizations WHERE id = $1 FOR NO KEY UPDATE`,
			org).Scan(&enforced); err != nil {
			return read(err, "organization", org.ULID)
		}
		var err error
		if out, err = s.securityKeys(ctx, q, `k.organization_id = $1 AND k.id = ANY($2)`, org, ids); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM security_keys WHERE organization_id = $1 AND id = ANY($2)`,
			org, ids); err != nil {
			return fmt.Errorf("access: delete security keys: %w", sql.Unavailable(err))
		}
		if last && enforced {
			var left bool
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM security_keys
				WHERE organization_id = $1 AND member_id = $2)`, org, m).Scan(&left); err != nil {
				return fmt.Errorf("access: count security keys: %w", sql.Unavailable(err))
			}
			if !left {
				return mfa.ErrLastKey
			}
		}
		for _, k := range out {
			if _, err := audit.RecordOrganization(ctx, e(k)); err != nil {
				return err //nolint:wrapcheck // names itself
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("delete security keys: %w", sql.Unavailable(err))
	}
	return out, nil
}

// CreateChallenge stores the started ceremony c.
func (s *Store) CreateChallenge(ctx context.Context, c mfa.Challenge) error {
	var sess, signIn *kernel.ULID
	if !c.SessionID.IsZero() {
		sess = &c.SessionID
	}
	if !c.SignInID.IsZero() {
		signIn = &c.SignInID
	}
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `INSERT INTO security_key_challenges (id, organization_id,
			member_id, session_id, sso_request_id, purpose, challenge, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, c.ID, c.OrganizationID, c.MemberID, sess, signIn,
		c.Purpose, c.Challenge, c.CreatedAt, c.ExpiresAt); err != nil {
		return fmt.Errorf("access: insert security key challenge: %w", sql.Unavailable(err))
	}
	return nil
}

// ConsumeChallenge marks org's live challenge id consumed and returns it.
// The UPDATE's row lock makes a second finish wait for the first and then
// find it consumed, so a challenge is used once.
func (s *Store) ConsumeChallenge(ctx context.Context, org kernel.OrganizationID, id kernel.ULID) (mfa.Challenge, error) {
	var (
		c            mfa.Challenge
		sess, signIn *kernel.ULID
	)
	err := tx.Q(ctx, s.db).QueryRow(ctx, `UPDATE security_key_challenges SET consumed_at = now()
		WHERE organization_id = $1 AND id = $2 AND consumed_at IS NULL AND expires_at > now()
		RETURNING id, organization_id, member_id, session_id, sso_request_id, purpose, challenge,
			created_at, expires_at`, org, id).Scan(&c.ID, &c.OrganizationID, &c.MemberID, &sess, &signIn,
		&c.Purpose, &c.Challenge, &c.CreatedAt, &c.ExpiresAt)
	if err := read(err, "security key challenge", id); err != nil {
		return mfa.Challenge{}, err
	}
	if sess != nil {
		c.SessionID = *sess
	}
	if signIn != nil {
		c.SignInID = *signIn
	}
	return c, nil
}

// AssertSession records an assertion of the session id's member at at.
func (s *Store) AssertSession(ctx context.Context, id kernel.ULID, at time.Time) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `UPDATE sessions SET mfa_asserted_at = $2 WHERE id = $1`,
		id, at); err != nil {
		return fmt.Errorf("access: record session %s's assertion: %w", id, sql.Unavailable(err))
	}
	return nil
}

// SetEnforced sets org's enforcement and records e under the
// organization's row lock. Enabling it needs an enabled OIDC or SAML
// provider, else mfa.ErrNoSSO, and revokes every person's live session of
// org, a member's or the break-glass admin's, but keep, sending each one's
// message, and returns them.
//
// ref: decision 0006 § "Members and identity providers"
func (s *Store) SetEnforced(ctx context.Context, org kernel.OrganizationID, on bool, keep kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	var ids []kernel.ULID
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		if _, err := q.Exec(ctx, `SELECT 1 FROM organizations WHERE id = $1 FOR NO KEY UPDATE`,
			org); err != nil {
			return fmt.Errorf("access: lock organization: %w", sql.Unavailable(err))
		}
		if on {
			var sso bool
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM identity_providers
				WHERE organization_id = $1 AND kind IN ('OIDC', 'SAML') AND enabled_at IS NOT NULL)`,
				org).Scan(&sso); err != nil {
				return fmt.Errorf("access: read identity providers: %w", sql.Unavailable(err))
			}
			if !sso {
				return mfa.ErrNoSSO
			}
			revoked, err := revoke(ctx, q, `organization_id = $1 AND id <> $2
				AND actor_kind IN ('user', 'break_glass')`, org, keep)
			if err != nil {
				return err
			}
			for _, ss := range revoked {
				ids = append(ids, ss.ID)
			}
		}
		if _, err := q.Exec(ctx, `UPDATE organizations SET mfa_enforced = $2 WHERE id = $1`,
			org, on); err != nil {
			return fmt.Errorf("access: set MFA enforcement: %w", sql.Unavailable(err))
		}
		_, err := audit.RecordOrganization(ctx, e)
		return err //nolint:wrapcheck // names itself
	})
	if err != nil {
		return nil, fmt.Errorf("set organization %s's MFA enforcement: %w", org, sql.Unavailable(err))
	}
	return ids, nil
}

// memberHasKey reports whether the member has a security key, in the
// caller's transaction.
func memberHasKey(ctx context.Context, q tx.Querier, org kernel.OrganizationID, m kernel.MemberID) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM security_keys
		WHERE organization_id = $1 AND member_id = $2)`, org, m).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("access: read security keys: %w", sql.Unavailable(err))
	}
	return ok, nil
}
