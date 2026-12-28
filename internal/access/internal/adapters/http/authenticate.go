package http

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// Authenticator is accessapi.Authenticator over the authn service: the
// API's, which accepts a bearer token or a browser session's cookie, the
// operator API's, which accepts operator tokens alone, the worker API's,
// which accepts worker session tokens on its worker routes and run tokens
// on its runner routes, or the state backend's, which accepts run tokens,
// API keys and the API's bearer tokens as HTTP Basic passwords, and
// nothing else.
type Authenticator struct {
	token func(ctx context.Context, raw string, reach authn.Reach) (kernel.Principal, token.Claims, error)
	// runner authenticates a runner route's run token, on the worker API's
	// authenticator alone.
	runner func(ctx context.Context, raw string) (kernel.Principal, token.Claims, error)
	// apiKey authenticates an API key's ID and secret through the token
	// it is exchanged for, on the state backend's authenticator alone.
	apiKey  func(ctx context.Context, id, secret, ip string) (kernel.Principal, token.Claims, error)
	browser func(
		ctx context.Context,
		secret string,
		reach authn.Reach,
	) (kernel.Principal, session.Session, error)
	// origin is the public URL's origin, which a cookie-authenticated
	// write must name in its Origin header.
	origin string
	// worker is set on the worker API's authenticator, which alone admits
	// a route of accessapi.Worker or accessapi.Runner, so a request routed
	// to the wrong authenticator is refused rather than authenticated as
	// another surface's caller.
	worker bool
	// state is set on the state backend's authenticator, which alone
	// admits a route of accessapi.State, for the same reason.
	state bool
	// registry is set on the registry protocol's authenticator, which
	// alone admits a route of accessapi.Registry, for the same reason.
	registry bool
}

var _ accessapi.Authenticator = Authenticator{}

// NewAuthenticator returns the API's middleware source over auth. A
// browser session's write must carry an Origin of publicURL.
func NewAuthenticator(auth *authn.Service, publicURL string) Authenticator {
	return Authenticator{
		token: auth.Authenticate, browser: auth.AuthenticateBrowser,
		origin: Origin(publicURL),
	}
}

// NewOperatorAuthenticator returns the operator API's middleware source
// over auth.
func NewOperatorAuthenticator(auth *authn.Service) Authenticator {
	return Authenticator{
		token: func(ctx context.Context, raw string, _ authn.Reach) (kernel.Principal, token.Claims, error) {
			return auth.AuthenticateOperator(ctx, raw)
		},
	}
}

// NewWorkerAuthenticator returns the worker API's middleware source over
// auth. It puts the worker session token's or the run token's
// accessapi.Bearer on the request's context beside the principal.
func NewWorkerAuthenticator(auth *authn.Service) Authenticator {
	return Authenticator{
		token: func(ctx context.Context, raw string, _ authn.Reach) (kernel.Principal, token.Claims, error) {
			return auth.AuthenticateWorker(ctx, raw)
		},
		runner: auth.AuthenticateRunner,
		worker: true,
	}
}

// StateUser is the user name of the state backend's HTTP Basic
// credentials whose password is a run token.
//
// ref: decision 0010 § "Who may call what"
const StateUser = "run"

// StateAPIUser is the user name of the state backend's HTTP Basic
// credentials whose password is an API key's <id>:<secret> or a token
// the API accepts as a bearer.
//
// ref: decision 0010 § "Who may call what"
const StateAPIUser = "api"

// StateRealm is the realm of the state backend's challenge.
const StateRealm = "infraweave-state"

// NewStateAuthenticator returns the state backend's middleware source
// over auth, which Terraform's and OpenTofu's http backend send HTTP Basic
// credentials to: a run token under StateUser, and under StateAPIUser an
// API key, exchanged through keys, or a token the API admits on an
// account's route. Anything else is challenged with Basic.
func NewStateAuthenticator(auth *authn.Service, keys *authn.Exchanges) Authenticator {
	return Authenticator{
		token: auth.Authenticate, runner: auth.AuthenticateRunner,
		apiKey: keys.Authenticate, state: true,
	}
}

// RegistryKeyUser is the user of the registry's API key token form, the
// unpadded base64 of api:<id>:<secret>, as Terraform's credentials block
// holds it.
//
// ref: decision 0014 § "Authentication and authorization"; report 15 § 9.5
const RegistryKeyUser = "api"

// NewRegistryAuthenticator returns the module registry protocol's
// middleware source over auth and keys: a bearer is verified as a token
// the API admits on an account's route, a live run's in-run token among
// them, and otherwise, in the registry's API key token form, exchanged
// through keys. A request with no credential, or one
// that does not authenticate, passes with no principal and is never
// challenged, since the protocol never answers 401.
//
// ref: decision 0014 § "Authentication and authorization"
func NewRegistryAuthenticator(auth *authn.Service, keys *authn.Exchanges) Authenticator {
	return Authenticator{token: auth.Authenticate, apiKey: keys.Authenticate, registry: true}
}

// Origin is u's origin, <scheme>://<host>, as a browser sends it in an
// Origin header; empty when u is not an absolute URL.
func Origin(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Scheme == "" || p.Host == "" {
		return ""
	}
	return p.Scheme + "://" + p.Host
}

// request is what the middleware keeps of a request for the handlers: the
// client's address, and once it authenticates, the bearer token with its
// expiry, or for a browser session none and the session's end.
type request struct {
	addr         string
	token        string
	expiry       time.Time
	workerSerial int64
	browser      bool
}

type requestKey struct{}

// from is the request the middleware recorded on ctx.
func from(ctx context.Context) request {
	r, _ := ctx.Value(requestKey{}).(request)
	return r
}

// Middleware implements accessapi.Authenticator. A bearer token wins over
// a cookie. A cookie authenticates a GET or HEAD, and a write only when
// its Origin is the public URL's, so another site cannot make a signed-in
// browser write. A store that cannot be read answers 503, never 401, so a
// client retries rather than discards a good credential.
//
// ref: decision 0006 § "Sessions"
func (a Authenticator) Middleware(access func(*http.Request) accessapi.Access) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := request{addr: ratelimit.ClientAddr(r)}
			base := accessapi.WithClientAddr(r.Context(), rec.addr)
			acc := access(r)
			if acc == accessapi.Public {
				next.ServeHTTP(w, r.WithContext(context.WithValue(base, requestKey{}, rec)))
				return
			}
			if acc == accessapi.SCIM || (acc == accessapi.Worker || acc == accessapi.Runner) != a.worker ||
				(acc == accessapi.State) != a.state || (acc == accessapi.Registry) != a.registry {
				a.unauthenticated(w)
				return
			}
			if a.registry {
				ctx := context.WithValue(base, requestKey{}, rec)
				p, err := a.registryCredential(r, rec.addr)
				switch {
				case errors.Is(err, authn.ErrUnauthenticated):
				case err != nil:
					problem.Failure(w, err)
					return
				default:
					ctx = kernel.WithPrincipal(ctx, p)
				}
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			reach := reaches[acc]
			var (
				p     kernel.Principal
				again accessapi.Reauthenticate
				err   error
			)
			if a.state {
				var c token.Claims
				p, c, err = a.basic(r, rec.addr)
				rec.expiry = c.Expiry
			} else if raw, ok := bearer(r); ok {
				var c token.Claims
				if acc == accessapi.Runner {
					p, c, err = a.runner(r.Context(), raw)
				} else {
					p, c, err = a.token(r.Context(), raw, reach)
				}
				rec.token, rec.expiry, rec.workerSerial = raw, c.Expiry, c.WorkerSerial
				if acc != accessapi.Runner {
					again = func(ctx context.Context) (kernel.Principal, time.Time, error) {
						p, c, err := a.token(ctx, raw, reach)
						return p, c.Expiry, ended(err)
					}
				}
			} else if secret, ok := a.cookie(r); ok {
				var ss session.Session
				p, ss, err = a.browser(r.Context(), secret, reach)
				rec.browser, rec.expiry = true, ss.ExpiresAt
				again = func(ctx context.Context) (kernel.Principal, time.Time, error) {
					p, ss, err := a.browser(ctx, secret, reach)
					return p, ss.ExpiresAt, ended(err)
				}
			} else {
				err = authn.ErrUnauthenticated
			}
			if errors.Is(err, authn.ErrUnauthenticated) {
				a.unauthenticated(w)
				return
			}
			if err != nil {
				problem.Failure(w, err)
				return
			}
			ctx := kernel.WithPrincipal(context.WithValue(base, requestKey{}, rec), p)
			if again != nil {
				ctx = accessapi.WithReauthenticate(ctx, again)
			}
			if a.worker {
				ctx = accessapi.WithBearer(
					ctx,
					accessapi.Bearer{ID: p.ActorID, Expires: rec.expiry, WorkerSerial: rec.workerSerial},
				)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ended is err as accessapi.Recheck reports a credential that no longer
// authenticates.
func ended(err error) error {
	if errors.Is(err, authn.ErrUnauthenticated) {
		return accessapi.ErrCredentialEnded
	}
	return err
}

// basic authenticates the state backend's HTTP Basic credentials sent
// from addr. A password under StateAPIUser holding a colon is an API key,
// since no token holds one.
func (a Authenticator) basic(r *http.Request, addr string) (kernel.Principal, token.Claims, error) {
	user, raw, ok := r.BasicAuth()
	switch {
	case !ok || raw == "":
	case user == StateUser:
		return a.runner(r.Context(), raw)
	case user == StateAPIUser:
		if id, secret, key := strings.Cut(raw, ":"); key {
			return a.apiKey(r.Context(), id, secret, addr)
		}
		return a.token(r.Context(), raw, authn.ReachAccount)
	}
	return kernel.Principal{}, token.Claims{}, authn.ErrUnauthenticated
}

// registryCredential is the principal the registry protocol's bearer
// sent from addr acts as: a token the API admits, or else an API key in
// the registry's token form. Anything else is authn.ErrUnauthenticated.
func (a Authenticator) registryCredential(r *http.Request, addr string) (kernel.Principal, error) {
	raw, ok := bearer(r)
	if !ok {
		return kernel.Principal{}, authn.ErrUnauthenticated
	}
	p, _, err := a.token(r.Context(), raw, authn.ReachAccount)
	if !errors.Is(err, authn.ErrUnauthenticated) {
		return p, err
	}
	if id, secret, key := registryKey(raw); key {
		p, _, err := a.apiKey(r.Context(), id, secret, addr)
		return p, err
	}
	return kernel.Principal{}, authn.ErrUnauthenticated
}

// registryKey reads raw as the registry's API key token form, the
// unpadded base64 of RegistryKeyUser:<id>:<secret>.
func registryKey(raw string) (id, secret string, ok bool) {
	decoded, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil {
		return "", "", false
	}
	user, rest, ok := strings.Cut(string(decoded), ":")
	if !ok || user != RegistryKeyUser {
		return "", "", false
	}
	id, secret, ok = strings.Cut(rest, ":")
	return id, secret, ok && id != "" && secret != ""
}

// reaches is the sessions each access admits.
var reaches = map[accessapi.Access]authn.Reach{
	accessapi.Account:                 authn.ReachAccount,
	accessapi.Organization:            authn.ReachOrganization,
	accessapi.OrganizationAdmin:       authn.ReachOrganizationAdmin,
	accessapi.OrganizationAdminPerson: authn.ReachOrganizationAdminPerson,
}

// cookie is the browser session's cookie value when the request may use
// it: always on a safe method, and on a write only with the public URL's
// Origin.
func (a Authenticator) cookie(r *http.Request) (string, bool) {
	if a.browser == nil {
		return "", false
	}
	c, err := r.Cookie(session.CookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return c.Value, true
	}
	return c.Value, a.origin != "" && r.Header.Get("Origin") == a.origin
}

// bearer is the token of an Authorization: Bearer header, whose scheme is
// case-insensitive (RFC 9110).
func bearer(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	return token, ok && strings.EqualFold(scheme, "Bearer") && token != ""
}

// unauthenticated answers 401 with the challenge RFC 6750 asks for, or
// on the state backend the Basic challenge of RFC 7617, which Terraform's
// and OpenTofu's http backend answer.
func (a Authenticator) unauthenticated(w http.ResponseWriter) {
	challenge := "Bearer"
	if a.state {
		challenge = `Basic realm="` + StateRealm + `"`
	}
	w.Header().Set("WWW-Authenticate", challenge)
	problem.Write(w, problem.Unauthenticated.New(refused))
}
