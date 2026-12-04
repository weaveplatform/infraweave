package hosted

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUnitAzureSweepAndReadbackUseTheOwnedNames(t *testing.T) {
	const (
		staleName   = "infraweave-lab-1700000000-42"
		currentName = "infraweave-lab-1700100000-43"
		unrelated   = "infraweave-lab-1700000000-custom"
		api         = "/example/project/_apis/git"
	)
	active := []repository{{ID: "old", Name: staleName}, {ID: "new", Name: currentName}, {ID: "public", Name: unrelated}}
	var recycled []repository
	var mu sync.Mutex
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		user, token, ok := req.BasicAuth()
		if !ok || user != "pat" || token != "test-token" || req.URL.Query().Get("api-version") != "7.1" {
			t.Error("Azure request missed its credentials or API version")
		}
		w.Header().Set("Content-Type", "application/json")
		path := req.URL.Path
		switch {
		case req.Method == http.MethodGet && path == api+"/repositories":
			_ = json.NewEncoder(w).Encode(map[string][]repository{"value": active})
		case req.Method == http.MethodGet && path == api+"/recycleBin/repositories":
			_ = json.NewEncoder(w).Encode(map[string][]repository{"value": recycled})
		case req.Method == http.MethodDelete && path == api+"/repositories/old":
			recycled = append(recycled, active[0])
			active = active[1:]
			w.WriteHeader(http.StatusNoContent)
		case req.Method == http.MethodDelete && strings.HasPrefix(path, api+"/recycleBin/repositories/"):
			id := strings.TrimPrefix(path, api+"/recycleBin/repositories/")
			recycled = slices.DeleteFunc(recycled, func(repo repository) bool { return repo.ID == id })
		default:
			t.Errorf("unexpected Azure request %s %s", req.Method, path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	repos, err := AzureRepos(server.URL+"/example", "project", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	repos.client = server.Client()
	if err := repos.Sweep(t.Context(), time.Unix(1700100000, 0)); err != nil {
		t.Fatal(err)
	}
	if err := repos.VerifyRemoved(t.Context(), [2]string{staleName, staleName + "-other"}); err != nil {
		t.Fatal(err)
	}
	if err := repos.VerifyRemoved(t.Context(), [2]string{currentName, currentName + "-other"}); !errors.Is(err, errRepository) {
		t.Errorf("a remaining owned repository passed readback: %v", err)
	}
}

func TestUnitHostedPaginationRefusesCredentialsOnAnotherOrigin(t *testing.T) {
	for _, provider := range []string{"github", "bitbucket-cloud"} {
		t.Run(provider, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/repositories" || req.Method != http.MethodGet {
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				if provider == "github" {
					w.Header().Set("Link", `<https://other.example.test/repos>; rel="next"`)
					_, _ = fmt.Fprint(w, `[{"name":"repo"}]`)
				} else {
					_, _ = fmt.Fprint(w, `{"values":[{"name":"repo","slug":"repo"}],"next":"https://other.example.test/repos"}`)
				}
			}))
			defer server.Close()
			repos := GitHubRepos("owner", "fake-token")
			if provider == "bitbucket-cloud" {
				repos = BitbucketRepos("workspace", "LAB", "email", "fake-token")
			}
			list, err := url.Parse(server.URL + "/repositories")
			if err != nil {
				t.Fatal(err)
			}
			repos.client, repos.list = server.Client(), list
			if err := repos.Sweep(t.Context(), time.Now()); !errors.Is(err, errRepository) || !strings.Contains(err.Error(), "different origin") {
				t.Errorf("off-origin pagination = %v", err)
			}
		})
	}
}

func TestUnitHostedSweepFailsOnUnreadableOrUnremovableRepositories(t *testing.T) {
	for _, tt := range []struct {
		name, body, page, want string
		status, deleteStatus   int
	}{
		{name: "credentials rejected", status: http.StatusUnauthorized, want: "HTTP 401"},
		{name: "malformed inventory", status: http.StatusOK, body: "invalid", want: "decode"},
		{name: "invalid next page", status: http.StatusOK, body: `[]`, page: `<https://%>; rel="next"`, want: "invalid next page"},
		{
			name: "deletion denied", status: http.StatusOK, deleteStatus: http.StatusForbidden,
			body: `[{"name":"infraweave-lab-1700000000-42"}]`, want: "delete: HTTP 403",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodDelete {
					if tt.deleteStatus == 0 || req.URL.Path != "/repositories/infraweave-lab-1700000000-42" {
						t.Errorf("unexpected deletion of %s", req.URL.Path)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					w.WriteHeader(tt.deleteStatus)
					return
				}
				w.Header().Set("Link", tt.page)
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL + "/repositories")
			if err != nil {
				t.Fatal(err)
			}
			p := GitHubRepos("fixture", "test-token")
			p.list, p.remove, p.client = endpoint, endpoint, server.Client()
			if err := p.delete(t.Context(), p.remove, "encoded%2Fpath"); !errors.Is(err, errRepository) {
				t.Errorf("a provider returned a noncanonical repository identifier: %v", err)
			}
			if err := p.Sweep(t.Context(), time.Unix(1700100000, 0)); !errors.Is(err, errRepository) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("sweep returned %v, want %q", err, tt.want)
			}
		})
	}
}

func TestUnitHostedRepositoryClientVerifiesServerCertificates(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := GitHubRepos("fixture", "test-token")
	p.list = endpoint
	if err := p.Sweep(t.Context(), time.Now()); !errors.Is(err, errRepository) || !strings.Contains(err.Error(), "GET request failed") {
		t.Errorf("an untrusted HTTPS endpoint was accepted: %v", err)
	}
}
