package cloud

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// attachedAPI models the deletes of a server whose context is attached to
// a stack: it refuses the context's while the stack exists, as the
// product does, and records each delete it accepts or refuses, in order.
type attachedAPI struct {
	mu      sync.Mutex
	stacks  []string
	deletes []string
	// busy is how many times an integration's delete is answered 503.
	busy int
}

func (a *attachedAPI) router() http.Handler {
	r := chi.NewRouter()
	r.Delete("/api/v1/{collection}/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		c, id := chi.URLParam(r, "collection"), chi.URLParam(r, "id")
		a.deletes = append(a.deletes, c+"/"+id)
		switch {
		case c == "azure-integrations" && a.busy > 0:
			a.busy--
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":503,"detail":"Microsoft Graph failed: 403 Authorization_RequestDenied; retry later."}`))
		case c == "contexts" && len(a.stacks) > 0:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status":422,"detail":"context still has attachments"}`))
		case c == "stacks":
			a.stacks = slices.DeleteFunc(a.stacks, func(s string) bool { return s == id })
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	return r
}

func TestUnitAHeldIntegrationsUnavailableDeleteIsSentAgain(t *testing.T) {
	const integration = "azure-integrations/entra"
	for busy, want := range map[int]struct {
		sent int
		ok   bool
	}{2: {3, true}, 100: {releaseTries, false}} {
		api := &attachedAPI{busy: busy}
		srv := httptest.NewServer(api.router())
		t.Cleanup(srv.Close)
		w := harness.StepWorld(t, harness.Process, &deployment.Manifest{})
		w.Servers = append(w.Servers, &harness.Server{URL: srv.URL})
		w.Tokens[relyingPartyToken] = "token"
		r := &relyingPartySteps{w: w, held: &heldStack{
			slug: "fed-azure-worker-ungranted", context: "context", integrations: []string{"/api/v1/" + integration},
			release: func() {}, retryEvery: time.Millisecond,
		}}
		err := r.releaseStack(t.Context())
		sent := len(slices.DeleteFunc(slices.Clone(api.deletes), func(d string) bool { return d != integration }))
		if sent != want.sent || (err == nil) != want.ok || api.deletes[len(api.deletes)-1] != "contexts/context" {
			t.Errorf("after %d refusals: deleted %v, %v", busy, api.deletes, err)
		}
	}
}

func TestUnitAHeldStackIsDeletedBeforeTheContextAttachedToIt(t *testing.T) {
	api := &attachedAPI{stacks: []string{"fed-aws-server"}}
	srv := httptest.NewServer(api.router())
	t.Cleanup(srv.Close)
	w := harness.StepWorld(t, harness.Process, &deployment.Manifest{})
	end, err := harness.BeginStepWorld(t.Context(), t, w)
	if err != nil {
		t.Fatal(err)
	}
	w.Servers = append(w.Servers, &harness.Server{URL: srv.URL})
	w.Tokens[relyingPartyToken] = "token"
	released := false
	r := &relyingPartySteps{w: w, held: &heldStack{
		slug: "fed-aws-server", context: "acc-0-fed-aws-server",
		integrations: []string{"/api/v1/aws-integrations/role"},
		release:      func() { released = true },
	}}
	if err := r.releaseStack(t.Context()); err != nil {
		t.Fatalf("releasing a stack whose context is attached to it: %v", err)
	}
	if want := []string{"stacks/fed-aws-server", "aws-integrations/role", "contexts/acc-0-fed-aws-server"}; !slices.Equal(api.deletes, want) {
		t.Errorf("deleted %v; want %v", api.deletes, want)
	}
	if released || r.held != nil {
		t.Errorf("before the target's cleanup the slug is released: %t, the stack still held: %v", released, r.held)
	}
	if err := end(t.Context()); err != nil || !released {
		t.Errorf("after the target's cleanup the slug is released: %t, %v", released, err)
	}
}

// sharedAPI models the public API two scenarios of a deployed target
// share: the token exchange, the top space, and stacks a scenario creates
// by name and deletes by that name, whichever scenario created them.
type sharedAPI struct {
	mu      sync.Mutex
	stacks  []string
	deletes int
}

func (a *sharedAPI) router() http.Handler {
	r := chi.NewRouter()
	r.Post("/api/v1/auth/token", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jwt":"token"}`))
	})
	r.Get("/api/v1/spaces", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"top"}]}`))
	})
	r.Post("/api/v1/stacks", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.stacks = append(a.stacks, body.Name)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": body.Name})
	})
	r.Get("/api/v1/stacks/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if !slices.Contains(a.stacks, chi.URLParam(r, "id")) {
			http.Error(w, `{"status":404}`, http.StatusNotFound)
		}
	})
	r.Delete("/api/v1/stacks/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if !slices.Contains(a.stacks, chi.URLParam(r, "id")) {
			http.Error(w, `{"status":404}`, http.StatusNotFound)
			return
		}
		a.deletes++
		a.stacks = slices.DeleteFunc(a.stacks, func(s string) bool { return s == chi.URLParam(r, "id") })
		w.WriteHeader(http.StatusNoContent)
	})
	return r
}

// sharedScenario is a scenario's relying-party steps on the deployed
// target d, begun as a suite begins it, and the function that ends it.
func sharedScenario(t *testing.T, d *harness.Deployed) (*relyingPartySteps, func(context.Context) error) {
	t.Helper()
	w := harness.StepWorld(t, d, &deployment.Manifest{})
	end, err := harness.BeginStepWorld(t.Context(), t, w)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.StartServer(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	w.Tokens[relyingPartyToken] = w.APITokens[0]
	return &relyingPartySteps{w: w}, end
}

// A deployed target deletes what a scenario created by its path, and a
// relying party's stack has the same path in every scenario, so the slug
// stays held until the target's deletes have ended.
func TestUnitAScenarioEndNeverDeletesTheStackOfTheNextHolderOfItsSlug(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a deployed target's key files need an owner-only mode")
	}
	api := &sharedAPI{}
	srv := httptest.NewTLSServer(api.router())
	t.Cleanup(srv.Close)
	key := filepath.Join(t.TempDir(), "accountAdmin.json")
	if err := os.WriteFile(key, []byte(`{"id":"key","secret":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	d, err := harness.NewDeployed(t, srv.URL, ca, map[string]string{"accountAdmin": key})
	if err != nil {
		t.Fatal(err)
	}
	const slug = "fed-shared-slug"
	stack := map[string]string{"name": slug}

	first, endFirst := sharedScenario(t, d)
	if err := first.holdStack(t.Context(), slug); err != nil {
		t.Fatal(err)
	}
	if err := first.created(t.Context(), "/api/v1/stacks", stack, "the stack"); err != nil {
		t.Fatal(err)
	}
	second, endSecond := sharedScenario(t, d)
	held := make(chan error, 1)
	go func() {
		err := second.holdStack(t.Context(), slug)
		if err == nil {
			err = second.created(t.Context(), "/api/v1/stacks", stack, "the stack")
		}
		held <- err
	}()

	if err := first.releaseStack(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The second scenario takes the slug here only if the first one's
	// release let it go before its target cleanup.
	early := false
	select {
	case err := <-held:
		early = true
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(200 * time.Millisecond):
	}
	if err := endFirst(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !early {
		if err := <-held; err != nil {
			t.Fatal(err)
		}
	}
	api.mu.Lock()
	stacks, deletes := slices.Clone(api.stacks), api.deletes
	api.mu.Unlock()
	if !slices.Equal(stacks, []string{slug}) || deletes != 1 || early {
		t.Errorf("after the first scenario's end the server holds %v after %d deletes (slug taken early: %t); want the second scenario's stack after 1",
			stacks, deletes, early)
	}
	if err := errors.Join(second.releaseStack(t.Context()), endSecond(t.Context())); err != nil {
		t.Fatal(err)
	}
	if len(api.stacks) != 0 {
		t.Errorf("the second scenario left %v", api.stacks)
	}
}
