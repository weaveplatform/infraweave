package http

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/terraformlogin"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
)

// TerraformLogin serves Terraform's login protocol beside the APIs: its
// authorization endpoint is a browser navigation that reads the browser's
// session itself and answers a redirect or OAuth's JSON error, never a
// problem.
//
// ref: decision 0014 § "Routes and packages"
type TerraformLogin struct {
	svc  *terraformlogin.Service
	auth *authn.Service
}

// NewTerraformLogin returns the protocol over svc, reading a browser's
// session through auth.
func NewTerraformLogin(svc *terraformlogin.Service, auth *authn.Service) TerraformLogin {
	return TerraformLogin{svc: svc, auth: auth}
}

// Routes mounts the authorization and token endpoints on r.
func (t TerraformLogin) Routes(r chi.Router) {
	r.Get(accessapi.TerraformLoginPattern, t.authorize)
	r.Post(accessapi.TerraformTokenPattern, t.token)
}

// authorize answers 302 to the CLI's listener with a code, 302 to the
// sign-in, returning here, for a browser with no live session, and 400
// for a request it refuses, in place. A request is checked before the
// session, so one the CLI would not make never goes through a sign-in.
func (t TerraformLogin) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := terraformlogin.AuthorizeParams{
		ResponseType:        q.Get("response_type"),
		ClientID:            q.Get("client_id"),
		RedirectURI:         q.Get("redirect_uri"),
		State:               q.Get("state"),
		CodeChallenge:       q.Get("code_challenge"),
		CodeChallengeMethod: q.Get("code_challenge_method"),
	}
	if err := terraformlogin.Check(p); err != nil {
		writeOAuthError(w, err)
		return
	}
	caller, ss, ok, err := t.browser(r)
	if err != nil {
		writeOAuthError(w, err)
		return
	}
	if !ok {
		redirect(w, r, accessapi.SignInPattern+"?"+url.Values{"return_to": {r.URL.RequestURI()}}.Encode())
		return
	}
	if ss.AccountID.IsZero() {
		if ss, err = t.soleAccount(w, r, caller, ss); err != nil {
			writeOAuthError(w, err)
			return
		}
	}
	loc, err := t.svc.Authorize(r.Context(), p, ss)
	if err != nil {
		writeOAuthError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, loc, http.StatusFound) //nolint:gosec // a loopback URI terraformlogin.Check passed
}

// browser is the live browser session the request's cookie names, of an
// account or of an organization in none, with its principal, and false
// when it names none.
func (t TerraformLogin) browser(r *http.Request) (kernel.Principal, session.Session, bool, error) {
	c, err := r.Cookie(session.CookieName)
	if err != nil || c.Value == "" {
		return kernel.Principal{}, session.Session{}, false, nil
	}
	p, ss, err := t.auth.AuthenticateBrowser(r.Context(), c.Value, authn.ReachOrganization)
	if errors.Is(err, authn.ErrUnauthenticated) {
		return kernel.Principal{}, session.Session{}, false, nil
	}
	if err != nil {
		return kernel.Principal{}, session.Session{}, false, err //nolint:wrapcheck // the store marks an unreachable database
	}
	return p, ss, true, nil
}

// soleAccount enters the browser session ss, which works in no account,
// into the one account that admits its member, as the account switcher
// would, and sets the browser's new cookie. A member that no account or
// several admit keeps ss, which Authorize refuses, so the member chooses
// with the switcher first; an account with no seat left for the member
// is refused in place.
//
// ref: capture C363
func (t TerraformLogin) soleAccount(w http.ResponseWriter, r *http.Request, p kernel.Principal, ss session.Session) (session.Session, error) {
	accounts, err := t.auth.Accounts(r.Context(), p)
	if err != nil || len(accounts) != 1 {
		return ss, err //nolint:wrapcheck // the entry names the read
	}
	sw, err := t.auth.SwitchAccount(r.Context(), p, accounts[0].ID)
	switch {
	case seatRefusal(err) != nil:
		return ss, &oauth.Error{Code: oauth.CodeInvalidRequest, Description: "the account has no seat left for the member"}
	case errors.Is(err, authn.ErrNotAdmitted), errors.Is(err, authn.ErrUnauthenticated):
		return ss, nil
	case err != nil:
		return ss, err //nolint:wrapcheck // the entry names the write
	}
	if sw.Secret != "" {
		w.Header().Add("Set-Cookie", sessionCookie(authn.Browser{Secret: sw.Secret, Session: sw.Session}))
	}
	return sw.Session, nil
}

// token answers RFC 6749 section 5's JSON, never cached: the CLI reads
// access_token from it.
func (t TerraformLogin) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthBody)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, &oauth.Error{Code: oauth.CodeInvalidRequest, Description: "the body is not a form"})
		return
	}
	f := r.PostForm
	tok, err := t.svc.Redeem(r.Context(), terraformlogin.TokenParams{
		GrantType:    f.Get("grant_type"),
		ClientID:     f.Get("client_id"),
		Code:         f.Get("code"),
		CodeVerifier: f.Get("code_verifier"),
		RedirectURI:  f.Get("redirect_uri"),
	}, ratelimit.ClientAddr(r))
	if err != nil {
		writeOAuthError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, tok)
}
