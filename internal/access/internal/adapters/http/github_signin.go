package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// githubCallback finishes a GitHub OAuth sign-in and sends the browser
// where it was going, signed in, as callback finishes an OIDC one.
func (s SignIn) githubCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	w.Header().Add("Set-Cookie", requestCookie("", -1, false))
	by, err := s.browser(r)
	if err != nil {
		refuse(w, r, err)
		return
	}
	var cookie string
	if c, err := r.Cookie(sso.RequestCookie); err == nil {
		cookie = c.Value
	}
	in, err := s.svc.GitHubCallback(r.Context(), sso.Callback{
		State: q.Get("state"), Code: q.Get("code"), Error: q.Get("error"),
		Cookie: cookie, By: by, IP: ratelimit.ClientAddr(r),
	})
	if err != nil {
		refuse(w, r, err)
		return
	}
	signedIn(w, r, in, cookie)
}

// slug is the organization an operation's optional parameter names, empty
// for none.
func slug(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// OauthRedirect starts a sign-in through the organization's GitHub OAuth
// provider for a client that sends the browser to GitHub itself
// (POST /auth/github/redirect), and sets the request's cookie to the
// temporary token, so GitHub's return to the callback completes it in
// the same browser.
//
// ref: decision 0006 § "Human login"
func (s Server) OauthRedirect(ctx context.Context, req api.OauthRedirectRequestObject) (api.OauthRedirectResponseObject, error) {
	rd, err := s.signIn.GitHubRedirect(ctx, slug(req.Params.Organization))
	if err != nil {
		return nil, githubProblem(err)
	}
	out := api.OauthRedirect200JSONResponse{Body: api.OAuthRedirect{
		Enabled: rd.Enabled, ProviderUrl: rd.ProviderURL, TemporaryToken: rd.TemporaryToken,
	}}
	if rd.Enabled {
		c := requestCookie(rd.TemporaryToken, int(sso.RequestTTL.Seconds()), false)
		out.Headers.SetCookie = &c
	}
	return out, nil
}

// OauthToken finishes a sign-in OauthRedirect started for a client that
// redeems GitHub's code itself (POST /auth/github/token). It answers the
// new browser session's ID, which authenticates nothing; the cookie it
// sets carries the credential.
func (s Server) OauthToken(ctx context.Context, req api.OauthTokenRequestObject) (api.OauthTokenResponseObject, error) {
	in, err := s.signIn.GitHubTokenSignIn(ctx, sso.GitHubToken{
		Organization: slug(req.Params.Organization),
		Code:         req.Body.Code, State: req.Body.State, TemporaryToken: req.Body.TemporaryToken,
		IP: from(ctx).addr,
	})
	if err != nil {
		return nil, githubProblem(err)
	}
	c := sessionCookie(authn.Browser{Secret: in.Secret, Session: in.Session})
	return api.OauthToken200JSONResponse{
		Body: in.Session.ID.String(), Headers: api.OauthToken200ResponseHeaders{SetCookie: &c},
	}, nil
}

// OauthUser signs in the GitHub user a GitHub token acts for
// (POST /auth/github/user), answering the user in its new browser
// session, whose cookie it sets.
func (s Server) OauthUser(ctx context.Context, req api.OauthUserRequestObject) (api.OauthUserResponseObject, error) {
	in, err := s.signIn.GitHubUserSignIn(ctx, slug(req.Params.Organization), req.Body.Token, from(ctx).addr)
	if err != nil {
		return nil, githubProblem(err)
	}
	u, err := s.userOf(ctx, in.Session.Principal(), "", in.Session.ExpiresAt)
	if err != nil {
		return nil, err
	}
	c := sessionCookie(authn.Browser{Secret: in.Secret, Session: in.Session})
	return api.OauthUser200JSONResponse{Body: u, Headers: api.OauthUser200ResponseHeaders{SetCookie: &c}}, nil
}

// githubProblem answers a GitHub OAuth sign-in's refusal: 401 for a
// request, a code or a token that signs no one in, 403 for a user outside
// the GitHub organization, a deactivated member, a full seats limit or a
// tier without the feature, 404 for an organization or provider there is
// none of, and 502 upstream-error for GitHub failing. No problem names a
// detail of GitHub's answer, which is for the server's log.
func githubProblem(err error) error {
	if refused := seatRefusal(err); refused != nil {
		return refused
	}
	if _, ok := errors.AsType[*featuresapi.Refusal](err); ok {
		return providerError(err, "")
	}
	switch {
	case errors.Is(err, sso.ErrRequest), errors.Is(err, sso.ErrToken):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.Unauthenticated.Error("GitHub's answer signs no one in, or the sign-in is unknown, used or expired.")
	case errors.Is(err, sso.ErrNotMember):
		//nolint:wrapcheck // as above
		return problem.Forbidden.Error("The GitHub user is not a member of the provider's GitHub organization.")
	case errors.Is(err, sso.ErrDeactivated):
		return problem.Forbidden.Error("This member is deactivated.") //nolint:wrapcheck // as above
	case errors.Is(err, sso.ErrMFARequired):
		//nolint:wrapcheck // as above
		return problem.Forbidden.Error("The organization enforces MFA: sign in through a browser, which asserts with a security key.")
	case errors.Is(err, sso.ErrNotOffered), errors.Is(err, port.ErrNotFound):
		//nolint:wrapcheck // as above
		return problem.NotFound.Error("The organization has no GitHub OAuth provider to sign in through.")
	case errors.Is(err, sso.ErrProvider):
		slog.Warn("GitHub sign-in failed at GitHub", "err", err)
		//nolint:wrapcheck // as above
		return problem.UpstreamError.Error("GitHub did not complete the sign-in.")
	}
	return fmt.Errorf("access: GitHub sign-in: %w", err)
}
