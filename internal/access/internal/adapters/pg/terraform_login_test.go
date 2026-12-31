package pg_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/terraformlogin"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// terraformLogin is the code a login of x's account asks for.
func terraformLogin(x seeded, expires time.Time) terraformlogin.Code {
	_, hash := session.NewSecret()
	return terraformlogin.Code{
		Hash: hash, OrganizationID: x.org, AccountID: x.acct, MemberID: x.member,
		RedirectURI: "http://localhost:10000/login", Challenge: oauth.Challenge("v"),
		CreatedAt: time.Now().UTC(), ExpiresAt: expires,
	}
}

// terraformCode records a code the member of the browser session source
// authorizes for x's account and answers its hash.
func terraformCode(t *testing.T, x seeded, source session.Session, expires time.Time) []byte {
	t.Helper()
	c := terraformLogin(x, expires)
	hash := c.Hash
	if err := x.s.ApproveTerraformLogin(t.Context(), source.Principal(), c); err != nil {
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
	source := x.webSession(time.Now().UTC().Truncate(time.Microsecond).Add(time.Hour))
	source.OriginalTeamsKnown, source.OriginalTeams = true, []string{"dev"}
	if err := x.s.CreateSession(ctx, source); err != nil {
		t.Fatal(err)
	}
	soon := time.Now().Add(time.Minute)

	hash := terraformCode(t, x, source, soon)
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
	second, ended, err := x.s.RedeemTerraformLoginCode(ctx, terraformCode(t, x, source, soon),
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
	third := terraformCode(t, x, source, soon)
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
	removed := terraformCode(t, x, source, soon)
	terraformCode(t, x, source, time.Now().Add(-time.Hour))
	if _, err := db.Exec(ctx, `DELETE FROM account_users WHERE account_id = $1 AND member_id = $2`,
		x.acct, x.member); err != nil {
		t.Fatal(err)
	}
	if _, _, err := x.s.RedeemTerraformLoginCode(ctx, removed, nil); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a code of a removed member: %v", err)
	}

	// Expiry deletes the codes that ended before its bound alone.
	if err := x.s.ExpireTerraformLoginCodes(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM terraform_login_codes WHERE account_id = $1`,
		x.acct).Scan(&left); err != nil || left != 4 {
		t.Errorf("%d codes left after expiry, want 4: %v", left, err)
	}
}

// TestAccTerraformLoginApprovalRefused checks who may authorize a login
// for an account: a live browser session's member the account admits. No
// refusal records a code.
func TestAccTerraformLoginApprovalRefused(t *testing.T) {
	for name, stage := range map[string]func(*testing.T, seeded, session.Session, *terraformlogin.Code){
		"another account": func(_ *testing.T, _ seeded, _ session.Session, c *terraformlogin.Code) {
			c.AccountID = kernel.NewAccountID()
		},
		"withdrawn admission": func(t *testing.T, x seeded, _ session.Session, _ *terraformlogin.Code) {
			if _, err := x.db.Exec(t.Context(), `DELETE FROM account_users WHERE account_id = $1 AND member_id = $2`,
				x.acct, x.member); err != nil {
				t.Fatal(err)
			}
		},
		"ended browser session": func(t *testing.T, x seeded, source session.Session, _ *terraformlogin.Code) {
			if _, err := x.s.EndSession(t.Context(), source.ID); err != nil {
				t.Fatal(err)
			}
		},
		"no LOGIN policy admits": func(t *testing.T, x seeded, _ session.Session, _ *terraformlogin.Code) {
			if _, err := x.db.Exec(t.Context(), `UPDATE accounts SET authorization_scheme = $2 WHERE id = $1`,
				x.acct, accessapi.LoginPolicies); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := seed(t, pool(t), "terraform-login-refused")
			source := admissionBrowser(t, x)
			c := terraformLogin(x, time.Now().Add(time.Minute))
			stage(t, x, source, &c)
			err := x.s.ApproveTerraformLogin(t.Context(), source.Principal(), c)
			if _, denied := errors.AsType[*session.LoginDenied](err); !denied && !errors.Is(err, oauth.ErrNotAdmitted) {
				t.Errorf("approval = %v, want a refusal", err)
			}
			var codes int
			if err := x.db.QueryRow(t.Context(), `SELECT count(*) FROM terraform_login_codes`).
				Scan(&codes); err != nil || codes != 0 {
				t.Errorf("a refused approval left %d codes, %v", codes, err)
			}
		})
	}
}

// TestAccTerraformLoginApprovalEvaluatesLoginPolicies checks that an
// account LOGIN policies admit the member to records the code.
func TestAccTerraformLoginApprovalEvaluatesLoginPolicies(t *testing.T) {
	x := seed(t, pool(t), "terraform-login-policies")
	source := admissionBrowser(t, x)
	if _, err := x.db.Exec(t.Context(), `UPDATE accounts SET authorization_scheme = $2 WHERE id = $1`,
		x.acct, accessapi.LoginPolicies); err != nil {
		t.Fatal(err)
	}
	c := terraformLogin(x, time.Now().Add(time.Minute))
	if err := x.s.WithLoginEvaluator(grantAuditEvaluator{}).ApproveTerraformLogin(
		t.Context(), source.Principal(), c); err != nil {
		t.Fatal(err)
	}
	var teams []string
	if err := x.db.QueryRow(t.Context(), `SELECT original_teams FROM terraform_login_codes WHERE code_hash = $1`,
		c.Hash).Scan(&teams); err != nil || !slices.Equal(teams, source.OriginalTeams) {
		t.Errorf("the code's teams = %v, %v; want the browser session's original ones", teams, err)
	}
}

// TestAccTerraformLoginAdmitsThroughGroups checks that authorizing a login
// for an account that admits the member only through a bound group creates
// the admission the code's redemption reads.
func TestAccTerraformLoginAdmitsThroughGroups(t *testing.T) {
	g := newGroupAdmission(t, "terraform-login-groups")
	g.group("ops", true)
	source := g.source(true, "ops")
	c := terraformLogin(g.seeded, time.Now().Add(time.Minute))
	if err := g.s.ApproveTerraformLogin(t.Context(), source.Principal(), c); err != nil {
		t.Fatal(err)
	}
	if held, groups, _ := g.admission(); !held || !slices.Equal(groups, []string{"ops"}) {
		t.Errorf("the login's admission is %t %v", held, groups)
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
		"approve": s.ApproveTerraformLogin(ctx, kernel.Principal{}, terraformlogin.Code{Hash: hash}),
		"expire":  s.ExpireTerraformLoginCodes(ctx, time.Now()),
		"redeem":  func() error { _, _, err := s.RedeemTerraformLoginCode(ctx, hash, nil); return err }(),
	} {
		if err == nil || errors.Is(err, port.ErrNotFound) || errors.Is(err, terraformlogin.ErrReused) {
			t.Errorf("%s on a closed pool = %v", name, err)
		}
	}
}
