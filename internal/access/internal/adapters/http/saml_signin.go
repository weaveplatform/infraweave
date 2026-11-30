package http

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
)

// samlMetadata answers the organization's service provider metadata,
// which its identity provider is configured with.
func (s SignIn) samlMetadata(w http.ResponseWriter, r *http.Request) {
	md, err := s.svc.SAMLMetadata(r.Context(), chi.URLParam(r, "organization"))
	if err != nil {
		refuse(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(md) //nolint:gosec // XML the service provider builds, served as metadata, never HTML
}

// acs finishes a SAML sign-in from the Response the identity provider's
// form posts, and sends the browser where it was going, signed in. The
// request's cookie goes either way, as it does at an OIDC callback. A
// Response that answers no request starts a sign-in at the identity
// provider that sent it, with 303 so the browser follows with a GET. The
// form is bounded by server.max_body_bytes, as every request body is.
func (s SignIn) acs(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Set-Cookie", requestCookie("", -1, true))
	if err := r.ParseForm(); err != nil {
		refuse(w, r, sso.ErrRequest)
		return
	}
	by, err := s.browser(r)
	if err != nil {
		refuse(w, r, err)
		return
	}
	var cookie string
	if c, err := r.Cookie(sso.RequestCookie); err == nil {
		cookie = c.Value
	}
	in, err := s.svc.ACS(r.Context(), sso.ACS{
		Organization: chi.URLParam(r, "organization"),
		Response:     r.PostForm.Get("SAMLResponse"),
		RelayState:   r.PostForm.Get("RelayState"),
		Cookie:       cookie, By: by, IP: ratelimit.ClientAddr(r),
	})
	if u, ok := errors.AsType[*sso.Unsolicited](err); ok {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, u.Path, http.StatusSeeOther)
		return
	}
	if err != nil {
		refuse(w, r, err)
		return
	}
	w.Header().Add("Set-Cookie", sessionCookie(authn.Browser{Secret: in.Secret, Session: in.Session}))
	redirect(w, r, in.ReturnTo)
}
