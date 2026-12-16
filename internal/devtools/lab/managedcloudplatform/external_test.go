package managedcloudplatform

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// githubAPI stands in for GitHub's repository API: it answers each
// repository in present, 404 for any other, and 403 without the admin
// token.
func githubAPI(t *testing.T, token string, present ...string) string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/repos/{organization}/{name}", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		id := chi.URLParam(req, "organization") + "/" + chi.URLParam(req, "name")
		for _, p := range present {
			if p == id {
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s.URL
}

func TestUnitGitHubRepositoryReadsPresenceByID(t *testing.T) {
	const token = "admin-token"
	api := githubAPI(t, token, labOrganization+"/present")
	env := func(name string) string {
		if name == github.EnvAdminToken {
			return token
		}
		return ""
	}
	g := githubRepository{getenv: env, client: http.DefaultClient, api: api}
	if g.Kind() != KindGitHubRepository {
		t.Errorf("Kind = %q", g.Kind())
	}
	for id, want := range map[string]bool{labOrganization + "/present": true, labOrganization + "/absent": false} {
		if got, err := g.Present(t.Context(), id); err != nil || got != want {
			t.Errorf("Present(%q) = %t, %v; want %t", id, got, err, want)
		}
	}
	for _, id := range []string{"no-slash", "/name", labOrganization + "/", labOrganization + "/a/b"} {
		if _, err := g.Present(t.Context(), id); !errors.Is(err, ErrExternal) {
			t.Errorf("Present(%q) = %v, want ErrExternal", id, err)
		}
	}
	wrong := githubRepository{getenv: func(string) string { return "another" }, client: http.DefaultClient, api: api}
	if found, err := wrong.Present(t.Context(), labOrganization+"/present"); !errors.Is(err, ErrExternal) || found || !strings.Contains(err.Error(), "403") {
		t.Errorf("a refused token: %t, %v", found, err)
	}
}

// Without the admin token the reader answers nothing, naming the
// variable, and a cleanup with the default reader records the run's
// source repository as unknown, naming the organization's variable.
func TestUnitGitHubRepositoryIsUnknownWithoutItsVariables(t *testing.T) {
	g := githubRepository{getenv: func(string) string { return "" }, client: http.DefaultClient}
	if _, err := g.Present(t.Context(), labOrganization+"/repository"); !errors.Is(err, ErrExternal) || !strings.Contains(err.Error(), github.EnvAdminToken) {
		t.Errorf("Present without a token = %v", err)
	}
	p := &Platform{Getenv: func(string) string { return "" }}
	readers := p.externals()
	if len(readers) != 1 || readers[0].Kind() != KindGitHubRepository {
		t.Fatalf("the default readers %v", readers)
	}

	r := newTeardownRun(t)
	r.platform.Externals = nil
	r.platform.Getenv = func(string) string { return "" }
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup, ErrExternal)
	want := journal.External{Kind: KindGitHubRepository, ID: journal.SourcesRepository(r.owner), Outcome: Unknown, Error: github.EnvOrganization + " is not set"}
	if len(c.Externals) != 1 || c.Externals[0] != want {
		t.Errorf("the externals %+v, want %+v", c.Externals, want)
	}
}
