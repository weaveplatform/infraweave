package gitlabfake_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/weaveplatform/infraweave/internal/vcs/adapters/gitlab/gitlabfake"
)

// TestUnitGitHTTP fetches the actual seeded graph with the launcher's exact-SHA
// request and full-history fallback, then checks token scope and membership.
func TestUnitGitHTTP(t *testing.T) {
	fake := gitlabfake.New()
	owner := fake.AddToken("owner", "api")
	reader := fake.AddToken("owner", "read_repository")
	metadata := fake.AddToken("owner", "read_api")
	guest := fake.AddToken("guest", "read_repository")
	reporter := fake.AddToken("reporter", "read_repository")
	outsider := fake.AddToken("outsider", "read_repository")
	fake.AddMember("acme/platform", "infra", "owner", gitlabfake.Maintainer)
	fake.AddMember("acme/platform", "infra", "guest", gitlabfake.Guest)
	fake.AddMember("acme/platform", "infra", "reporter", gitlabfake.Reporter)
	fake.AddMember("acme", "other", "owner", gitlabfake.Maintainer)
	repo := fake.Repo("acme/platform", "infra")
	first := repo.Commit("main", "first", map[string]string{"infra/main.tf": "first"})
	repo.Tag("v1", first, "first release")
	repo.Commit("main", "second", map[string]string{"infra/main.tf": "second"})
	fake.Repo("acme", "other").Commit("main", "other", map[string]string{"main.tf": "other"})
	handler := fake.Handler()
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		if token != "" {
			r.SetBasicAuth("oauth2", token)
			r.Header.Set("PRIVATE-TOKEN", token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	server := fake.Start()
	t.Cleanup(server.Close)
	clone, err := git.Init(memory.NewStorage(), memfs.New())
	if err != nil {
		t.Fatal(err)
	}
	remote := git.NewRemote(clone.Storer, &config.RemoteConfig{
		Name: "origin", URLs: []string{server.URL + "/acme/platform/infra.git"},
	})
	opts := &git.FetchOptions{
		RefSpecs: []config.RefSpec{config.RefSpec(first + ":refs/heads/infraweave")},
		Depth:    1,
		Tags:     git.NoTags,
		CABundle: server.CA,
		Auth:     &githttp.BasicAuth{Username: "oauth2", Password: reader},
	}
	if err := remote.FetchContext(t.Context(), opts); !errors.Is(err, git.ErrExactSHA1NotSupported) {
		t.Fatalf("initial exact-SHA request: %v, want full-fetch fallback", err)
	}
	opts.RefSpecs = []config.RefSpec{"+refs/heads/*:refs/remotes/origin/*"}
	opts.Depth = 0
	if err := remote.FetchContext(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	commit, err := clone.CommitObject(plumbing.NewHash(first))
	if err != nil {
		t.Fatal(err)
	}
	file, err := commit.File("infra/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	contents, err := file.Contents()
	if err != nil || contents != "first" {
		t.Fatalf("fetched delivered commit contents = %q, error %v", contents, err)
	}
	refs := "/acme/platform/infra.git/info/refs?service=git-upload-pack"
	for _, test := range []struct {
		name, method, path, token string
		status                    int
	}{
		{"missing", http.MethodGet, refs, "", http.StatusUnauthorized},
		{"bad", http.MethodGet, refs, "glpat-invalid", http.StatusUnauthorized},
		{"metadata-only", http.MethodGet, refs, metadata, http.StatusForbidden},
		{"reader", http.MethodGet, refs, reader, http.StatusOK},
		{"api", http.MethodGet, refs, owner, http.StatusOK},
		{"reporter", http.MethodGet, refs, reporter, http.StatusOK},
		{"guest", http.MethodGet, refs, guest, http.StatusNotFound},
		{"nonmember", http.MethodGet, refs, outsider, http.StatusNotFound},
		{"missing-project", http.MethodGet, "/acme/missing.git/info/refs?service=git-upload-pack", reader, http.StatusNotFound},
		{"push-advertisement", http.MethodGet, "/acme/platform/infra.git/info/refs?service=git-receive-pack", reader, http.StatusNotFound},
		{"push", http.MethodPost, "/acme/platform/infra.git/git-receive-pack", reader, http.StatusNotFound},
		{"invalid-upload", http.MethodPost, "/acme/platform/infra.git/git-upload-pack", reader, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := request(test.method, test.path, test.token, "broken").Code; got != test.status {
				t.Fatalf("HTTP status %d, want %d", got, test.status)
			}
		})
	}
	if got, err := repo.File(first, "infra/main.tf"); err != nil || string(got) != "first" {
		t.Fatalf("original repository changed: %q, error %v", got, err)
	}
}
