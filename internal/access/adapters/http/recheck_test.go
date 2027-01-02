package accesshttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// TestUnitRecheckOfAnAdmittedRequest checks that a request with a token and
// one with a browser's cookie can be checked again while they are answered:
// first as admitted, then without the right to the stack, then without the
// stack, with a failing store, and last with the credential revoked.
func TestUnitRecheckOfAnAdmittedRequest(t *testing.T) {
	for _, name := range []string{"Authorization", "Cookie"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ss, cookie := w.member(w.acct)
			actor, value := ss.ActorID, "__Host-infraweave_session="+cookie
			if name == "Authorization" {
				grant, err := w.auth.Exchange(t.Context(), w.key.String(), w.secret, "")
				if err != nil {
					t.Fatal(err)
				}
				actor, value = w.key, "Bearer "+grant.Token
			}
			space := kernel.NewULID()
			authz := grantsOf{on: map[kernel.ULID][]accessapi.Action{space: {accessapi.ActionSpaceRead}}}
			var lookup error
			subjects := NewSubjects()
			subjects.Register("stack", func(context.Context, kernel.AccountID, string) (kernel.ULID, error) { return space, lookup })
			checked := false
			handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				checked = true
				p, expires, err := accessapi.Recheck(r.Context())
				if err != nil || p.ActorID != actor || expires.IsZero() || expires.After(t0.Add(10*time.Hour)) {
					t.Errorf("as admitted: %+v until %s, %v", p, expires, err)
				}
				authz.on[space] = nil
				if _, _, err := accessapi.Recheck(r.Context()); !errors.Is(err, accessapi.ErrNotAllowed) {
					t.Errorf("without the right: %v", err)
				}
				lookup = accessapi.ErrNoSubject
				if _, _, err := accessapi.Recheck(r.Context()); !errors.Is(err, accessapi.ErrNotAllowed) {
					t.Errorf("without the stack: %v", err)
				}
				lookup = kernel.ErrUnavailable
				if _, _, err := accessapi.Recheck(r.Context()); !errors.Is(err, kernel.ErrUnavailable) {
					t.Errorf("with a failing store: %v", err)
				}
				for id, one := range w.st.sessions {
					one.RevokedAt = t0
					w.st.sessions[id] = one
					w.auth.Cache().Drop(id)
				}
				if _, _, err := accessapi.Recheck(r.Context()); !errors.Is(err, accessapi.ErrCredentialEnded) {
					t.Errorf("revoked: %v", err)
				}
			})
			required := func(*http.Request) (accessapi.Required, bool) {
				return accessapi.Required{
					Action: accessapi.ActionSpaceRead, Params: map[string]string{"stackId": "one"},
					Subject: accessapi.Subject{Kind: accessapi.SubjectPath, Param: "stackId", Entity: "stack"},
				}, true
			}
			account := func(*http.Request) accessapi.Access { return accessapi.Account }
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
			req.Header.Set(name, value)
			rec := httptest.NewRecorder()
			NewAuthenticator(w.auth, publicURL).Middleware(account)(NewRequire(authz, subjects).Middleware(required)(handler)).ServeHTTP(rec, req)
			if !checked {
				t.Fatalf("the request was refused: %d %s", rec.Code, rec.Body)
			}
		})
	}
}
