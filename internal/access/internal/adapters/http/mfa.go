package http

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// maxCeremonyBody bounds a ceremony's JSON; a credential with its
// attestation is a few kilobytes.
const maxCeremonyBody = 64 << 10

// noRelyingParty is the detail of a security key operation on a server
// whose public URL has no domain name to be WebAuthn's relying party.
const noRelyingParty = "Security keys are unavailable on this server: WebAuthn needs its public URL to have a domain name, not an IP address, as its host."

// MFA serves a member's security key ceremonies beside the APIs: the page
// a held sign-in sends its browser to, and the WebAuthn ceremonies, for
// the member of the browser's held sign-in or else of its session.
//
// ref: decision 0006 § "Human login"
type MFA struct {
	svc    *mfa.Service
	signIn *sso.SignIn
	auth   *authn.Service
	origin string
}

// NewMFA returns the ceremonies over svc, completing held sign-ins through
// signIn and reading a browser's session through auth. A POST must carry
// an Origin of publicURL.
func NewMFA(svc *mfa.Service, signIn *sso.SignIn, auth *authn.Service, publicURL string) MFA {
	return MFA{svc: svc, signIn: signIn, auth: auth, origin: Origin(publicURL)}
}

// Routes mounts the page and the ceremonies on r.
func (m MFA) Routes(r chi.Router) {
	r.Get(accessapi.MFAPattern, m.page)
	r.Post(accessapi.MFARegistrationPattern, m.begin(mfa.PurposeRegistration))
	r.Post(accessapi.MFARegistrationFinishPattern, m.register)
	r.Post(accessapi.MFAAssertionPattern, m.begin(mfa.PurposeAssertion))
	r.Post(accessapi.MFAAssertionFinishPattern, m.assert)
}

// holder is a ceremony's holder: the sign-in held for the browser's
// request cookie, else the member of its live session, with the cookie it
// read; neither is sso.ErrRequest, and a session of no member, such as the
// break-glass admin's, mfa.ErrNoMember.
func (m MFA) holder(r *http.Request) (mfa.Holder, string, error) {
	ctx := r.Context()
	if c, err := r.Cookie(sso.RequestCookie); err == nil && c.Value != "" {
		h, err := m.signIn.Held(ctx, c.Value)
		if err == nil {
			return mfa.Holder{
				OrganizationID: h.OrganizationID, SignInID: h.Request,
				Member: mfa.Member{ID: h.MemberID, Login: h.Signed.Identity.Login, Name: h.Signed.Identity.Name},
			}, c.Value, nil
		}
		if !errors.Is(err, sso.ErrRequest) {
			return mfa.Holder{}, "", err //nolint:wrapcheck // the store marks an unreachable database
		}
	}
	c, err := r.Cookie(session.CookieName)
	if err != nil || c.Value == "" {
		return mfa.Holder{}, "", sso.ErrRequest
	}
	p, _, err := m.auth.AuthenticateBrowser(ctx, c.Value, authn.ReachOrganization)
	if errors.Is(err, authn.ErrUnauthenticated) {
		return mfa.Holder{}, "", sso.ErrRequest
	}
	if err != nil {
		return mfa.Holder{}, "", err //nolint:wrapcheck // as above
	}
	if p.MemberID.IsZero() {
		return mfa.Holder{}, "", mfa.ErrNoMember
	}
	return mfa.Holder{
		OrganizationID: p.OrganizationID, SessionID: p.SessionID,
		Member: mfa.Member{ID: p.MemberID, Login: p.Login, Name: p.Name},
	}, "", nil
}

// mfaPage is what the security key page shows: the member's first key's
// registration, or an assertion by one of its keys.
type mfaPage struct {
	Nonce    string
	Register bool
	Login    string
}

var mfaTemplate = template.Must(template.New("mfa").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Security key</title></head>
<body>
<h1>Security key</h1>
<p>Signing in as <strong>{{.Login}}</strong>.</p>
<form id="ceremony" data-register="{{.Register}}">
{{if .Register}}<p>Register a security key to continue.</p>
<label>Name <input id="name" required maxlength="100" value="Security key"></label>
{{else}}<p>Use your security key to continue.</p>{{end}}
<button type="submit">Continue</button>
</form>
<p id="message" role="alert"></p>
<script nonce="{{.Nonce}}">
(() => {
  const dec = s => { s = s.replace(/-/g, '+').replace(/_/g, '/'); while (s.length % 4) s += '='; return Uint8Array.from(atob(s), c => c.charCodeAt(0)); };
  const enc = b => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const post = async (path, body) => {
    const init = {method: 'POST', credentials: 'same-origin'};
    if (body !== undefined) { init.headers = {'Content-Type': 'application/json'}; init.body = JSON.stringify(body); }
    const r = await fetch(path, init);
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.detail || r.statusText);
    return j;
  };
  const register = async name => {
    const b = await post('/auth/mfa/registration');
    const o = b.options.publicKey;
    o.challenge = dec(o.challenge); o.user.id = dec(o.user.id);
    (o.excludeCredentials || []).forEach(c => { c.id = dec(c.id); });
    const c = await navigator.credentials.create({publicKey: o});
    await post('/auth/mfa/registration/' + b.challengeId, {name, credential: {
      id: c.id, rawId: enc(c.rawId), type: c.type,
      response: {clientDataJSON: enc(c.response.clientDataJSON), attestationObject: enc(c.response.attestationObject)},
    }});
  };
  const assert = async () => {
    const b = await post('/auth/mfa/assertion');
    const o = b.options.publicKey;
    o.challenge = dec(o.challenge);
    (o.allowCredentials || []).forEach(c => { c.id = dec(c.id); });
    const c = await navigator.credentials.get({publicKey: o});
    const r = c.response;
    const done = await post('/auth/mfa/assertion/' + b.challengeId, {
      id: c.id, rawId: enc(c.rawId), type: c.type,
      response: {clientDataJSON: enc(r.clientDataJSON), authenticatorData: enc(r.authenticatorData),
        signature: enc(r.signature), userHandle: r.userHandle ? enc(r.userHandle) : null},
    });
    location.assign(done.returnTo || '/');
  };
  const form = document.getElementById('ceremony');
  form.addEventListener('submit', async e => {
    e.preventDefault();
    try {
      if (form.dataset.register === 'true') await register(document.getElementById('name').value);
      await assert();
    } catch (err) {
      document.getElementById('message').textContent = err.message;
    }
  });
})();
</script>
</body>
</html>
`))

// page answers the security key page of the browser's holder, or the
// refusal page for none.
func (m MFA) page(w http.ResponseWriter, r *http.Request) {
	h, _, err := m.holder(r)
	if err != nil {
		refuse(w, r, err)
		return
	}
	keyed, err := m.svc.Registered(r.Context(), h)
	if err != nil {
		refuse(w, r, err)
		return
	}
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	nonce := base64.RawURLEncoding.EncodeToString(b)
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	hd.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+
		"'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	_ = mfaTemplate.Execute(w, mfaPage{Nonce: nonce, Register: !keyed, Login: h.Member.Login})
}

// started is a begun ceremony's answer: the challenge its finish names,
// and the options the browser's navigator.credentials call takes.
type started struct {
	ChallengeID string          `json:"challengeId"`
	Options     json.RawMessage `json:"options"`
}

// begin begins a ceremony of purpose for the browser's holder.
func (m MFA) begin(purpose mfa.Purpose) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := m.read(w, r, true); err != nil {
			ceremonyFailure(w, r, err)
			return
		}
		h, _, err := m.holder(r)
		if err != nil {
			ceremonyFailure(w, r, err)
			return
		}
		opts, id, err := m.svc.Begin(r.Context(), h, purpose)
		if err != nil {
			ceremonyFailure(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, started{ChallengeID: id.String(), Options: opts})
	}
}

// keyRegistration is a registration's finish: the key's name and the
// credential the browser created.
type keyRegistration struct {
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

// keyRegistered is a registered key's answer.
type keyRegistered struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
}

// register finishes a registration, registering the browser's key for
// its holder's member.
func (m MFA) register(w http.ResponseWriter, r *http.Request) {
	body, err := m.read(w, r, false)
	if err != nil {
		ceremonyFailure(w, r, err)
		return
	}
	var in keyRegistration
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || len(in.Credential) == 0 {
		ceremonyFailure(w, r, problem.InvalidRequest.Error(
			"The body is not a registration: a name and the browser's credential."))
		return
	}
	h, _, err := m.holder(r)
	if err != nil {
		ceremonyFailure(w, r, err)
		return
	}
	k, err := m.svc.Register(r.Context(), h, chi.URLParam(r, "challengeId"), in.Name, in.Credential)
	if err != nil {
		ceremonyFailure(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, keyRegistered{ID: k.ID.String(), Name: k.Name, CreatedAt: k.CreatedAt.Unix()})
}

// asserted is an assertion's answer: where a completed sign-in's browser
// goes, empty for a session's assertion.
type asserted struct {
	ReturnTo string `json:"returnTo"`
}

// assert finishes an assertion by the holder's member's key. A held
// sign-in completes: the browser gets its session and leaves the
// request's cookie behind.
func (m MFA) assert(w http.ResponseWriter, r *http.Request) {
	body, err := m.read(w, r, false)
	if err != nil {
		ceremonyFailure(w, r, err)
		return
	}
	h, cookie, err := m.holder(r)
	if err != nil {
		ceremonyFailure(w, r, err)
		return
	}
	k, err := m.svc.Assert(r.Context(), h, chi.URLParam(r, "challengeId"), body)
	if err != nil {
		ceremonyFailure(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if h.SignInID.IsZero() {
		writeJSON(w, http.StatusOK, asserted{})
		return
	}
	in, err := m.signIn.Complete(r.Context(), h.SignInID, cookie, k.LastUsedAt)
	if err != nil {
		ceremonyFailure(w, r, err)
		return
	}
	w.Header().Add("Set-Cookie", requestCookie("", -1, false))
	w.Header().Add("Set-Cookie", sessionCookie(authn.Browser{Secret: in.Secret, Session: in.Session}))
	writeJSON(w, http.StatusOK, asserted{ReturnTo: in.ReturnTo})
}

// read checks a ceremony's request: an Origin of the public URL, as every
// write a browser's cookie authenticates needs, and a JSON body, which a
// begin may leave out. It answers the body.
func (m MFA) read(w http.ResponseWriter, r *http.Request, optional bool) ([]byte, error) {
	if m.origin == "" || r.Header.Get("Origin") != m.origin {
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.Forbidden.Error("A security key ceremony needs an Origin of the public URL.")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCeremonyBody))
	if err != nil {
		//nolint:wrapcheck // as above
		return nil, problem.PayloadTooLarge.Error("The ceremony's body is too large.")
	}
	ct := r.Header.Get("Content-Type")
	if len(body) == 0 && ct == "" {
		if optional {
			return nil, nil
		}
		return nil, problem.InvalidRequest.Error("The ceremony needs a JSON body.") //nolint:wrapcheck // as above
	}
	if media, _, err := mime.ParseMediaType(ct); err != nil || media != "application/json" {
		//nolint:wrapcheck // as above
		return nil, problem.UnsupportedMediaType.Error("A ceremony's body is application/json.")
	}
	return body, nil
}

// ceremonyFailure answers err of a ceremony as its problem: 401 for a
// browser with neither a held sign-in nor a session, 403 for a session of
// no member and for a cloned key, 404 for a challenge that is not the
// holder's live one, 409 for a held sign-in's second key or an assertion
// without a key, 409 already-exists for a registered credential, and 422
// for a name, attestation or ceremony the relying party refuses, or for a
// server without one.
func ceremonyFailure(w http.ResponseWriter, r *http.Request, err error) {
	var p problem.Problem
	fe, isField := errors.AsType[*organization.FieldError](err)
	pe, isProblem := errors.AsType[*problem.Error](err)
	switch {
	case isProblem:
		p = pe.Problem
	case errors.Is(err, sso.ErrRequest):
		p = problem.Unauthenticated.New("The browser holds neither a sign-in awaiting its security key nor a session.")
	case errors.Is(err, mfa.ErrNoMember):
		p = problem.Forbidden.New("Security keys belong to members, and the session is no member's.")
	case errors.Is(err, mfa.ErrClone):
		p = problem.Forbidden.New("The security key's signature counter did not increase, as a cloned key's does not.")
	case errors.Is(err, mfa.ErrChallenge):
		p = problem.NotFound.New("No such ceremony: it is another's, used, or expired. Begin again.")
	case errors.Is(err, mfa.ErrRegistered):
		p = problem.InvalidState.New("The member has a security key; assert with it.")
	case errors.Is(err, mfa.ErrNoKey):
		p = problem.InvalidState.New("The member has no security key; register one.")
	case errors.Is(err, mfa.ErrDuplicate):
		p = problem.AlreadyExists.New("The security key is registered already.")
	case isField:
		p = problem.ValidationFailed.New(fe.Error())
	case errors.Is(err, mfa.ErrAttestation), errors.Is(err, mfa.ErrCeremony):
		p = problem.ValidationFailed.New(err.Error())
	case errors.Is(err, mfa.ErrNoRelyingParty):
		p = problem.ValidationFailed.New(noRelyingParty)
	case errors.Is(err, kernel.ErrUnavailable):
		p = problem.ServiceUnavailable.New("Security keys are unavailable for the moment. Try again shortly.")
	default:
		f := refusalOf(err)
		if f.status >= http.StatusInternalServerError {
			slog.ErrorContext(r.Context(), "security key ceremony failed", "err", err)
			problem.Internal(w)
			return
		}
		p = problem.Forbidden.New(f.message)
	}
	w.Header().Set("Cache-Control", "no-store")
	problem.Write(w, p)
}

// heldCookieKept replaces the Set-Cookie that removes the request's
// cookie with one that keeps cookie for the held sign-in's ceremonies,
// SameSite=Lax as they are the server's own pages' requests.
func heldCookieKept(w http.ResponseWriter, cookie string) {
	h := w.Header()
	var kept []string
	for _, c := range h.Values("Set-Cookie") {
		if !strings.HasPrefix(c, sso.RequestCookie+"=") {
			kept = append(kept, c)
		}
	}
	h.Del("Set-Cookie")
	for _, c := range kept {
		h.Add("Set-Cookie", c)
	}
	h.Add("Set-Cookie", requestCookie(cookie, int(sso.RequestTTL.Seconds()), false))
}

// signedIn answers a finished sign-in: its session and where it was going,
// or, for one held for the member's security key, the request's cookie
// kept and the security key page.
func signedIn(w http.ResponseWriter, r *http.Request, in sso.SignedIn, cookie string) {
	if in.Held {
		heldCookieKept(w, cookie)
		redirect(w, r, accessapi.MFAPattern)
		return
	}
	w.Header().Add("Set-Cookie", sessionCookie(authn.Browser{Secret: in.Secret, Session: in.Session}))
	redirect(w, r, in.ReturnTo)
}
