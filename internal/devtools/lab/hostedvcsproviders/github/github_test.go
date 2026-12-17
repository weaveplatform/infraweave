package github_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

const parked = "https://parked.example.test/hook"

// fake is GitHub's REST API for the test organization.
type fake struct {
	hostedvcsproviderstest.Store
	router chi.Router
}

func newFake() hostedvcsproviderstest.API {
	f := &fake{router: chi.NewRouter()}
	f.router.Get("/orgs/tests/repos", func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		names := hostedvcsproviderstest.Page(f.Repositories(), page, size)
		out := make([]map[string]string, 0, len(names))
		for _, name := range names {
			out = append(out, map[string]string{"name": name})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	f.router.Get("/repos/tests/{name}", func(w http.ResponseWriter, r *http.Request) {
		if !f.Has(chi.URLParam(r, "name")) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	f.router.Delete("/repos/tests/{name}", func(w http.ResponseWriter, r *http.Request) {
		if !f.Delete(chi.URLParam(r, "name")) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer admin-token" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.router.ServeHTTP(w, r)
}

// hooks is the App's hook configuration.
type hooks struct {
	mu      sync.Mutex
	config  githubapp.HookConfig
	patched []githubapp.HookConfig
	getErr  error
}

func (h *hooks) Identity() string { return "test-app" }

func (h *hooks) Get(context.Context) (githubapp.HookConfig, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.config, h.getErr
}

func (h *hooks) Patch(_ context.Context, c githubapp.HookConfig) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.config = c
	h.patched = append(h.patched, c)
	return nil
}

func appKey(t *testing.T) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	k, err := githubapp.DeriveAppKey("4242", []byte(encoded))
	if err != nil {
		t.Fatal(err)
	}
	return encoded, k.Readiness
}

func env(t *testing.T) map[string]string {
	t.Helper()
	key, ready := appKey(t)
	return map[string]string{
		github.EnvOrganization: "tests", github.EnvAdminToken: "admin-token",
		githubapp.EnvAppID: "4242", githubapp.EnvAppKey: key, githubapp.EnvReady: ready, githubapp.EnvParkedURL: parked,
	}
}

func parkedHooks() *hooks {
	return &hooks{config: githubapp.HookConfig{URL: parked, ContentType: "json", InsecureSSL: "0"}}
}

func provider(api string, h *hooks) github.Provider {
	return github.Provider{API: api, Hooks: func(string, []byte) (githubapp.AppHooks, error) { return h, nil }}
}

func TestUnitGitHubPassesTheProviderContract(t *testing.T) {
	e := env(t)
	hostedvcsproviderstest.Run(t, hostedvcsproviderstest.Contract{
		New: func(api string) hostedvcsproviders.Provider { return provider(api, parkedHooks()) },
		API: newFake,
		Env: func(string) map[string]string {
			out := map[string]string{}
			for k, v := range e {
				out[k] = v
			}
			return out
		},
	})
}

func host(e map[string]string) hostedvcsproviders.Host {
	return hostedvcsproviders.Host{Getenv: func(k string) string { return e[k] }}
}

func TestUnitGitHubRefusesAnAppHookThatIsNotParked(t *testing.T) {
	e := env(t)
	h := parkedHooks()
	h.config.URL = "https://left.trycloudflare.com/webhooks/1"
	err := provider("", h).Check(t.Context(), host(e))
	if !errors.Is(err, github.ErrHook) {
		t.Errorf("a leased hook = %v", err)
	}
	e[githubapp.EnvReady] = "stale"
	if err := provider("", parkedHooks()).Check(t.Context(), host(e)); !errors.Is(err, githubapp.ErrNotReady) {
		t.Errorf("a stale readiness = %v", err)
	}
}

var errClient = errors.New("no client")

func TestUnitGitHubNamesWhatItCannotReachOfTheApp(t *testing.T) {
	e := env(t)
	p := github.Provider{Hooks: func(string, []byte) (githubapp.AppHooks, error) { return nil, errClient }}
	if err := p.Check(t.Context(), host(e)); !errors.Is(err, errClient) {
		t.Errorf("Check = %v", err)
	}
	unreachable := parkedHooks()
	unreachable.getErr = errClient
	if err := provider("", unreachable).Check(t.Context(), host(e)); !errors.Is(err, errClient) {
		t.Errorf("a live hook that cannot be read = %v", err)
	}
	e[githubapp.EnvParkedURL] = "http://parked.example.test"
	if err := provider("", parkedHooks()).Check(t.Context(), host(e)); err == nil {
		t.Error("an http parked URL passed")
	}
}

func TestUnitGitHubRestoresTheAppHookFromTheRunsJournals(t *testing.T) {
	e := env(t)
	h := parkedHooks()
	dir := t.TempDir()
	if err := provider("", h).Restore(t.Context(), host(e), dir); err != nil || len(h.patched) != 0 {
		t.Errorf("no journal: %v, patched %v", err, h.patched)
	}
	if err := os.WriteFile(filepath.Join(dir, "app-hook-1.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := provider("", h).Restore(t.Context(), host(e), dir); err == nil {
		t.Error("a broken journal restored")
	}
	if got := (github.Provider{}).Section(host(e)); got.ParkedURL != parked || got.Ready != e[githubapp.EnvReady] {
		t.Errorf("section %+v", got)
	}
}

func TestUnitGitHubTestsSignInAsTheApp(t *testing.T) {
	e := env(t)
	got, err := github.Provider{}.TestEnv(host(e), map[string]string{"namespace": "tests", "repository": "a", "other": "b"})
	if err != nil || got[hostedvcsproviders.EnvTestUser] != "4242" || got[hostedvcsproviders.EnvTestToken] != e[githubapp.EnvAppKey] {
		t.Errorf("TestEnv = %v, %v", got, err)
	}
	if _, err := (github.Provider{}).TestEnv(host(e), map[string]string{}); !errors.Is(err, hostedvcsproviders.ErrOutputs) {
		t.Errorf("no outputs = %v", err)
	}
}

// A leased hook's error names both ways a person parks it: from the
// run's journals, and without them.
func TestUnitCheckNamesBothWaysToParkALeasedHook(t *testing.T) {
	h := parkedHooks()
	h.config.URL = "https://left.trycloudflare.com/webhooks/1"
	err := provider("", h).Check(t.Context(), host(env(t)))
	for _, want := range []string{
		"infraweave-lab app restore --journal-directory <the run's hook journals> parks it",
		"infraweave-lab app restore --parked, given that App's variables, parks it when the journals are gone",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Check = %v; want it to say %q", err, want)
		}
	}
	if err == nil || !strings.Contains(err.Error(), github.ParkInstruction) {
		t.Errorf("Check = %v; want github.ParkInstruction", err)
	}
}
