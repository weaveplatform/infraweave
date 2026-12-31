package http

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"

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
// authorization endpoint is a page that reads the browser's session itself,
// and answers a page, a redirect or OAuth's JSON error, never a problem.
//
// ref: decision 0014 § "Routes and packages"
type TerraformLogin struct {
	svc  *terraformlogin.Service
	auth *authn.Service
	// origin is the public URL's origin, which the member's answer must
	// carry.
	origin string
}

// NewTerraformLogin returns the protocol over svc, reading a browser's
// session through auth, for the public URL publicURL.
func NewTerraformLogin(svc *terraformlogin.Service, auth *authn.Service, publicURL string) TerraformLogin {
	return TerraformLogin{svc: svc, auth: auth, origin: Origin(publicURL)}
}

// Routes mounts the authorization and token endpoints on r.
func (t TerraformLogin) Routes(r chi.Router) {
	r.Get(accessapi.TerraformLoginPattern, t.ask)
	r.Post(accessapi.TerraformLoginPattern, t.answer)
	r.Post(accessapi.TerraformTokenPattern, t.token)
}

// loginPage is what the page that asks the member shows: who is signed in,
// and the accounts that admit them.
type loginPage struct {
	Login    string
	Accounts []loginAccount
}

type loginAccount struct {
	ID, Name, Slug string
	Selected       bool
}

// The form posts to the page's own address, whose query is the CLI's
// request.
var loginPageTemplate = template.Must(template.New("terraform-login").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Authorize Terraform</title></head>
<body>
<h1>Authorize Terraform</h1>
<p>Terraform or OpenTofu on this computer is asking to sign in as <strong>{{.Login}}</strong>.</p>
<p>It will be able to do everything you can do in the account you choose. If you did not just run
<code>terraform login</code> or <code>tofu login</code>, cancel.</p>
<form method="post">
{{if .Accounts}}<fieldset>
<legend>Account</legend>
{{range .Accounts}}<p><label><input type="radio" name="account" value="{{.ID}}" required{{if .Selected}} checked{{end}}> {{.Name}} ({{.Slug}})</label></p>
{{end}}</fieldset>
<button type="submit" name="decision" value="authorize">Authorize</button>
{{else}}<p id="message">No account admits you, so there is nothing to sign in to.</p>
{{end}}<button type="submit" name="decision" value="cancel" formnovalidate>Cancel</button>
</form>
</body>
</html>
`))

// ask answers the page that asks the member whether the CLI may sign in as
// them, and to which account, the one the browser works in selected, or
// the only one. It appears for every request, since any program on the
// member's computer can make one and none can prove which it is.
//
// ref: decision 0006 § "Terraform login"
// ref: capture C363
func (t TerraformLogin) ask(w http.ResponseWriter, r *http.Request) {
	p, ss, ok := t.request(w, r)
	if !ok {
		return
	}
	accounts, err := t.auth.Accounts(r.Context(), ss.Principal())
	if err != nil {
		writeOAuthError(w, err)
		return
	}
	page := loginPage{Login: ss.Login}
	for _, a := range accounts {
		page.Accounts = append(page.Accounts, loginAccount{
			ID: a.ID.String(), Name: a.Name, Slug: string(a.Slug),
			Selected: a.ID == ss.AccountID || len(accounts) == 1,
		})
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; form-action 'self' "+formTarget(p.RedirectURI)+
		"; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	// no-referrer would have the browser post the form with the Origin
	// null, which answer refuses.
	h.Set("Referrer-Policy", "same-origin")
	_ = loginPageTemplate.Execute(w, page)
}

// formTarget is the Content-Security-Policy source of the loopback
// redirect URI raw: a browser holds the redirect that answers a form to
// the page's form-action too. A source cannot name an IPv6 address, so
// http alone stands for one.
func formTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || strings.Contains(u.Host, "[") {
		return "http:"
	}
	return "http://" + u.Host
}

// answer takes the member's answer to the page. Authorizing sends the
// browser to the CLI's listener with a code for the chosen account.
// Cancelling issues none and stays here: the CLI has no answer for a
// refused login, and waits on until it is stopped. The answer needs an
// Origin of the public URL, so no other site answers for the member.
//
// ref: decision 0006 § "Terraform login"
func (t TerraformLogin) answer(w http.ResponseWriter, r *http.Request) {
	if t.origin == "" || r.Header.Get("Origin") != t.origin {
		refuseLogin(w, "This answer did not come from the page that asks for it.")
		return
	}
	p, ss, ok := t.request(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, &oauth.Error{Code: oauth.CodeInvalidRequest, Description: "the body is not a form"})
		return
	}
	switch r.PostForm.Get("decision") {
	case "authorize":
	case "cancel":
		render(w, http.StatusOK, signInPage{
			Title:   "Login cancelled",
			Message: "Terraform was not signed in. It is still waiting: press Ctrl+C in your terminal to stop it.",
		})
		return
	default:
		writeOAuthError(w, &oauth.Error{
			Code: oauth.CodeInvalidRequest, Description: "decision must be authorize or cancel",
		})
		return
	}
	acct, err := kernel.ParseAccountID(r.PostForm.Get("account"))
	if err != nil {
		writeOAuthError(w, &oauth.Error{Code: oauth.CodeInvalidRequest, Description: "account must be an account's ID"})
		return
	}
	loc, err := t.svc.Authorize(r.Context(), p, ss, acct)
	if err != nil {
		denied, policy := errors.AsType[*session.LoginDenied](err)
		switch {
		case policy:
			refuseLogin(w, denied.Message)
		case seatRefusal(err) != nil:
			refuseLogin(w, "The account has no seat left for you.")
		case errors.Is(err, oauth.ErrNotAdmitted):
			refuseLogin(w, "The account does not admit you.")
		default:
			writeOAuthError(w, err)
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, loc, http.StatusSeeOther) //nolint:gosec // a loopback URI terraformlogin.Check passed
}

// refuseLogin answers 403 with a page that says why no code was issued.
func refuseLogin(w http.ResponseWriter, message string) {
	render(w, http.StatusForbidden, signInPage{Title: "Login refused", Message: message, Code: "forbidden"})
}

// request is the CLI's authorization request r carries in its query, with
// the browser's live session. Without them it has answered, and is false:
// 400 in place for a request the CLI would not make, and 302 to the
// sign-in, returning here, for a browser with no live session. The
// request is checked first, so a refused one never goes through a sign-in.
func (t TerraformLogin) request(w http.ResponseWriter, r *http.Request) (terraformlogin.AuthorizeParams, session.Session, bool) {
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
		return p, session.Session{}, false
	}
	ss, ok, err := t.browser(r)
	if err != nil {
		writeOAuthError(w, err)
		return p, ss, false
	}
	if !ok {
		redirect(w, r, accessapi.SignInPattern+"?"+url.Values{"return_to": {r.URL.RequestURI()}}.Encode())
	}
	return p, ss, ok
}

// browser is the live browser session the request's cookie names, of an
// account or of an organization in none, and false when it names none.
func (t TerraformLogin) browser(r *http.Request) (session.Session, bool, error) {
	c, err := r.Cookie(session.CookieName)
	if err != nil || c.Value == "" {
		return session.Session{}, false, nil
	}
	_, ss, err := t.auth.AuthenticateBrowser(r.Context(), c.Value, authn.ReachOrganization)
	if errors.Is(err, authn.ErrUnauthenticated) {
		return session.Session{}, false, nil
	}
	if err != nil {
		return session.Session{}, false, err //nolint:wrapcheck // the store marks an unreachable database
	}
	return ss, true, nil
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
