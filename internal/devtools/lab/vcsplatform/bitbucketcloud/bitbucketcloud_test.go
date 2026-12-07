package bitbucketcloud_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/vcsplatformtest"
)

// pageSize is the fake's page, smaller than any listing the contract
// makes, so a sweep must follow next.
const pageSize = 7

// fake is Bitbucket Cloud's REST API for the lab workspace.
type fake struct {
	vcsplatformtest.Store
	router chi.Router
	// next overrides the next page's URL.
	next string
}

func newFake() *fake {
	f := &fake{router: chi.NewRouter()}
	f.router.Get("/repositories/lab", func(w http.ResponseWriter, r *http.Request) {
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
		for _, n := range vcsplatformtest.Page(names, page, pageSize) {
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
	f.router.Get("/repositories/lab/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if !f.Has(chi.URLParam(r, "slug")) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	f.router.Delete("/repositories/lab/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if !f.Delete(chi.URLParam(r, "slug")) {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if user, password, ok := r.BasicAuth(); !ok || user != "lab@infraweave.invalid" || password != "api-token" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.router.ServeHTTP(w, r)
}

func env() map[string]string {
	return map[string]string{
		bitbucketcloud.EnvWorkspace: "lab", bitbucketcloud.EnvProjectKey: "LAB",
		bitbucketcloud.EnvEmail: "lab@infraweave.invalid", bitbucketcloud.EnvAPIToken: "api-token",
	}
}

func TestUnitBitbucketCloudPassesTheProviderContract(t *testing.T) {
	vcsplatformtest.Run(t, vcsplatformtest.Contract{
		New: func(api string) vcsplatform.Provider { return bitbucketcloud.Provider{API: api} },
		API: func() vcsplatformtest.API { return newFake() },
		Env: func(string) map[string]string { return env() },
	})
}

func TestUnitBitbucketCloudSendsItsCredentialsToItsAPIAlone(t *testing.T) {
	f := newFake()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	for i := range 2 * pageSize {
		f.Create(vcsplatform.RepositoryPrefix + strconv.FormatInt(time.Now().Add(-48*time.Hour).Unix(), 10) + "-" + strconv.Itoa(i))
	}
	f.next = "https://elsewhere.example.test/repositories/lab?page=2"
	e := env()
	h := vcsplatform.Host{Getenv: func(k string) string { return e[k] }, Client: server.Client(), Now: time.Now}
	if _, err := (bitbucketcloud.Provider{API: server.URL}).Sweep(t.Context(), h); !errors.Is(err, vcsplatform.ErrAPI) {
		t.Errorf("a next page on another host = %v", err)
	}
}

func TestUnitBitbucketCloudTestsSignInWithTheAPIToken(t *testing.T) {
	e := env()
	h := vcsplatform.Host{Getenv: func(k string) string { return e[k] }}
	got, err := bitbucketcloud.Provider{}.TestEnv(h, map[string]string{"namespace": "lab", "repository": "a", "other": "b"})
	if err != nil || got[vcsplatform.EnvTestUser] != "lab@infraweave.invalid" || got[vcsplatform.EnvTestToken] != "api-token" {
		t.Errorf("TestEnv = %v, %v", got, err)
	}
	if err := (bitbucketcloud.Provider{}).Check(t.Context(), h); err != nil {
		t.Error(err)
	}
}
