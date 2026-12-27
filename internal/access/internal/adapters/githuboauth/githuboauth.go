package githuboauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/go-github/v93/github"
	"golang.org/x/oauth2"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
)

// MaxBody bounds each answer GitHub sends; a user, its e-mails, a page of
// its teams and a token are a few kilobytes.
const MaxBody = 1 << 20

// perPage is the page size of the e-mail and team lists, GitHub's largest.
const perPage = 100

// GitHub is sso.GitHub over an HTTPS client.
type GitHub struct{ client *http.Client }

var _ sso.GitHub = (*GitHub)(nil)

// New returns the adapter sending through client, whose timeout bounds
// each request with its answer's body, and which reads at most MaxBody of
// each answer.
func New(client *http.Client) *GitHub {
	c := *client
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = bounded{base}
	return &GitHub{client: &c}
}

// bounded reads at most MaxBody of each answer; past it the read fails,
// and so does the decode reading it.
type bounded struct{ rt http.RoundTripper }

func (b bounded) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := b.rt.RoundTrip(r)
	if err != nil {
		return nil, err //nolint:wrapcheck // the transport names the request
	}
	resp.Body = &capped{r: io.LimitReader(resp.Body, MaxBody+1), c: resp.Body}
	return resp, nil
}

// errTooLarge fails a read past MaxBody.
var errTooLarge = fmt.Errorf("an answer exceeds %d bytes", MaxBody)

type capped struct {
	r io.Reader
	c io.Closer
	n int64
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > MaxBody {
		return n, errTooLarge
	}
	return n, err //nolint:wrapcheck // io.EOF stays io.EOF
}

func (c *capped) Close() error { return c.c.Close() } //nolint:wrapcheck // the body's own

// Exchange implements sso.GitHub with golang.org/x/oauth2: GitHub answers
// the access token, and an error in place of one, such as
// bad_verification_code for a code redeemed already or a verifier that is
// not its challenge's, is sso.ErrToken.
func (g *GitHub) Exchange(ctx context.Context, ep sso.GitHubEndpoints, c sso.Client, code, verifier string) (string, error) {
	conf := oauth2.Config{
		ClientID:     c.ID,
		ClientSecret: c.Secret,
		Endpoint: oauth2.Endpoint{
			AuthURL: ep.Authorize, TokenURL: ep.Token, AuthStyle: oauth2.AuthStyleInParams,
		},
		RedirectURL: c.RedirectURI,
	}
	tok, err := conf.Exchange(context.WithValue(ctx, oauth2.HTTPClient, g.client), code,
		oauth2.VerifierOption(verifier))
	if re, ok := errors.AsType[*oauth2.RetrieveError](err); ok && re.ErrorCode != "" &&
		(re.Response == nil || re.Response.StatusCode < http.StatusInternalServerError) {
		return "", fmt.Errorf("%w: GitHub refused the code: %s", sso.ErrToken, re.ErrorCode)
	}
	if err != nil {
		return "", fmt.Errorf("%w: GitHub's token endpoint: %w", sso.ErrProvider, err)
	}
	return tok.AccessToken, nil
}

// User implements sso.GitHub with go-github: the user, its e-mails, its
// teams and its membership of org. GitHub refusing the token is
// sso.ErrToken; no membership, which GitHub answers 404, is none.
func (g *GitHub) User(ctx context.Context, ep sso.GitHubEndpoints, org, token string) (sso.GitHubUser, error) {
	c, err := github.NewClient(
		github.WithHTTPClient(g.client),
		github.WithURLs(&ep.API, &ep.API),
		github.WithAuthToken(token),
	)
	if err != nil {
		return sso.GitHubUser{}, fmt.Errorf("%w: a client of %s: %w", sso.ErrProvider, ep.API, err)
	}
	u, _, err := c.Users.Get(ctx, "")
	if err != nil {
		return sso.GitHubUser{}, classify("the user", err)
	}
	out := sso.GitHubUser{ID: u.GetID(), Login: u.GetLogin(), Name: u.GetName(), AvatarURL: u.GetAvatarURL()}
	for e, err := range c.Users.ListEmailsIter(ctx, &github.ListOptions{PerPage: perPage}) {
		if err != nil {
			return sso.GitHubUser{}, classify("the user's e-mails", err)
		}
		if e.GetPrimary() && e.GetVerified() {
			out.Email = e.GetEmail()
		}
	}
	for t, err := range c.Teams.ListUserTeamsIter(ctx, &github.ListOptions{PerPage: perPage}) {
		if err != nil {
			return sso.GitHubUser{}, classify("the user's teams", err)
		}
		if strings.EqualFold(t.GetOrganization().GetLogin(), org) {
			out.Teams = append(out.Teams, t.GetSlug())
		}
	}
	m, _, err := c.Organizations.GetOrgMembership(ctx, out.Login, org)
	if er, ok := errors.AsType[*github.ErrorResponse](err); ok && er.Response != nil &&
		er.Response.StatusCode == http.StatusNotFound {
		return out, nil
	}
	if err != nil {
		return sso.GitHubUser{}, classify("the user's membership of "+org, err)
	}
	if m.GetState() == "active" {
		out.Role = m.GetRole()
	}
	return out, nil
}

// Check implements sso.GitHub with go-github's check of a token,
// POST applications/{client_id}/token under the API's base URL,
// authenticating as the OAuth App with its client ID and secret. GitHub
// answers 404 for a token it did not issue to the App, another App's or
// a personal access token, and 422 for one it cannot check; both are
// sso.ErrToken. Any other refusal, such as a 401 for the App's own
// credentials, says the provider is misconfigured rather than the token
// bad, so it is sso.ErrProvider with GitHub failing.
//
// ref: https://docs.github.com/rest/apps/oauth-applications#check-a-token
func (g *GitHub) Check(ctx context.Context, ep sso.GitHubEndpoints, c sso.Client, token string) (int64, error) {
	basic := &github.BasicAuthTransport{Username: c.ID, Password: c.Secret, Transport: g.client.Transport}
	hc := *g.client
	hc.Transport = basic
	gc, err := github.NewClient(github.WithHTTPClient(&hc), github.WithURLs(&ep.API, &ep.API))
	if err != nil {
		return 0, fmt.Errorf("%w: a client of %s: %w", sso.ErrProvider, ep.API, err)
	}
	// The App's credentials go to the API's own origin alone, never to a
	// host a redirect names; with no origins named, the transport sends
	// them to github.com's API whatever the provider's base URL.
	api, _ := url.Parse(gc.BaseURL()) // WithURLs parsed it already
	basic.AllowedOrigins = []*url.URL{api}
	a, _, err := gc.Authorizations.Check(ctx, c.ID, token)
	if er, ok := errors.AsType[*github.ErrorResponse](err); ok && er.Response != nil &&
		(er.Response.StatusCode == http.StatusNotFound || er.Response.StatusCode == http.StatusUnprocessableEntity) {
		return 0, fmt.Errorf("%w: GitHub did not issue the token to the App", sso.ErrToken)
	}
	if err != nil {
		return 0, fmt.Errorf("%w: checking the token: %w", sso.ErrProvider, err)
	}
	if id := a.GetUser().GetID(); id > 0 {
		return id, nil
	}
	return 0, fmt.Errorf("%w: GitHub checked the token and named no user", sso.ErrProvider)
}

// classify marks GitHub's 401, a token it does not know or has revoked,
// as sso.ErrToken, and any other failure, a rate limit, a 5xx, a timeout
// or a body that is not the API's, as sso.ErrProvider.
func classify(what string, err error) error {
	if er, ok := errors.AsType[*github.ErrorResponse](err); ok && er.Response != nil &&
		er.Response.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w: GitHub refused the token reading %s", sso.ErrToken, what)
	}
	return fmt.Errorf("%w: reading %s: %w", sso.ErrProvider, what, err)
}
