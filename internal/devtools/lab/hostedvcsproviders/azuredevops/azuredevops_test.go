package azuredevops_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/azuredevops"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
)

// fake is Azure DevOps' REST API for the test organization's project, whose
// deleted repositories wait in the recycle bin until they are purged.
type fake struct {
	hostedvcsproviderstest.Store
	router chi.Router
}

func id(name string) string { return "id-" + name }

func repositories(names []string) map[string]any {
	value := make([]map[string]string, 0, len(names))
	for _, n := range names {
		value = append(value, map[string]string{"id": id(n), "name": n})
	}
	return map[string]any{"value": value}
}

func byID(names []string, want string) string {
	for _, n := range names {
		if id(n) == want {
			return n
		}
	}
	return ""
}

func newFake() hostedvcsproviderstest.API {
	f := &fake{Store: hostedvcsproviderstest.Store{Bin: true}, router: chi.NewRouter()}
	f.router.Route("/tests/_apis/git", func(r chi.Router) {
		r.Get("/repositories", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(repositories(f.Repositories()))
		})
		r.Get("/repositories/{name}", func(w http.ResponseWriter, r *http.Request) {
			name := chi.URLParam(r, "name")
			if !f.Has(name) {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"id": id(name), "name": name})
		})
		r.Delete("/repositories/{id}", func(w http.ResponseWriter, r *http.Request) {
			if !f.Delete(byID(f.Repositories(), chi.URLParam(r, "id"))) {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		r.Get("/recycleBin/repositories", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(repositories(f.Binned()))
		})
		r.Delete("/recycleBin/repositories/{id}", func(w http.ResponseWriter, r *http.Request) {
			if !f.Purge(byID(f.Binned(), chi.URLParam(r, "id"))) {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	})
	f.router.Get("/_apis/hooks/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		value := []map[string]any{}
		for i, u := range f.HookList() {
			if u != "" {
				value = append(value, map[string]any{"id": strconv.Itoa(i), "consumerInputs": map[string]string{"url": u}})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": value})
	})
	f.router.Delete("/_apis/hooks/subscriptions/{id}", func(w http.ResponseWriter, r *http.Request) {
		i, _ := strconv.Atoi(chi.URLParam(r, "id"))
		if !f.Unhook(i) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, password, ok := r.BasicAuth(); !ok || password != "pat" || r.URL.Query().Get("api-version") != "7.1" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.router.ServeHTTP(w, r)
}

func (f *fake) Hook(url string)       { f.AddHook(url) }
func (f *fake) Hooked(url string) int { return f.HookCount(url) }

func env(api string) map[string]string {
	return map[string]string{azuredevops.EnvOrganizationURL: api + "/", azuredevops.EnvProject: "tests", azuredevops.EnvPAT: "pat"}
}

func TestUnitAzureDevOpsPassesTheProviderContract(t *testing.T) {
	hostedvcsproviderstest.Run(t, hostedvcsproviderstest.Contract{
		New: func(string) hostedvcsproviders.Provider { return azuredevops.Provider{} },
		API: newFake,
		Env: env,
	})
}

func TestUnitAzureDevOpsTestsSignInWithThePAT(t *testing.T) {
	e := env("https://dev.azure.com/tests")
	h := hostedvcsproviders.Host{Getenv: func(k string) string { return e[k] }}
	got, err := azuredevops.Provider{}.TestEnv(h, map[string]string{"namespace": "tests", "repository": "a", "other": "b"})
	if err != nil || got[hostedvcsproviders.EnvTestHost] != "https://dev.azure.com/tests/" || got[hostedvcsproviders.EnvTestToken] != "pat" {
		t.Errorf("TestEnv = %v, %v", got, err)
	}
	environment, _ := azuredevops.Provider{}.Environment(h)
	if environment["SEED_USER"] != "pat" || !strings.HasPrefix(environment["AZDO_ORG_SERVICE_URL"], "https://") {
		t.Errorf("environment %v", environment)
	}
	if err := (azuredevops.Provider{}).Check(t.Context(), h); err != nil {
		t.Error(err)
	}
}
