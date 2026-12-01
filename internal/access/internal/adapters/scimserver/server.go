package scimserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/elimity-com/scim"
	scimerrors "github.com/elimity-com/scim/errors"
	"github.com/elimity-com/scim/optional"
	"github.com/elimity-com/scim/schema"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	core "github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// MaxResults is the most resources one page answers; a larger count is
// read as it.
const MaxResults = 100

// The body media a SCIM request may declare: SCIM's own and JSON, which
// some clients send.
//
// ref: RFC 7644 § 3.1
const (
	MediaSCIM = "application/scim+json"
	MediaJSON = "application/json"
)

// Provisioner is what the server serves: core.Provisioner.
type Provisioner interface {
	Scope(ctx context.Context, p kernel.Principal) (core.Scope, error)
	CreateUser(ctx context.Context, sc core.Scope, attrs map[string]any) (core.User, error)
	User(ctx context.Context, sc core.Scope, id string) (core.User, error)
	Users(ctx context.Context, sc core.Scope, f *core.Filter, start, count int) ([]core.User, int, error)
	ReplaceUser(ctx context.Context, sc core.Scope, id string, attrs map[string]any) (core.User, error)
	PatchUser(ctx context.Context, sc core.Scope, id string, ops []core.Operation) (core.User, error)
	DeleteUser(ctx context.Context, sc core.Scope, id string) error
	CreateGroup(ctx context.Context, sc core.Scope, attrs map[string]any) (core.Group, error)
	Group(ctx context.Context, sc core.Scope, id string) (core.Group, error)
	Groups(ctx context.Context, sc core.Scope, f *core.Filter, start, count int) ([]core.Group, int, error)
	ReplaceGroup(ctx context.Context, sc core.Scope, id string, attrs map[string]any) (core.Group, error)
	PatchGroup(ctx context.Context, sc core.Scope, id string, ops []core.Operation) (core.Group, error)
	DeleteGroup(ctx context.Context, sc core.Scope, id string) error
}

var _ Provisioner = (*core.Provisioner)(nil)

// scopeKey carries the request's core.Scope.
type scopeKey struct{}

func scopeOf(r *http.Request) core.Scope {
	sc, _ := r.Context().Value(scopeKey{}).(core.Scope)
	return sc
}

// New is the SCIM service provider over p at core.BasePath, whose
// resources' locations sit under baseURL, core.Audience of the public
// URL. The library routes the paths below its own "/v2", so New strips
// what precedes it; a principal on the request's context, which
// Authenticator puts there, names the client.
func New(p Provisioner, baseURL string, log *slog.Logger) (http.Handler, error) {
	users := resourceType("User", "/Users", "User Account", schema.CoreUserSchema(), users{p: p, log: log})
	users.SchemaExtensions = []scim.SchemaExtension{{Schema: schema.ExtensionEnterpriseUser()}}
	groups := resourceType("Group", "/Groups", "Group", schema.CoreGroupSchema(), groups{p: p, log: log})
	types := []scim.ResourceType{users, groups}
	srv, err := scim.NewServer(&scim.ServerArgs{
		ServiceProviderConfig: &scim.ServiceProviderConfig{
			DocumentationURI: optional.String{},
			AuthenticationSchemes: []scim.AuthenticationScheme{{
				Type:        scim.AuthenticationTypeOauthBearerToken,
				Name:        "OAuth Bearer Token",
				Description: "A bearer token from the client credentials grant at /oauth/token.",
				SpecURI:     optional.NewString("https://www.rfc-editor.org/info/rfc6750"),
				Primary:     true,
			}},
			MaxResults:       MaxResults,
			SupportFiltering: true,
			SupportPatch:     true,
		},
		ResourceTypes: types,
	}, scim.WithBaseURL(baseURL), scim.WithRootQueryHandler(root{p: p, log: log, types: types, baseURL: baseURL}))
	if err != nil {
		return nil, err //nolint:wrapcheck // the arguments are constant
	}
	return http.StripPrefix(strings.TrimSuffix(core.BasePath, "/v2"), guard(p, log, projected(configured(srv)))), nil
}

// configured serves next, refusing any method but GET at the discovery
// endpoints, which are read-only, with 405 as a SCIM error, and
// answering GET /ServiceProviderConfig without the documentationUri
// members the library writes as "" when they are unset. RFC 7643 § 5
// makes each an optional URI, and "" is no URI, so a client that
// validates the configuration refuses it and with it the server.
//
// ref: RFC 7643 § 5; RFC 7644 § 4
func configured(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discovery := r.URL.Path == "/v2/ServiceProviderConfig" ||
			under(r.URL.Path, "/v2/Schemas") || under(r.URL.Path, "/v2/ResourceTypes")
		if discovery && r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			Write(w, scimerrors.ScimError{
				Status: http.StatusMethodNotAllowed, Detail: "The discovery endpoints are read with GET alone.",
			})
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v2/ServiceProviderConfig" {
			next.ServeHTTP(w, r)
			return
		}
		rec := &buffered{header: w.Header(), code: http.StatusOK}
		next.ServeHTTP(rec, r)
		body := rec.body.Bytes()
		var config map[string]any
		if json.Unmarshal(body, &config) == nil {
			withoutEmptyURI(config)
			schemes, _ := config["authenticationSchemes"].([]any)
			for _, s := range schemes {
				if scheme, ok := s.(map[string]any); ok {
					withoutEmptyURI(scheme)
				}
			}
			body, _ = json.Marshal(config) //nolint:errchkjson // decoded JSON always marshals
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.code)
		_, _ = w.Write(body)
	})
}

// under reports whether path is base or below it.
func under(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+"/")
}

// withoutEmptyURI removes m's documentationUri when it is "".
func withoutEmptyURI(m map[string]any) {
	if m["documentationUri"] == "" {
		delete(m, "documentationUri")
	}
}

// buffered keeps an answer's status and body for configured to rewrite;
// its headers are the real writer's.
type buffered struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (b *buffered) Header() http.Header         { return b.header }
func (b *buffered) WriteHeader(code int)        { b.code = code }
func (b *buffered) Write(p []byte) (int, error) { return b.body.Write(p) } //nolint:wrapcheck // a bytes.Buffer never fails

func resourceType(name, endpoint, description string, s schema.Schema, h scim.ResourceHandler) scim.ResourceType {
	return scim.ResourceType{
		ID: optional.NewString(name), Name: name, Endpoint: endpoint,
		Description: optional.NewString(description), Schema: s, Handler: h,
	}
}

// guard resolves the request's client to its scope, refusing a principal
// that is none with 401 and an organization whose tier lacks SCIM with
// 403, checks a body's media, refusing any but MediaSCIM and MediaJSON
// with 415, and reads the identity providers' dialects as standard SCIM
// (core.Normalise) before next sees the body. Each refusal is a SCIM
// error.
func guard(p Provisioner, log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, _ := kernel.PrincipalFrom(r.Context())
		sc, err := p.Scope(r.Context(), principal)
		switch {
		case errors.Is(err, core.ErrUnauthenticated):
			Unauthenticated(w)
			return
		case errors.Is(err, core.ErrForbidden):
			Write(w, scimerrors.ScimError{
				Status: http.StatusForbidden,
				Detail: "The organization's tier does not include SCIM provisioning.",
			})
			return
		case err != nil:
			log.ErrorContext(r.Context(), "resolve a SCIM client", "error", err)
			Write(w, scimerrors.ScimErrorInternal)
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			if !acceptsMedia(r.Header.Get("Content-Type")) {
				Write(w, scimerrors.ScimError{
					Status: http.StatusUnsupportedMediaType,
					Detail: "The body must be " + MediaSCIM + " or " + MediaJSON + ".",
				})
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				Write(w, tooLarge(err))
				return
			}
			body = core.Normalise(body)
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), scopeKey{}, sc)))
	})
}

// tooLarge is the SCIM error of a body that could not be read: 413 when
// it ran past the server's bound, 400 otherwise.
func tooLarge(err error) scimerrors.ScimError {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return scimerrors.ScimError{Status: http.StatusRequestEntityTooLarge, Detail: "The body is too large."}
	}
	return scimerrors.ScimErrorInvalidSyntax
}

// acceptsMedia reports whether a body declaring contentType is SCIM's or
// JSON; one that declares none is read as SCIM's.
func acceptsMedia(contentType string) bool {
	if contentType == "" {
		return true
	}
	typ, _, err := mime.ParseMediaType(contentType)
	return err == nil && (typ == MediaSCIM || typ == MediaJSON)
}

// Unauthenticated answers 401 as a SCIM error, with the bearer challenge
// of RFC 6750.
func Unauthenticated(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
	Write(w, scimerrors.ScimError{
		Status: http.StatusUnauthorized,
		Detail: "The request carries no valid SCIM client token.",
	})
}

// Write answers e as a SCIM error.
//
// ref: RFC 7644 § 3.12
func Write(w http.ResponseWriter, e scimerrors.ScimError) {
	raw, _ := json.Marshal(e) //nolint:errchkjson // a ScimError always marshals
	w.Header().Set("Content-Type", MediaSCIM)
	w.WriteHeader(e.Status)
	_, _ = w.Write(raw)
}

// scimError is err as the SCIM error the library answers.
func scimError(r *http.Request, log *slog.Logger, err error) error {
	detail := err.Error()
	switch {
	case errors.Is(err, port.ErrNotFound):
		return scimerrors.ScimError{Status: http.StatusNotFound, Detail: "The resource does not exist."}
	case errors.Is(err, core.ErrInvalidFilter):
		e := scimerrors.ScimErrorInvalidFilter
		e.Detail = detail
		return e
	case errors.Is(err, core.ErrUniqueness):
		e := scimerrors.ScimErrorUniqueness
		e.Detail = detail
		return e
	case errors.Is(err, core.ErrMutability):
		e := scimerrors.ScimErrorMutability
		e.Detail = detail
		return e
	case errors.Is(err, core.ErrInvalidValue):
		e := scimerrors.ScimErrorInvalidValue
		e.Detail = detail
		return e
	case errors.Is(err, core.ErrConflict):
		return scimerrors.ScimError{
			Status: http.StatusConflict, Detail: "The resource kept changing; retry the request.",
		}
	}
	log.ErrorContext(r.Context(), "serve a SCIM request", "error", err)
	return scimerrors.ScimErrorInternal
}

// lowered is s in lower case, for comparing attribute names, which SCIM
// compares ignoring case.
func lowered(s string) string { return strings.ToLower(s) }
