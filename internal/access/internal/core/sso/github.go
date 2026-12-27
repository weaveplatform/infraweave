package sso

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// GitHubCallbackPath is the one redirect URI path of every GitHub OAuth
// provider; the state names the request.
const GitHubCallbackPath = accessapi.GitHubCallbackPattern

// GitHubScopes are what a GitHub authorization asks for: the user's
// organizations and teams, and their e-mail addresses.
var GitHubScopes = []string{"read:org", "user:email"}

// GitHub's membership roles in an organization.
const (
	GitHubAdmin  = "admin"
	GitHubMember = "member"
)

// ErrNotMember refuses a GitHub user without an active membership of the
// provider's GitHub organization.
var ErrNotMember = errors.New("not a member of the provider's GitHub organization")

// GitHubEndpoints are a GitHub server's OAuth endpoints and the base URL of
// its REST API, ending in a slash.
type GitHubEndpoints struct {
	Authorize string
	Token     string
	API       string
}

// GitHubEndpointsOf are the endpoints of the GitHub server at base: its
// OAuth endpoints under /login/oauth at the host root, on github.com and on
// GitHub Enterprise Server alike, and its REST API at api.github.com for
// github.com and under /api/v3 of a GitHub Enterprise Server.
//
// ref: report 36 section 7
func GitHubEndpointsOf(base string) GitHubEndpoints {
	base = strings.TrimSuffix(base, "/")
	api := base + "/api/v3/"
	if u, err := url.Parse(base); err == nil && strings.EqualFold(u.Host, "github.com") {
		api = "https://api.github.com/"
	}
	return GitHubEndpoints{
		Authorize: base + "/login/oauth/authorize",
		Token:     base + "/login/oauth/access_token",
		API:       api,
	}
}

// GitHubUser is what a GitHub server says of the user a token acts for,
// within one GitHub organization.
type GitHubUser struct {
	// ID is GitHub's numeric user ID, which never changes.
	ID    int64
	Login string
	Name  string
	// Email is the user's primary verified address; empty when it has
	// none.
	Email string
	// AvatarURL is the URL of the user's picture.
	AvatarURL string
	// Teams are the slugs of the user's teams in the organization.
	Teams []string
	// Role is the role of the user's active membership of the
	// organization, GitHubAdmin or GitHubMember; empty for no membership
	// or a pending one.
	Role string
}

// GitHub speaks OAuth and the REST API with a GitHub server over HTTPS; the
// access domain's GitHub adapter is one. Each error it answers wraps
// ErrToken when GitHub refuses the code or the token, and ErrProvider when
// GitHub fails, times out or answers what its API does not allow.
type GitHub interface {
	// Exchange redeems code at the token endpoint with the client's
	// secret and the PKCE verifier, and answers the access token.
	Exchange(ctx context.Context, ep GitHubEndpoints, c Client, code, verifier string) (string, error)
	// User reads the token's user, its primary verified e-mail, its teams
	// in the GitHub organization org and its membership of org.
	User(ctx context.Context, ep GitHubEndpoints, org, token string) (GitHubUser, error)
	// Check confirms that GitHub issued token to the OAuth App c names,
	// authenticating as the App with its client ID and secret, and
	// answers the numeric ID of the user the token acts for. A token of
	// another App or of none, such as a personal access token, is
	// ErrToken.
	Check(ctx context.Context, ep GitHubEndpoints, c Client, token string) (int64, error)
}

// GitHubIdentity is the identity a GitHub user signs in as through a
// provider of the GitHub organization org: the subject is the numeric user
// ID, the login and name GitHub's, the name falling back to the login, the
// e-mail the primary verified one, never matched, and the groups the
// user's teams in org as <org>/<team slug>. A user without an active
// membership of org is ErrNotMember; an admin of org signs in holding the
// organization admin role.
//
// ref: decision 0006 § "Human login"
func GitHubIdentity(u GitHubUser, org string) (Identity, error) {
	if u.ID <= 0 || u.Login == "" {
		return Identity{}, fmt.Errorf("%w: GitHub named no user", ErrProvider)
	}
	if u.Role != GitHubAdmin && u.Role != GitHubMember {
		return Identity{}, fmt.Errorf("%w: %s in %s", ErrNotMember, u.Login, org)
	}
	groups := []string{}
	for _, t := range u.Teams {
		if g := org + "/" + t; t != "" && !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	slices.Sort(groups)
	name := u.Name
	if name == "" {
		name = u.Login
	}
	return Identity{
		Subject: strconv.FormatInt(u.ID, 10), Login: u.Login, Name: name, Email: u.Email,
		Groups: groups, AvatarURL: avatar(u.AvatarURL), Admin: u.Role == GitHubAdmin,
	}, nil
}

// GitHubRedirect is where a client sends a browser to sign in through the
// organization's GitHub OAuth provider: the authorization URL, and the
// temporary token that binds the request to the client until Expires.
// Enabled is false, and the rest empty, when the organization has no
// enabled GitHub OAuth provider.
type GitHubRedirect struct {
	Enabled        bool
	ProviderURL    string
	TemporaryToken string
	Expires        time.Time
}

// GitHubToken is a client's redemption of the code GitHub sent the
// browser back with.
type GitHubToken struct {
	// Organization is the organization's slug, empty for the
	// installation's only organization.
	Organization   string
	Code, State    string
	TemporaryToken string
	IP             string
}

// githubRedirectURI is every GitHub OAuth provider's redirect URI.
func (s *SignIn) githubRedirectURI() string {
	return strings.TrimSuffix(s.d.PublicURL, "/") + GitHubCallbackPath
}

// startGitHub stores a sign-in request through the GitHub OAuth provider
// p, bound to a new browser cookie value, and answers the authorization
// request: a PKCE S256 challenge, the state and GitHubScopes.
func (s *SignIn) startGitHub(ctx context.Context, p Provider, purpose Purpose, returnTo string) (Started, error) {
	now := s.d.Now()
	state, cookie := random(), random()
	r := Request{
		ID: kernel.NewULID(), OrganizationID: p.OrganizationID, ProviderID: p.ID, Purpose: purpose,
		StateHash: digest(state), Verifier: oauth2.GenerateVerifier(),
		BrowserHash: digest(cookie), ReturnTo: returnTo, CreatedAt: now, ExpiresAt: now.Add(RequestTTL),
	}
	if err := s.d.Store.CreateSignInRequest(ctx, r); err != nil {
		return Started{}, err //nolint:wrapcheck // the store names the write
	}
	ep := GitHubEndpointsOf(p.Settings.BaseURL)
	conf := oauth2.Config{
		ClientID:    p.Settings.ClientID,
		Endpoint:    oauth2.Endpoint{AuthURL: ep.Authorize, TokenURL: ep.Token},
		RedirectURL: s.githubRedirectURI(),
		Scopes:      GitHubScopes,
	}
	return Started{
		Location: conf.AuthCodeURL(state, oauth2.S256ChallengeOption(r.Verifier)),
		Cookie:   cookie, Expires: r.ExpiresAt,
	}, nil
}

// GitHubCallback finishes the GitHub sign-in the state names, once, for
// the browser that started it, as Callback finishes an OIDC one: it
// redeems the code with the verifier, reads the user, and signs the
// identity in. A user outside the provider's GitHub organization is
// ErrNotMember. Every refusal leaves no session.
func (s *SignIn) GitHubCallback(ctx context.Context, in Callback) (SignedIn, error) {
	if in.State == "" || in.Cookie == "" {
		return SignedIn{}, ErrRequest
	}
	r, err := s.consume(ctx, in.State, in.Cookie)
	if err != nil {
		return SignedIn{}, err
	}
	return s.redeemGitHub(ctx, r, in.Code, in.Error, in.By, in.IP)
}

// consume consumes the live request of state and the browser binding
// value, which a refusal answers as ErrRequest.
func (s *SignIn) consume(ctx context.Context, state, binding string) (Request, error) {
	r, err := s.d.Store.ConsumeSignInRequest(ctx, digest(state), digest(binding))
	if errors.Is(err, port.ErrNotFound) {
		return Request{}, ErrRequest
	}
	if err != nil {
		return Request{}, err //nolint:wrapcheck // the store names the write
	}
	return r, nil
}

// redeemGitHub finishes the consumed request r through its GitHub OAuth
// provider: GitHub's error, or the code redeemed with r's verifier.
func (s *SignIn) redeemGitHub(ctx context.Context, r Request, code, answered string, by *kernel.Principal, ip string) (SignedIn, error) {
	p, err := s.d.Store.Provider(ctx, r.OrganizationID, r.ProviderID)
	if errors.Is(err, port.ErrNotFound) {
		return SignedIn{}, fmt.Errorf("%w: the provider is gone", ErrNotOffered)
	}
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the store names the read
	}
	if p.Kind != GitHubOAuth {
		return SignedIn{}, fmt.Errorf("%w: the request is a %s sign-in's", ErrRequest, p.Kind)
	}
	if answered != "" {
		return SignedIn{}, fmt.Errorf("%w: %s answered %q", ErrProvider, p.Name, answered)
	}
	secret, err := s.d.Store.ProviderSecret(ctx, p.OrganizationID, p.ID)
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the store names the read
	}
	token, err := s.d.GitHub.Exchange(ctx, GitHubEndpointsOf(p.Settings.BaseURL), Client{
		ID: p.Settings.ClientID, Secret: string(secret.Reveal()), RedirectURI: s.githubRedirectURI(),
	}, code, r.Verifier)
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the adapter marks ErrToken or ErrProvider
	}
	return s.signInGitHub(ctx, p, r, token, 0, by, ip)
}

// signInGitHub signs in the GitHub user token acts for through p, for the
// request r. owner, when not 0, is the user ID Check answered for the
// token, which the user read must name too. GitHub's access token is
// discarded once the user is read.
func (s *SignIn) signInGitHub(ctx context.Context, p Provider, r Request, token string, owner int64, by *kernel.Principal, ip string) (SignedIn, error) {
	u, err := s.d.GitHub.User(ctx, GitHubEndpointsOf(p.Settings.BaseURL), p.Settings.Organization, token)
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the adapter marks ErrToken or ErrProvider
	}
	if owner != 0 && u.ID != owner {
		return SignedIn{}, fmt.Errorf("%w: GitHub checked the token as user %d's and read it as %d's",
			ErrProvider, owner, u.ID)
	}
	id, err := GitHubIdentity(u, p.Settings.Organization)
	if err != nil {
		return SignedIn{}, err
	}
	return s.finish(ctx, p, r, SignInRecord{Provider: p, Identity: id}, by, ip)
}

// GitHubRedirect starts a sign-in through the organization's enabled
// GitHub OAuth provider for a client that sends the browser to GitHub
// itself: the request is bound to the temporary token, the value the
// request cookie would carry, which the client keeps. slug empty names the
// installation's only organization. An organization without an enabled
// GitHub OAuth provider answers Enabled false; a tier without the
// provider kind's feature is a *featuresapi.Refusal.
//
// ref: decision 0006 § "Human login"
func (s *SignIn) GitHubRedirect(ctx context.Context, slug string) (GitHubRedirect, error) {
	p, ok, err := s.githubProvider(ctx, slug)
	if err != nil || !ok {
		return GitHubRedirect{}, err
	}
	st, err := s.startGitHub(ctx, p, PurposeSignIn, "/")
	if err != nil {
		return GitHubRedirect{}, err
	}
	return GitHubRedirect{Enabled: true, ProviderURL: st.Location, TemporaryToken: st.Cookie, Expires: st.Expires}, nil
}

// GitHubTokenSignIn finishes a sign-in GitHubRedirect started, for a
// client that redeems GitHub's code itself: the state and the temporary
// token must name one live request of the organization, which is consumed
// once, or the sign-in is ErrRequest. The rest is GitHubCallback's.
func (s *SignIn) GitHubTokenSignIn(ctx context.Context, in GitHubToken) (SignedIn, error) {
	org, err := s.apiOrganization(ctx, in.Organization)
	if err != nil {
		return SignedIn{}, err
	}
	if err := s.allowGitHub(ctx, org.ID); err != nil {
		return SignedIn{}, err
	}
	if in.State == "" || in.TemporaryToken == "" {
		return SignedIn{}, ErrRequest
	}
	r, err := s.consume(ctx, in.State, in.TemporaryToken)
	if err != nil {
		return SignedIn{}, err
	}
	if r.OrganizationID != org.ID || r.Purpose != PurposeSignIn {
		return SignedIn{}, fmt.Errorf("%w: the request is not a sign-in of %s", ErrRequest, org.Slug)
	}
	// No browser holds the request, so it cannot wait for a security
	// key's assertion.
	r.ID = kernel.ULID{}
	return s.redeemGitHub(ctx, r, in.Code, "", nil, in.IP)
}

// GitHubUserSignIn signs in the GitHub user a GitHub token acts for
// through the organization's enabled GitHub OAuth provider, as a code's
// sign-in does once the code is redeemed. The token must be one GitHub
// issued to the provider's own OAuth App, which Check confirms before the
// user is read: a token another App obtained, or a personal access token,
// would otherwise sign its user in without the provider's authorization
// flow. A token GitHub refuses, or issued to another App or to none, is
// ErrToken; an organization without an enabled GitHub OAuth provider is
// ErrNotOffered.
func (s *SignIn) GitHubUserSignIn(ctx context.Context, slug, token, ip string) (SignedIn, error) {
	p, ok, err := s.githubProvider(ctx, slug)
	if err != nil {
		return SignedIn{}, err
	}
	if !ok {
		return SignedIn{}, fmt.Errorf("%w: no enabled GitHub OAuth provider", ErrNotOffered)
	}
	if token == "" {
		return SignedIn{}, fmt.Errorf("%w: no GitHub token", ErrToken)
	}
	secret, err := s.d.Store.ProviderSecret(ctx, p.OrganizationID, p.ID)
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the store names the read
	}
	owner, err := s.d.GitHub.Check(ctx, GitHubEndpointsOf(p.Settings.BaseURL), Client{
		ID: p.Settings.ClientID, Secret: string(secret.Reveal()),
	}, token)
	if err != nil {
		return SignedIn{}, err //nolint:wrapcheck // the adapter marks ErrToken or ErrProvider
	}
	return s.signInGitHub(ctx, p, Request{Purpose: PurposeSignIn}, token, owner, nil, ip)
}

// githubProvider is the enabled GitHub OAuth provider of the organization
// slug names, its kind's default when that is enabled and otherwise the
// oldest, and false when it has none; one the tier refuses is a
// *featuresapi.Refusal.
func (s *SignIn) githubProvider(ctx context.Context, slug string) (Provider, bool, error) {
	org, err := s.apiOrganization(ctx, slug)
	if err != nil {
		return Provider{}, false, err
	}
	all, err := s.d.Store.Providers(ctx, org.ID)
	if err != nil {
		return Provider{}, false, err //nolint:wrapcheck // the store names the read
	}
	var (
		out   Provider
		found bool
	)
	for _, p := range all {
		if p.Kind == GitHubOAuth && p.Enabled() && (!found || p.Default && !out.Default) {
			out, found = p, true
		}
	}
	if !found {
		return Provider{}, false, nil
	}
	if err := s.allowGitHub(ctx, org.ID); err != nil {
		return Provider{}, false, err
	}
	return out, true, nil
}

// allowGitHub refuses a GitHub OAuth sign-in the organization's tier lacks
// the kind's feature for, as a start through the sign-in pages does.
func (s *SignIn) allowGitHub(ctx context.Context, org kernel.OrganizationID) error {
	if s.d.Features == nil {
		return nil
	}
	//nolint:wrapcheck // a *featuresapi.Refusal, answered as it is
	return s.d.Features.AllowAccount(ctx, org, kernel.AccountID{}, GitHubOAuth.Feature())
}

// apiOrganization is the organization an operation names by its slug, or
// the installation's only one when slug is empty; with several and none
// named, it is port.ErrNotFound.
func (s *SignIn) apiOrganization(ctx context.Context, slug string) (organization.Organization, error) {
	if slug == "" {
		sole, ok, err := s.d.Store.SoleOrganization(ctx)
		if err != nil {
			return organization.Organization{}, err //nolint:wrapcheck // the store names the read
		}
		if !ok {
			return organization.Organization{}, fmt.Errorf("%w: name the organization", port.ErrNotFound)
		}
		slug = string(sole)
	}
	return s.organization(ctx, slug)
}
