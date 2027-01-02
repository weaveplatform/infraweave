package app

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/github/githubfake"
)

// newGitRepositoriesWorld is a hold world whose vcs domain trusts a TLS
// server holding each of names as a public raw Git repository, with
// main.tf on main, and the repositories' clone URLs by name. A module
// create checks its branch against its repository, so a raw Git module
// names one of these.
func newGitRepositoriesWorld(t *testing.T, names ...string) (holdWorld, map[string]string) {
	t.Helper()
	// githubfake holds its repositories in memory and serves each one's
	// upload-pack; its own Git routes authenticate as an App, which a
	// public raw Git repository does not, so this router serves them.
	fake := githubfake.New()
	r := chi.NewRouter()
	serve := func(w http.ResponseWriter, req *http.Request) {
		fake.Repo("raw", chi.URLParam(req, "repo")).ServeUploadPack(w, req)
	}
	r.Get("/{repo}.git/info/refs", serve)
	r.Post("/{repo}.git/git-upload-pack", serve)
	srv := httptest.NewTLSServer(r)
	t.Cleanup(srv.Close)
	urls := make(map[string]string, len(names))
	for _, name := range names {
		fake.Repo("raw", name).Commit("main", "initial", map[string]string{"main.tf": "terraform {}\n"})
		urls[name] = srv.URL + "/" + name + ".git"
	}
	ca := filepath.Join(t.TempDir(), "git-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	c.VCS.CAFile = ca
	return newHoldWorldConfig(t, c), urls
}
