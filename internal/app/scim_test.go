package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// bearerSCIM admits any bearer token as a SCIM client on a SCIM route.
type bearerSCIM struct{}

func (bearerSCIM) Middleware(access func(*http.Request) accessapi.Access) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if access(r) != accessapi.SCIM || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r.WithContext(kernel.WithPrincipal(r.Context(),
				kernel.Principal{Kind: kernel.PrincipalSCIM, ActorID: kernel.NewULID()})))
		})
	}
}

func TestUnitSCIMRoutes(t *testing.T) {
	c := config.Defaults().Server
	ops := apiOperations()
	for _, p := range accessapi.SCIMPatterns {
		for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			op, ok := ops[m+" "+p]
			if !ok || op.access() != accessapi.SCIM || op.Media != "" || op.Body != nil || op.Required != nil {
				t.Errorf("%s %s: %+v", m, p, op)
			}
		}
	}
	send := func(h http.Handler, method, path, body, ct, key string, bearer bool) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.1:1"
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if bearer {
			req.Header.Set("Authorization", "Bearer t")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// A SCIM body passes the shared controls to the service provider, which
	// checks its media itself, and a repeated Idempotency-Key replays
	// nothing, as identity providers send none.
	runs := 0
	r := Guarded(discard(), c, ops, memory(c), byPrefix{api: byAddress{}, scim: bearerSCIM{}}, nil, nil)
	for _, p := range accessapi.SCIMPatterns {
		r.Handle(p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, _ := kernel.PrincipalFrom(r.Context()); p.Kind != kernel.PrincipalSCIM {
				t.Errorf("principal %+v", p)
			}
			runs++
			w.WriteHeader(http.StatusCreated)
		}))
	}
	for i, body := range []string{`{"userName":"a"}`, `{"userName":"b"}`} {
		rec := send(r, http.MethodPost, accessapi.SCIMBaseURL+"/Users", body, "application/scim+json; charset=utf-8", "k", true)
		if rec.Code != http.StatusCreated || runs != i+1 {
			t.Fatalf("POST %d: %d, %d runs: %s", i, rec.Code, runs, rec.Body)
		}
	}
	if rec := send(r, http.MethodGet, accessapi.SCIMBaseURL, "", "", "", true); rec.Code != http.StatusCreated {
		t.Errorf("GET root: %d", rec.Code)
	}
	// Only the SCIM authenticator decides a SCIM route, so a credential
	// the API's admits is no SCIM credential.
	if rec := send(r, http.MethodGet, accessapi.SCIMBaseURL+"/Users", "", "", "", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("no SCIM token: %d", rec.Code)
	}

	// An API built without the access domain refuses every SCIM request,
	// and with the SCIM authenticator answers 501 as a SCIM error.
	wantProblem(t, send(API(discard(), c, memory(c), Domains{Auth: byAddress{}}, Platform{}, Blobs{}),
		http.MethodGet, accessapi.SCIMBaseURL+"/Users", "", "", "", true), http.StatusUnauthorized, "")
	rec := send(API(discard(), c, memory(c), Domains{SCIMAuth: bearerSCIM{}}, Platform{}, Blobs{}),
		http.MethodPost, accessapi.SCIMBaseURL+"/Groups", `{}`, "application/scim+json", "", true)
	if rec.Code != http.StatusNotImplemented || rec.Header().Get("Content-Type") != "application/scim+json" {
		t.Errorf("no access domain: %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
}
