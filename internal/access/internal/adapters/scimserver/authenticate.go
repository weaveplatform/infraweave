package scimserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	scimerrors "github.com/elimity-com/scim/errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
)

// Authenticator authenticates the SCIM service provider's requests: a
// bearer token a SCIM client's grant issued, whose audience is the SCIM
// base URL, and nothing else, so no API token reaches SCIM. Every
// request needs one, so access, which no SCIM route sets, is not read. A
// refusal is a SCIM error: 401 for a missing or refused token, 503 when
// the sessions cannot be read, so a client retries rather than discards
// a good token.
type Authenticator struct {
	auth func(ctx context.Context, raw string) (kernel.Principal, token.Claims, error)
}

// NewAuthenticator returns the SCIM service provider's authenticator over
// auth, authn.Service's AuthenticateSCIM.
func NewAuthenticator(auth func(ctx context.Context, raw string) (kernel.Principal, token.Claims, error)) Authenticator {
	return Authenticator{auth: auth}
}

// Middleware implements accessapi.Authenticator.
func (a Authenticator) Middleware(func(*http.Request) accessapi.Access) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, ok := bearer(r)
			if !ok {
				Unauthenticated(w)
				return
			}
			p, _, err := a.auth(r.Context(), raw)
			switch {
			case errors.Is(err, authn.ErrUnauthenticated):
				Unauthenticated(w)
				return
			case errors.Is(err, kernel.ErrUnavailable):
				Write(w, scimerrors.ScimError{
					Status: http.StatusServiceUnavailable, Detail: "The service is unavailable; retry the request.",
				})
				return
			case err != nil:
				Write(w, scimerrors.ScimErrorInternal)
				return
			}
			ctx := accessapi.WithClientAddr(r.Context(), ratelimit.ClientAddr(r))
			next.ServeHTTP(w, r.WithContext(kernel.WithPrincipal(ctx, p)))
		})
	}
}

// bearer is the token of an Authorization: Bearer header, whose scheme is
// case-insensitive (RFC 9110).
func bearer(r *http.Request) (string, bool) {
	scheme, raw, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	raw = strings.TrimSpace(raw)
	return raw, ok && strings.EqualFold(scheme, "Bearer") && raw != ""
}
