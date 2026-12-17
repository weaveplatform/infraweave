package bitbucketcloud_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
)

// pageSize is the fake's page, smaller than any listing the contract
// makes, so a sweep must follow next.
const pageSize = 7

// fake is Bitbucket Cloud's REST API for the test workspace.
type fake struct {
	hostedvcsproviderstest.Store
	router chi.Router
	// next overrides the next page's URL.
	next string
	// unseen has a GET and a DELETE of a repository answer 404 while the
	// workspace keeps it, as Bitbucket Cloud can for one it has just made.
	unseen bool
}

func newFake() *fake {
	f := &fake{router: chi.NewRouter()}
	f.router.Get("/repositories/tests", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("q"), `name ~ "infraweave-lab-"`) {
			http.Error(w, "unfiltered", http.StatusBadRequest)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page == 0 {
			page = 1
		}
		var names []string
		for _, n := range f.Repositories() {
			if strings.Contains(n, "infraweave-lab-") {
				names = append(names, n)
			}
		}
		out := map[string]any{"values": []map[string]string{}}
		var values []map[string]string
		for _, n := range hostedvcsproviderstest.Page(names, page, pageSize) {
			values = append(values, map[string]string{"slug": n})
		}
		if values != nil {
			out["values"] = values
		}
		if page*pageSize < len(names) {
			q := r.URL.Query()
			q.Set("page", strconv.Itoa(page+1))
			out["next"] = "http://" + r.Host + r.URL.Path + "?" + q.Encode()
			if f.next != "" {
				out["next"] = f.next
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	f.router.Get("/repositories/tests/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if f.unseen || !f.Has(chi.URLParam(r, "slug")) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	f.router.Delete("/repositories/tests/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if f.unseen || !f.Delete(chi.URLParam(r, "slug")) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if user, password, ok := r.BasicAuth(); !ok || user != "tests@infraweave.invalid" || password != "api-token" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.router.ServeHTTP(w, r)
}

func env() map[string]string {
	return map[string]string{
		bitbucketcloud.EnvWorkspace: "tests", bitbucketcloud.EnvProjectKey: "TESTS",
		bitbucketcloud.EnvEmail: "tests@infraweave.invalid", bitbucketcloud.EnvAPIToken: "api-token",
	}
}

func TestUnitBitbucketCloudPassesTheProviderContract(t *testing.T) {
	hostedvcsproviderstest.Run(t, hostedvcsproviderstest.Contract{
		New: func(api string) hostedvcsproviders.Provider { return bitbucketcloud.Provider{API: api} },
		API: func() hostedvcsproviderstest.API { return newFake() },
		Env: func(string) map[string]string { return env() },
	})
}

func TestUnitBitbucketCloudSendsItsCredentialsToItsAPIAlone(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	for i := range 2 * pageSize {
		f.Create(hostedvcsproviders.RepositoryPrefix + strconv.FormatInt(time.Now().Add(-48*time.Hour).Unix(), 10) + "-" + strconv.Itoa(i))
	}
	f.next = "https://elsewhere.example.test/repositories/tests?page=2"
	e := env()
	h := hostedvcsproviders.Host{Getenv: func(k string) string { return e[k] }, Client: server.Client(), Now: time.Now}
	if _, err := (bitbucketcloud.Provider{API: server.URL}).Sweep(t.Context(), h); !errors.Is(err, hostedvcsproviders.ErrAPI) {
		t.Errorf("a next page on another host = %v", err)
	}
}

func TestUnitBitbucketCloudTestsSignInWithTheAPIToken(t *testing.T) {
	e := env()
	h := hostedvcsproviders.Host{Getenv: func(k string) string { return e[k] }}
	got, err := bitbucketcloud.Provider{}.TestEnv(h, map[string]string{"namespace": "tests", "repository": "a", "other": "b"})
	if err != nil || got[hostedvcsproviders.EnvTestUser] != "tests@infraweave.invalid" || got[hostedvcsproviders.EnvTestToken] != "api-token" {
		t.Errorf("TestEnv = %v, %v", got, err)
	}
	if err := (bitbucketcloud.Provider{}).Check(t.Context(), h); err != nil {
		t.Error(err)
	}
}

func host(t *testing.T, client *http.Client) hostedvcsproviders.Host {
	t.Helper()
	e := env()
	return hostedvcsproviders.Host{
		Getenv: func(k string) string { return e[k] }, Client: client, Now: time.Now,
		Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}
}

// A failed apply can leave the run's other repository in the workspace
// and out of the state, so the destroy never deletes it: the readback
// finds it, deletes it and reports it, which fails the cleanup.
func TestUnitBitbucketCloudsReadbackDeletesARepositoryTheDestroyLeft(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	names := hostedvcsproviders.Names("1796680223-47926352505")
	f.Create(names[1])
	got, err := bitbucketcloud.Provider{API: server.URL}.Remaining(t.Context(), host(t, server.Client()), hostedvcsproviders.Readback{Repositories: names})
	if err != nil || got.Absent() || !slices.Equal(got.Repositories, names[1:]) || f.Has(names[1]) {
		t.Errorf("a repository the destroy left = %+v, %v; the workspace still has it: %v", got, err, f.Has(names[1]))
	}
}

// Bitbucket Cloud can answer 404 to a GET and a DELETE of a repository it
// holds. The readback counts one the workspace still lists, deletes it,
// and fails while the listing still names it.
func TestUnitBitbucketCloudsReadbackFailsWhileTheWorkspaceListsARepositoryItDeleted(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	names := hostedvcsproviders.Names("1796680223-47926352505")
	f.Create(names[1])
	f.unseen = true
	got, err := bitbucketcloud.Provider{API: server.URL}.Remaining(t.Context(), host(t, server.Client()), hostedvcsproviders.Readback{Repositories: names})
	if !errors.Is(err, hostedvcsproviders.ErrAPI) || !strings.Contains(err.Error(), names[1]+" still answers after the readback deleted it") ||
		!slices.Equal(got.Repositories, names[1:]) || !f.Has(names[1]) {
		t.Errorf("a repository the workspace keeps after its delete = %+v, %v", got, err)
	}
}

func TestUnitBitbucketCloudAdoptsTheRepositoriesTheStateLacks(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	p := bitbucketcloud.Provider{API: server.URL}
	h := host(t, server.Client())
	names := hostedvcsproviders.Names("1-run")
	if got, err := p.Adopt(t.Context(), h, "1-run", nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("a first apply adopts %v, %v", got, err)
	}
	f.Create(names[0])
	f.Create(names[1])
	got, err := p.Adopt(t.Context(), h, "1-run", []string{"terraform_data.owner", `bitbucket_repository.lab["lab"]`})
	if err != nil || !slices.Equal(got, []string{"other"}) {
		t.Errorf("a repository the state lost = %v, %v", got, err)
	}
	h.Getenv = func(string) string { return "" }
	if _, err := p.Adopt(t.Context(), h, "1-run", nil); !errors.Is(err, hostedvcsproviders.ErrAPI) {
		t.Errorf("an Adopt the API refuses = %v", err)
	}
}

// Bitbucket Cloud can answer 404 to the GET of a repository the workspace
// lists, so Adopt returns the key of one the GET misses and the listing
// names.
func TestUnitBitbucketCloudAdoptsARepositoryTheGetMissesAndTheListingNames(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	names := hostedvcsproviders.Names("1-run")
	f.Create(names[1])
	f.unseen = true
	got, err := bitbucketcloud.Provider{API: server.URL}.Adopt(t.Context(), host(t, server.Client()), "1-run", nil)
	if err != nil || !slices.Equal(got, []string{"other"}) {
		t.Errorf("a repository the GET misses and the listing names = %v, %v", got, err)
	}
}
