package terraformlogin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ClientID is the client_id the CLI sends, as the discovery document's
// login.v1 client names it.
//
// ref: report 15 § 9.2
const ClientID = "terraform-cli"

// GrantType is the one grant the discovery document's login.v1
// grant_types names: Terraform's name for the authorization code grant.
//
// ref: report 15 § 9.2
const GrantType = "authz_code"

// ErrReused reports a spent code presented again, whose session the store
// ended.
var ErrReused = errors.New("reused")

// codeRetention is how long a code's row outlives its end before Expire
// deletes it: a code presented again meanwhile still finds the session it
// issued and ends it.
const codeRetention = 24 * time.Hour

// Code is an issued code's row: the SHA-256 of the code, the member who
// authorized the login and the account they chose for it, with the original
// authentication facts of their browser session, the redirect URI and the
// challenge the authorization request named, and its end.
type Code struct {
	Hash               []byte
	OrganizationID     kernel.OrganizationID
	AccountID          kernel.AccountID
	MemberID           kernel.MemberID
	RedirectURI        string
	Challenge          string
	OriginalMember     *bool
	OriginalTeamsKnown bool
	OriginalTeams      []string
	IdentityProviderID kernel.ULID
	IDPSubject         *string
	CreatedAt          time.Time
	ExpiresAt          time.Time
}

// Store keeps the codes.
type Store interface {
	// ApproveTerraformLogin records c for p's member, with the original
	// authentication facts of the live session p presents, in one
	// transaction that holds the admission of c's account. An account that
	// does not admit the member is oauth.ErrNotAdmitted or its LOGIN
	// policy's *session.LoginDenied, and one with no seat left for them a
	// *featuresapi.LimitError.
	ApproveTerraformLogin(ctx context.Context, p kernel.Principal, c Code) error
	// RedeemTerraformLoginCode spends the code whose SHA-256 is hash and
	// records the session grant builds from the code and the owner its
	// account admits, in one transaction that holds the member's
	// admission against removal and deactivation. A code with no row, or
	// whose member the account no longer admits, is port.ErrNotFound. It
	// ends the member's earlier live TERRAFORM_CLI session in the account
	// in the same transaction. A spent code ends the session it issued and
	// is ErrReused. It answers the sessions it ended either way. An error
	// from grant leaves the code unspent.
	RedeemTerraformLoginCode(ctx context.Context, hash []byte, grant func(Code, oauth.Owner) (session.Session, error)) (session.Session, []kernel.ULID, error)
	// ExpireTerraformLoginCodes deletes the codes that ended before
	// before.
	ExpireTerraformLoginCodes(ctx context.Context, before time.Time) error
}

// Deps are what the service needs.
type Deps struct {
	Store Store
	// Tokens issues the session's token.
	Tokens Issuer
	// Drop drops a session the store ended from the replica's cache.
	Drop func(kernel.ULID)
	// Audience is the token's aud, the API's base URL.
	Audience string
	// CodeTTL is how long a code lives: auth.tokens.oauth_code.ttl.
	CodeTTL time.Duration
	// TokenTTL is how long a Terraform CLI token and its session live:
	// auth.tokens.terraform_cli.ttl.
	TokenTTL time.Duration
	Now      func() time.Time
}

// Service serves the protocol.
type Service struct{ d Deps }

// NewService returns the service over d.
func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// AuthorizeParams are an authorization request's parameters, as the CLI
// sends them.
type AuthorizeParams struct {
	ResponseType        string
	ClientID            string
	RedirectURI         string
	State               string
	CodeChallenge       string
	CodeChallengeMethod string
}

// fail is an *oauth.Error of code, which the HTTP adapter answers as
// OAuth's JSON.
func fail(code, description string) *oauth.Error {
	return &oauth.Error{Code: code, Description: description}
}

// Check is the rule for an authorization request the CLI makes: the
// client terraform-cli, the response type code, an S256 challenge and a
// loopback http redirect URI with no user or fragment. Its refusal is an
// *oauth.Error, answered in place: a redirect URI that has not passed the
// rule is never redirected to.
//
// ref: decision 0006 § "The OAuth authorization server for MCP"
func Check(p AuthorizeParams) error {
	switch {
	case p.ClientID != ClientID:
		return fail(oauth.CodeInvalidRequest, "client_id must be "+ClientID)
	case p.ResponseType == "":
		return fail(oauth.CodeInvalidRequest, "response_type is required")
	case p.ResponseType != oauth.ResponseCode:
		return fail(oauth.CodeUnsupportedResponseType, "response_type must be code")
	}
	if err := oauth.CheckChallenge(p.CodeChallenge, p.CodeChallengeMethod); err != nil {
		return err //nolint:wrapcheck // the rule's own OAuth error
	}
	if u, err := oauth.CheckRedirectURI(p.RedirectURI); err != nil || !oauth.Loopback(u) {
		return fail(oauth.CodeInvalidRequest, "redirect_uri must be a loopback http URI")
	}
	return nil
}

// Authorize issues a code for the authorization request p, which the
// member of the browser session ss authorized for the account acct, and
// answers where the browser goes: the redirect URI with the code and p's
// state. The request must pass Check, ss must be a member's browser
// session, and acct must admit them, whichever account the browser itself
// works in. The code lives CodeTTL. Only a member's own answer to the page
// that asks them may call it: the client cannot prove which program it is.
//
// ref: decision 0006 § "Terraform login"
// ref: capture C363
func (s *Service) Authorize(ctx context.Context, p AuthorizeParams, ss session.Session, acct kernel.AccountID) (string, error) {
	if err := Check(p); err != nil {
		return "", err
	}
	if ss.Channel != session.ChannelWeb || ss.ActorKind != kernel.PrincipalUser || ss.MemberID.IsZero() {
		return "", fail(oauth.CodeInvalidRequest, "the browser session is not a member's")
	}
	code, hash := session.NewSecret()
	now := s.d.Now()
	if err := s.d.Store.ApproveTerraformLogin(ctx, ss.Principal(), Code{
		Hash:           hash,
		OrganizationID: ss.OrganizationID,
		AccountID:      acct,
		MemberID:       ss.MemberID,
		RedirectURI:    p.RedirectURI,
		Challenge:      p.CodeChallenge,
		CreatedAt:      now,
		ExpiresAt:      now.Add(s.d.CodeTTL),
	}); err != nil {
		return "", err //nolint:wrapcheck // the store names the write
	}
	// Check parsed the URI.
	u, _ := url.Parse(p.RedirectURI)
	q := u.Query()
	q.Set("code", code)
	if p.State != "" {
		q.Set("state", p.State)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Expire is authn.sessions.expire's share of the protocol: it deletes the
// codes that ended codeRetention ago.
func (s *Service) Expire(ctx context.Context) error {
	//nolint:wrapcheck // the store names the write
	return s.d.Store.ExpireTerraformLoginCodes(ctx, s.d.Now().Add(-codeRetention))
}

// Issuer issues tokens; *token.Service is one.
type Issuer interface {
	Issue(ctx context.Context, r token.Request) (string, token.Claims, error)
}

// TokenParams are a token request's form, as the CLI posts it.
type TokenParams struct {
	GrantType    string
	ClientID     string
	Code         string
	CodeVerifier string
	RedirectURI  string
}

// Token is the token endpoint's answer: RFC 6749 section 5.1's members
// the CLI reads.
//
//nolint:tagliatelle // the names RFC 6749 sets
type Token struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

// invalidGrant is every refused code, which says no more than RFC 6749
// asks.
var invalidGrant = fail(oauth.CodeInvalidGrant, "the code is invalid, expired or spent")

// Redeem exchanges a code for a token of a new session of channel
// TERRAFORM_CLI: of the code's member, in the code's account, acting as
// the account admits the member now, with no parent session whose end it
// shares, so it outlives the browser session's logout. ip is the CLI's
// address, which the session records. The code must be unspent, before
// its end, redeemed with the verifier of its challenge and for the
// redirect URI it was issued to, a loopback one on any port; any other is
// invalid_grant, and a spent one presented again ends the session it
// issued. A member's new session replaces their earlier one of the
// channel in the account.
//
// ref: decision 0006 § "Token kinds"
// ref: decision 0006 § "Sessions"
// ref: capture C363
func (s *Service) Redeem(ctx context.Context, t TokenParams, ip string) (Token, error) {
	switch {
	case t.GrantType == "":
		return Token{}, fail(oauth.CodeInvalidRequest, "grant_type is required")
	case t.GrantType != oauth.GrantAuthorizationCode:
		return Token{}, fail(oauth.CodeUnsupportedGrantType, "grant_type must be authorization_code")
	case t.ClientID != ClientID:
		return Token{}, fail(oauth.CodeInvalidRequest, "client_id must be "+ClientID)
	case t.Code == "":
		return Token{}, fail(oauth.CodeInvalidRequest, "code is required")
	case t.CodeVerifier == "":
		return Token{}, fail(oauth.CodeInvalidRequest, "code_verifier is required")
	}
	var out Token
	_, ended, err := s.d.Store.RedeemTerraformLoginCode(ctx, session.HashSecret(t.Code),
		func(c Code, o oauth.Owner) (session.Session, error) {
			now := s.d.Now()
			if !now.Before(c.ExpiresAt) || !oauth.SameRedirect(c.RedirectURI, t.RedirectURI) ||
				!oauth.VerifyPKCE(c.Challenge, t.CodeVerifier) {
				return session.Session{}, invalidGrant
			}
			ss := session.Session{
				ID:             kernel.NewULID(),
				OrganizationID: c.OrganizationID,
				AccountID:      c.AccountID,
				Channel:        session.ChannelTerraformCLI,
				ActorKind:      kernel.PrincipalUser,
				ActorID:        c.MemberID.ULID,
				MemberID:       c.MemberID,
				Login:          o.Login,
				Name:           o.Name,
				Teams:          o.Teams,
				IPAddress:      ip,
				CreatedAt:      now,
			}
			raw, claims, err := s.d.Tokens.Issue(ctx, token.Request{
				Kind:     token.KindUser,
				Subject:  o.Login,
				Session:  ss.ID,
				Audience: s.d.Audience,
				TTL:      s.d.TokenTTL,
			})
			if err != nil {
				return session.Session{}, fmt.Errorf("issue a Terraform CLI token: %w", err)
			}
			ss.ExpiresAt = claims.Expiry
			out = Token{AccessToken: raw, TokenType: "bearer", ExpiresIn: int64(s.d.TokenTTL / time.Second)}
			return ss, nil
		})
	// The store's message drops an ended session from every replica's
	// cache; this one drops it at once, so its next request is refused.
	if s.d.Drop != nil {
		for _, id := range ended {
			s.d.Drop(id)
		}
	}
	if _, denied := errors.AsType[*session.LoginDenied](err); denied || errors.Is(err, ErrReused) ||
		errors.Is(err, port.ErrNotFound) {
		return Token{}, invalidGrant
	}
	if err != nil {
		return Token{}, err //nolint:wrapcheck // the store names the write
	}
	return out, nil
}
