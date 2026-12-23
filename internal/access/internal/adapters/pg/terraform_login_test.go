package pg_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/terraformlogin"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// terraformCode records a code of x's member in x's account and answers
// its hash.
func terraformCode(t *testing.T, x seeded, expires time.Time) []byte {
	t.Helper()
	_, hash := session.NewSecret()
	if err := x.s.CreateTerraformLoginCode(t.Context(), terraformlogin.Code{
		Hash: hash, OrganizationID: x.org, AccountID: x.acct, MemberID: x.member,
		RedirectURI: "http://localhost:10000/login", Challenge: oauth.Challenge("v"),
		OriginalTeamsKnown: true, OriginalTeams: []string{"dev"},
		CreatedAt: time.Now().UTC(), ExpiresAt: expires,
	}); err != nil {
		t.Fatal(err)
	}
	return hash
}

// cliSession is the session a code builds.
func cliSession(c terraformlogin.Code, o oauth.Owner) session.Session {
	return session.Session{
		ID: kernel.NewULID(), OrganizationID: c.OrganizationID, AccountID: c.AccountID,
		Channel: session.ChannelTerraformCLI, ActorKind: kernel.PrincipalUser,
		ActorID: c.MemberID.ULID, MemberID: c.MemberID, Login: o.Login, Name: o.Name,
		Teams: o.Teams, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
	}
}

func TestAccTerraformLoginCodes(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	x := seed(t, db, "terraform-login")
	admit(t, x, x.member, "dev")
	soon := time.Now().Add(time.Minute)

	hash := terraformCode(t, x, soon)
	refused := errors.New("refused")
	if _, _, err := x.s.RedeemTerraformLoginCode(ctx, hash,
		func(terraformlogin.Code, oauth.Owner) (session.Session, error) {
			return session.Session{}, refused
		}); !errors.Is(err, refused) {
		t.Errorf("a refused redemption: %v", err)
	}
	if _, _, err := x.s.RedeemTerraformLoginCode(ctx, session.HashSecret("unknown"),
		nil); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown code: %v", err)
	}
	var owner oauth.Owner
	first, ended, err := x.s.RedeemTerraformLoginCode(ctx, hash,
		func(c terraformlogin.Code, o oauth.Owner) (session.Session, error) {
			if c.AccountID != x.acct || c.MemberID != x.member || !c.OriginalTeamsKnown {
				t.Errorf("redeemed code %+v", c)
			}
			owner = o
			return cliSession(c, o), nil
		})
	if err != nil || len(ended) != 0 || owner.Login != "alice" || !slices.Equal(owner.Teams, []string{"dev"}) {
		t.Fatalf("redeem = %+v ending %v for %+v, %v", first, ended, owner, err)
	}
	read, err := x.s.Session(ctx, first.ID)
	if err != nil || read.Channel != session.ChannelTerraformCLI || !slices.Equal(read.OriginalTeams, []string{"dev"}) {
		t.Errorf("the session's row = %+v, %v", read, err)
	}

	// A second login replaces the first.
	second, ended, err := x.s.RedeemTerraformLoginCode(ctx, terraformCode(t, x, soon),
		func(c terraformlogin.Code, o oauth.Owner) (session.Session, error) { return cliSession(c, o), nil })
	if err != nil || !slices.Equal(ended, []kernel.ULID{first.ID}) {
		t.Fatalf("a second login = %+v ending %v, %v", second, ended, err)
	}
	if read, err := x.s.Session(ctx, first.ID); err != nil || read.RevokedAt.IsZero() {
		t.Errorf("the replaced session = %+v, %v", read, err)
	}

	// A spent code ends the session it issued; the first's is ended
	// already.
	if _, ended, err := x.s.RedeemTerraformLoginCode(ctx, hash, nil); !errors.Is(err, terraformlogin.ErrReused) ||
		len(ended) != 0 {
		t.Errorf("the first code again: ending %v, %v", ended, err)
	}
	third := terraformCode(t, x, soon)
	issued, _, err := x.s.RedeemTerraformLoginCode(ctx, third,
		func(c terraformlogin.Code, o oauth.Owner) (session.Session, error) { return cliSession(c, o), nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, ended, err := x.s.RedeemTerraformLoginCode(ctx, third, nil); !errors.Is(err, terraformlogin.ErrReused) ||
		!slices.Equal(ended, []kernel.ULID{issued.ID}) {
		t.Errorf("a live session's code again: ending %v, %v", ended, err)
	}

	// A member the account no longer admits redeems nothing.
	removed := terraformCode(t, x, soon)
	if _, err := db.Exec(ctx, `DELETE FROM account_users WHERE account_id = $1 AND member_id = $2`,
		x.acct, x.member); err != nil {
		t.Fatal(err)
	}
	if _, _, err := x.s.RedeemTerraformLoginCode(ctx, removed, nil); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a code of a removed member: %v", err)
	}

	// Expiry deletes the codes that ended before its bound alone.
	terraformCode(t, x, time.Now().Add(-time.Hour))
	if err := x.s.ExpireTerraformLoginCodes(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM terraform_login_codes WHERE account_id = $1`,
		x.acct).Scan(&left); err != nil || left != 4 {
		t.Errorf("%d codes left after expiry, want 4: %v", left, err)
	}
}

// TestAccTerraformLoginStoreUnavailable calls each login code write on a
// closed pool: each fails, and a redemption's failure is not a spent
// code, which would end the session the code issued.
func TestAccTerraformLoginStoreUnavailable(t *testing.T) {
	p := pool(t)
	s := pg.New(p)
	p.Close()
	ctx := t.Context()
	_, hash := session.NewSecret()
	for name, err := range map[string]error{
		"create": s.CreateTerraformLoginCode(ctx, terraformlogin.Code{Hash: hash}),
		"expire": s.ExpireTerraformLoginCodes(ctx, time.Now()),
		"redeem": func() error { _, _, err := s.RedeemTerraformLoginCode(ctx, hash, nil); return err }(),
	} {
		if err == nil || errors.Is(err, port.ErrNotFound) || errors.Is(err, terraformlogin.ErrReused) {
			t.Errorf("%s on a closed pool = %v", name, err)
		}
	}
}
