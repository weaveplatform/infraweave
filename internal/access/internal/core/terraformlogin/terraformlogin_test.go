package terraformlogin_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/terraformlogin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// verifier and its S256 challenge: the unpadded base64url of its SHA-256.
const (
	verifier  = "dBjftJeZ4CVP-mJ0kXpzBoJiIQ3RFgHXjSb-Fy6wEjc"
	challenge = "HkKUEL2dpOqC0PvjGLrd-Rg2eXa5UfJNP_uJ6V6lsHI"
	listener  = "http://localhost:10000/login"
)

var now = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

// store keeps one code in memory and redeems it as the pg store does.
type store struct {
	code     *terraformlogin.Code
	spent    bool
	issued   session.Session
	err      error
	expired  time.Time
	replaced []kernel.ULID
	approver kernel.Principal
}

func (s *store) ApproveTerraformLogin(_ context.Context, p kernel.Principal, c terraformlogin.Code) error {
	if s.err != nil {
		return s.err
	}
	s.approver, s.code = p, &c
	return nil
}

func (s *store) RedeemTerraformLoginCode(
	_ context.Context,
	hash []byte,
	grant func(terraformlogin.Code, oauth.Owner) (session.Session, error),
) (session.Session, []kernel.ULID, error) {
	if s.err != nil {
		return session.Session{}, nil, s.err
	}
	if s.code == nil || string(s.code.Hash) != string(hash) {
		return session.Session{}, nil, port.ErrNotFound
	}
	if s.spent {
		return session.Session{}, []kernel.ULID{s.issued.ID}, terraformlogin.ErrReused
	}
	ss, err := grant(*s.code, oauth.Owner{Login: "alice", Name: "Alice", Teams: []string{"ops"}})
	if err != nil {
		return session.Session{}, nil, err
	}
	s.spent, s.issued = true, ss
	return ss, s.replaced, nil
}

func (s *store) ExpireTerraformLoginCodes(_ context.Context, before time.Time) error {
	s.expired = before
	return s.err
}

// issuer signs nothing: it answers the request's session ID as the token.
type issuer struct {
	req token.Request
	err error
}

func (i *issuer) Issue(_ context.Context, r token.Request) (string, token.Claims, error) {
	i.req = r
	return "tok-" + r.Session.String(), token.Claims{Expiry: now.Add(r.TTL)}, i.err
}

func params() terraformlogin.AuthorizeParams {
	return terraformlogin.AuthorizeParams{
		ResponseType: "code", ClientID: "terraform-cli", RedirectURI: listener, State: "s1",
		CodeChallenge: challenge, CodeChallengeMethod: "S256",
	}
}

var (
	org    = kernel.OrganizationID{ULID: kernel.NewULID()}
	acct   = kernel.AccountID{ULID: kernel.NewULID()}
	open   = kernel.AccountID{ULID: kernel.NewULID()}
	member = kernel.MemberID{ULID: kernel.NewULID()}
)

// browser is a member's browser session, which works in the account open.
func browser() session.Session {
	return session.Session{
		ID: kernel.NewULID(), OrganizationID: org, AccountID: open, Channel: session.ChannelWeb,
		ActorKind: kernel.PrincipalUser, ActorID: member.ULID, MemberID: member,
		OriginalTeamsKnown: true, OriginalTeams: []string{"ops"},
	}
}

type fixture struct {
	st      *store
	iss     *issuer
	dropped []kernel.ULID
	svc     *terraformlogin.Service
}

func newFixture() *fixture {
	f := &fixture{st: &store{}, iss: &issuer{}}
	f.svc = terraformlogin.NewService(terraformlogin.Deps{
		Store: f.st, Tokens: f.iss, Audience: "https://iw.test/api/v1",
		Drop:    func(id kernel.ULID) { f.dropped = append(f.dropped, id) },
		CodeTTL: time.Minute, TokenTTL: 720 * time.Hour, Now: func() time.Time { return now },
	})
	return f
}

// code authorizes params() from a member's browser session and answers
// the code the redirect carries.
func (f *fixture) code(t *testing.T) string {
	t.Helper()
	loc, err := f.svc.Authorize(t.Context(), params(), browser(), acct)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("code")
}

func oauthCode(err error) string {
	if e, ok := errors.AsType[*oauth.Error](err); ok {
		return e.Code
	}
	return ""
}

// TestUnitCheckRefusesWhatTheCLIWouldNotSend holds the authorization
// endpoint's rule: Terraform's client, response type code, an S256
// challenge and a loopback http redirect URI.
//
// ref: decision 0006 § "The OAuth authorization server for MCP"
func TestUnitCheckRefusesWhatTheCLIWouldNotSend(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*terraformlogin.AuthorizeParams)
		want   string
	}{
		"another client":       {func(p *terraformlogin.AuthorizeParams) { p.ClientID = "other" }, oauth.CodeInvalidRequest},
		"no response type":     {func(p *terraformlogin.AuthorizeParams) { p.ResponseType = "" }, oauth.CodeInvalidRequest},
		"a token":              {func(p *terraformlogin.AuthorizeParams) { p.ResponseType = "token" }, oauth.CodeUnsupportedResponseType},
		"a plain challenge":    {func(p *terraformlogin.AuthorizeParams) { p.CodeChallengeMethod = "plain" }, oauth.CodeInvalidRequest},
		"no challenge":         {func(p *terraformlogin.AuthorizeParams) { p.CodeChallenge = "" }, oauth.CodeInvalidRequest},
		"an https redirect":    {func(p *terraformlogin.AuthorizeParams) { p.RedirectURI = "https://example.test/login" }, oauth.CodeInvalidRequest},
		"a relative redirect":  {func(p *terraformlogin.AuthorizeParams) { p.RedirectURI = "/login" }, oauth.CodeInvalidRequest},
		"a redirect with user": {func(p *terraformlogin.AuthorizeParams) { p.RedirectURI = "http://u@localhost:10000/login" }, oauth.CodeInvalidRequest},
	} {
		t.Run(name, func(t *testing.T) {
			p := params()
			tc.change(&p)
			if got := oauthCode(terraformlogin.Check(p)); got != tc.want {
				t.Errorf("Check = %q, want %q", got, tc.want)
			}
		})
	}
	for _, uri := range []string{listener, "http://127.0.0.1:10010/login", "http://[::1]:10005/login"} {
		p := params()
		p.RedirectURI = uri
		if err := terraformlogin.Check(p); err != nil {
			t.Errorf("Check(%s) = %v, want a loopback redirect admitted", uri, err)
		}
	}
}

// TestUnitAuthorizeSendsTheBrowserBackWithACodeOfTheChosenAccount checks
// the redirect and the code's row: the browser session's member, the
// account they chose rather than the one the browser works in, the
// request's redirect URI and challenge, living CodeTTL.
func TestUnitAuthorizeSendsTheBrowserBackWithACodeOfTheChosenAccount(t *testing.T) {
	f := newFixture()
	ss := browser()
	loc, err := f.svc.Authorize(t.Context(), params(), ss, acct)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(loc)
	q := u.Query()
	if !strings.HasPrefix(loc, listener+"?") || q.Get("state") != "s1" || q.Get("code") == "" {
		t.Fatalf("Authorize = %s, want the listener with the state and a code", loc)
	}
	c := f.st.code
	if c == nil || string(c.Hash) != string(session.HashSecret(q.Get("code"))) || c.AccountID != acct ||
		c.MemberID != member || c.OrganizationID != org || c.RedirectURI != listener ||
		c.Challenge != challenge || !c.ExpiresAt.Equal(now.Add(time.Minute)) || f.st.approver.SessionID != ss.ID {
		t.Errorf("the code's row is %+v", c)
	}
	p := params()
	p.State = ""
	loc, err = f.svc.Authorize(t.Context(), p, browser(), acct)
	if u, _ := url.Parse(loc); err != nil || u.Query().Has("state") {
		t.Errorf("Authorize with no state = %s, %v; want no state", loc, err)
	}
}

// TestUnitAuthorizeRefusesAllButAMembersBrowserSession checks that the code
// names a member, and that a refused request stores no code.
func TestUnitAuthorizeRefusesAllButAMembersBrowserSession(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*session.Session)
		want   string
	}{
		"a CLI session":   {func(s *session.Session) { s.Channel = session.ChannelCLI }, "not a member's"},
		"the break-glass": {func(s *session.Session) { s.ActorKind = kernel.PrincipalBreakGlass }, "not a member's"},
		"no member":       {func(s *session.Session) { s.MemberID = kernel.MemberID{} }, "not a member's"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture()
			ss := browser()
			tc.change(&ss)
			_, err := f.svc.Authorize(t.Context(), params(), ss, acct)
			if e, ok := errors.AsType[*oauth.Error](err); !ok || e.Code != oauth.CodeInvalidRequest ||
				!strings.Contains(e.Description, tc.want) || f.st.code != nil {
				t.Errorf("Authorize = %v, stored %v; want invalid_request %q", err, f.st.code, tc.want)
			}
		})
	}
	f := newFixture()
	p := params()
	p.ClientID = "other"
	if _, err := f.svc.Authorize(t.Context(), p, browser(), acct); oauthCode(err) != oauth.CodeInvalidRequest {
		t.Errorf("Authorize of another client = %v", err)
	}
	f.st.err = kernel.ErrUnavailable
	if _, err := f.svc.Authorize(t.Context(), params(), browser(), acct); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Authorize with no store = %v", err)
	}
}

func redeemParams(code string) terraformlogin.TokenParams {
	return terraformlogin.TokenParams{
		GrantType: "authorization_code", ClientID: "terraform-cli", Code: code, CodeVerifier: verifier,
		RedirectURI: listener,
	}
}

// TestUnitRedeemIssuesATerraformCLISessionsToken checks the token and its
// session: of channel TERRAFORM_CLI, the code's member and account, with
// no parent, living TokenTTL.
//
// ref: decision 0006 § "Token kinds"
func TestUnitRedeemIssuesATerraformCLISessionsToken(t *testing.T) {
	f := newFixture()
	f.st.replaced = []kernel.ULID{kernel.NewULID()}
	tok, err := f.svc.Redeem(t.Context(), redeemParams(f.code(t)), "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	ss := f.st.issued
	if tok.TokenType != "bearer" || tok.ExpiresIn != 2592000 || tok.AccessToken != "tok-"+ss.ID.String() {
		t.Errorf("Redeem = %+v", tok)
	}
	if ss.Channel != session.ChannelTerraformCLI || ss.AccountID != acct || ss.MemberID != member ||
		ss.OrganizationID != org || ss.ActorKind != kernel.PrincipalUser || ss.ActorID != member.ULID ||
		!ss.ParentID.IsZero() || ss.Login != "alice" || ss.IPAddress != "192.0.2.1" ||
		!ss.ExpiresAt.Equal(now.Add(720*time.Hour)) {
		t.Errorf("the session is %+v", ss)
	}
	if r := f.iss.req; r.Kind != token.KindUser || r.Subject != "alice" || r.Session != ss.ID ||
		r.Audience != "https://iw.test/api/v1" || r.TTL != 720*time.Hour {
		t.Errorf("the token request is %+v", r)
	}
	if len(f.dropped) != 1 || f.dropped[0] != f.st.replaced[0] {
		t.Errorf("dropped %v, want the replaced session", f.dropped)
	}
}

// TestUnitRedeemRefusesACodeUnlessFreshUnspentAndTheCLIsOwn checks every
// refusal of a code, each invalid_grant, and that a spent one drops the
// session the store ended.
//
// ref: decision 0006 § "The OAuth authorization server for MCP"
func TestUnitRedeemRefusesACodeUnlessFreshUnspentAndTheCLIsOwn(t *testing.T) {
	for name, change := range map[string]func(*terraformlogin.TokenParams, *fixture){
		"another verifier":     func(p *terraformlogin.TokenParams, _ *fixture) { p.CodeVerifier = strings.Repeat("v", 43) },
		"another redirect URI": func(p *terraformlogin.TokenParams, _ *fixture) { p.RedirectURI = "http://localhost:10000/other" },
		"no redirect URI":      func(p *terraformlogin.TokenParams, _ *fixture) { p.RedirectURI = "" },
		"an unknown code":      func(p *terraformlogin.TokenParams, _ *fixture) { p.Code = "unknown" },
		"an expired code":      func(_ *terraformlogin.TokenParams, f *fixture) { f.st.code.ExpiresAt = now },
		"a denied entry": func(_ *terraformlogin.TokenParams, f *fixture) {
			f.st.err = &session.LoginDenied{Message: "no"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture()
			p := redeemParams(f.code(t))
			change(&p, f)
			if _, err := f.svc.Redeem(t.Context(), p, ""); oauthCode(err) != oauth.CodeInvalidGrant {
				t.Errorf("Redeem = %v, want invalid_grant", err)
			}
		})
	}
	f := newFixture()
	p := redeemParams(f.code(t))
	if _, err := f.svc.Redeem(t.Context(), p, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Redeem(t.Context(), p, ""); oauthCode(err) != oauth.CodeInvalidGrant ||
		len(f.dropped) != 1 || f.dropped[0] != f.st.issued.ID {
		t.Errorf("Redeem again = %v, dropped %v; want invalid_grant and the issued session dropped", err, f.dropped)
	}
	// A loopback redirect URI matches on any port, as RFC 8252 lets the CLI
	// choose its listener's.
	f = newFixture()
	p = redeemParams(f.code(t))
	p.RedirectURI = "http://localhost:10003/login"
	if _, err := f.svc.Redeem(t.Context(), p, ""); err != nil {
		t.Errorf("Redeem on another port = %v", err)
	}
}

// TestUnitRedeemRefusesARequestTheCLIWouldNotSend checks the form's rule
// before any code is read.
func TestUnitRedeemRefusesARequestTheCLIWouldNotSend(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*terraformlogin.TokenParams)
		want   string
	}{
		"no grant type":  {func(p *terraformlogin.TokenParams) { p.GrantType = "" }, oauth.CodeInvalidRequest},
		"a refresh":      {func(p *terraformlogin.TokenParams) { p.GrantType = "refresh_token" }, oauth.CodeUnsupportedGrantType},
		"another client": {func(p *terraformlogin.TokenParams) { p.ClientID = "other" }, oauth.CodeInvalidRequest},
		"no code":        {func(p *terraformlogin.TokenParams) { p.Code = "" }, oauth.CodeInvalidRequest},
		"no verifier":    {func(p *terraformlogin.TokenParams) { p.CodeVerifier = "" }, oauth.CodeInvalidRequest},
	} {
		t.Run(name, func(t *testing.T) {
			p := redeemParams("c")
			tc.change(&p)
			if _, err := newFixture().svc.Redeem(t.Context(), p, ""); oauthCode(err) != tc.want {
				t.Errorf("Redeem = %v, want %s", err, tc.want)
			}
		})
	}
}

// TestUnitRedeemPassesOnWhatIsNoRefusal checks that a store that cannot
// be reached and an issuer that cannot sign answer their own errors, not
// invalid_grant.
func TestUnitRedeemPassesOnWhatIsNoRefusal(t *testing.T) {
	f := newFixture()
	code := f.code(t)
	f.iss.err = errors.New("no key")
	if _, err := f.svc.Redeem(t.Context(), redeemParams(code), ""); err == nil || oauthCode(err) != "" {
		t.Errorf("Redeem with no signing key = %v", err)
	}
	f.st.err = kernel.ErrUnavailable
	if _, err := f.svc.Redeem(t.Context(), redeemParams(code), ""); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Redeem with no store = %v", err)
	}
}

// TestUnitExpireKeepsACodeADayPastItsEnd checks the retention a replayed
// code needs to find the session it issued.
func TestUnitExpireKeepsACodeADayPastItsEnd(t *testing.T) {
	f := newFixture()
	if err := f.svc.Expire(t.Context()); err != nil || !f.st.expired.Equal(now.Add(-24*time.Hour)) {
		t.Errorf("Expire = %v before %s", err, f.st.expired)
	}
	if terraformlogin.NewService(terraformlogin.Deps{Store: f.st}).Expire(t.Context()) != nil {
		t.Error("Expire on the wall clock failed")
	}
}
