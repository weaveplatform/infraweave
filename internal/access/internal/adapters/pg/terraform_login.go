package pg

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/terraformlogin"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var _ terraformlogin.Store = (*Store)(nil)

// ApproveTerraformLogin records c for p's member in c's account, with the
// original authentication facts of the live session p presents, under the
// account's fence, as Approve does an OAuth code: consentEntry admits the
// member, and a LOGIN_POLICIES account evaluates the entry, whose refusal
// is its *session.LoginDenied.
func (s *Store) ApproveTerraformLogin(ctx context.Context, p kernel.Principal, c terraformlogin.Code) error {
	var denied *session.LoginDenied
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		denied = nil
		q := tx.Q(ctx, s.db)
		candidate, scheme, err := s.consentEntry(ctx, q, p, c.AccountID, c.CreatedAt)
		if err != nil {
			return err
		}
		if scheme == accessapi.LoginPolicies {
			_, refused, err := s.loginEntry(ctx, &candidate, nil)
			denied = refused
			if err != nil || denied != nil {
				return err
			}
		}
		c.OrganizationID, c.MemberID = candidate.OrganizationID, candidate.MemberID
		c.OriginalMember, c.OriginalTeamsKnown = candidate.OriginalMember, candidate.OriginalTeamsKnown
		c.OriginalTeams = slices.Clone(candidate.OriginalTeams)
		c.IdentityProviderID, c.IDPSubject = candidate.IdentityProviderID, candidate.IDPSubject
		return createTerraformLoginCode(ctx, q, c)
	})
	if err != nil {
		return fmt.Errorf("approve a Terraform login: %w", sql.Unavailable(err))
	}
	if denied != nil {
		return denied
	}
	return nil
}

func createTerraformLoginCode(ctx context.Context, q tx.Querier, c terraformlogin.Code) error {
	if _, err := q.Exec(ctx, `INSERT INTO terraform_login_codes (code_hash,
			organization_id, account_id, member_id, redirect_uri, code_challenge, original_member,
			original_teams_known, original_teams, identity_provider_id, idp_subject, created_at,
			expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		c.Hash, c.OrganizationID, c.AccountID, c.MemberID, c.RedirectURI, c.Challenge,
		c.OriginalMember, c.OriginalTeamsKnown, c.OriginalTeams, c.IdentityProviderID, c.IDPSubject,
		c.CreatedAt, c.ExpiresAt); err != nil {
		return fmt.Errorf("access: store a Terraform login code: %w", sql.Unavailable(err))
	}
	return nil
}

// ExpireTerraformLoginCodes deletes the codes that ended before before.
func (s *Store) ExpireTerraformLoginCodes(ctx context.Context, before time.Time) error {
	if _, err := tx.Q(ctx, s.db).Exec(ctx, `DELETE FROM terraform_login_codes WHERE expires_at < $1`,
		before); err != nil {
		return fmt.Errorf("access: expire Terraform login codes: %w", sql.Unavailable(err))
	}
	return nil
}

// RedeemTerraformLoginCode redeems the code whose SHA-256 is hash under
// its account's fence, as Redeem does an OAuth code: grantOwner holds
// the member's admission, a LOGIN_POLICIES account evaluates the entry,
// and the session, its grants and the code's redemption commit together.
// It ends the member's earlier TERRAFORM_CLI session in the account. A
// spent code ends the session it issued and is terraformlogin.ErrReused;
// a LOGIN policy's refusal is its *session.LoginDenied.
func (s *Store) RedeemTerraformLoginCode(
	ctx context.Context,
	hash []byte,
	grant func(terraformlogin.Code, oauth.Owner) (session.Session, error),
) (session.Session, []kernel.ULID, error) {
	var (
		out    session.Session
		ended  []kernel.ULID
		reused bool
		denied *session.LoginDenied
	)
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		q := tx.Q(ctx, s.db)
		out, ended, reused, denied = session.Session{}, nil, false, nil
		var account kernel.AccountID
		if err := q.QueryRow(ctx, `SELECT account_id FROM terraform_login_codes WHERE code_hash = $1`,
			hash).Scan(&account); err != nil {
			return read(err, "Terraform login code account", "by its hash")
		}
		scheme, err := lockAccount(ctx, q, account)
		if err != nil {
			return err
		}
		// The code is taken in one statement, so of two redemptions racing
		// only one finds it unspent.
		c := terraformlogin.Code{Hash: hash}
		err = q.QueryRow(ctx, `UPDATE terraform_login_codes SET redeemed_at = now()
			WHERE code_hash = $1 AND redeemed_at IS NULL
			RETURNING organization_id, account_id, member_id, redirect_uri, code_challenge,
				original_member, original_teams_known, original_teams, identity_provider_id,
				idp_subject, created_at, expires_at`, hash).Scan(
			&c.OrganizationID, &c.AccountID, &c.MemberID, &c.RedirectURI, &c.Challenge,
			&c.OriginalMember, &c.OriginalTeamsKnown, &c.OriginalTeams, &c.IdentityProviderID,
			&c.IDPSubject, &c.CreatedAt, &c.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			reused = true
			revoked, err := revoke(ctx, q, `id = (SELECT session_id FROM terraform_login_codes
				WHERE code_hash = $1)`, hash)
			for _, r := range revoked {
				ended = append(ended, r.ID)
			}
			return err
		}
		if err != nil {
			return read(err, "Terraform login code", "by its hash")
		}
		if c.AccountID != account {
			return port.ErrNotFound
		}
		o, err := grantOwner(ctx, q, c.AccountID, c.MemberID, scheme)
		if err != nil {
			return err
		}
		ss, err := grant(c, o)
		if err != nil {
			return err
		}
		ss.OriginalMember, ss.OriginalTeamsKnown = c.OriginalMember, c.OriginalTeamsKnown
		ss.OriginalTeams = slices.Clone(c.OriginalTeams)
		ss.IdentityProviderID, ss.IDPSubject = c.IdentityProviderID, c.IDPSubject
		var grants []binding.Binding
		if scheme == accessapi.LoginPolicies {
			grants, denied, err = s.loginEntry(ctx, &ss, nil)
			if err != nil || denied != nil {
				return err
			}
		}
		// A new login replaces the member's earlier live session of the
		// channel in the account.
		// ref: decision 0006 § "Sessions"
		// ref: capture C363
		replaced, err := revoke(ctx, q, `organization_id = $1 AND account_id = $2 AND member_id = $3
			AND channel = $4`, ss.OrganizationID, ss.AccountID, ss.MemberID, session.ChannelTerraformCLI)
		if err != nil {
			return err
		}
		for _, r := range replaced {
			ended = append(ended, r.ID)
		}
		if err := insertSession(ctx, q, ss); err != nil {
			return err
		}
		if err := s.installLoginGrants(ctx, ss, grants); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE terraform_login_codes SET session_id = $2
			WHERE code_hash = $1`, hash, ss.ID); err != nil {
			return fmt.Errorf("access: redeem a Terraform login code: %w", sql.Unavailable(err))
		}
		out = ss
		return nil
	})
	switch {
	case err != nil:
		return session.Session{}, nil, fmt.Errorf("redeem a Terraform login code: %w", sql.Unavailable(err))
	case reused:
		return session.Session{}, ended, terraformlogin.ErrReused
	case denied != nil:
		return session.Session{}, nil, denied
	}
	return out, ended, nil
}
