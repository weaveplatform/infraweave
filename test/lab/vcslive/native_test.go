package vcslive

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestUnitNativeLabPullRequestAndCommentWireContracts(t *testing.T) {
	for _, provider := range []string{"github", "gitlab", "bitbucket-cloud", "bitbucket-data-center", "azure-devops"} {
		t.Run(provider, func(t *testing.T) {
			calls := 0
			r := chi.NewRouter()
			r.Post("/*", func(w http.ResponseWriter, req *http.Request) {
				calls++
				var body map[string]any
				if json.NewDecoder(req.Body).Decode(&body) != nil {
					t.Error("native body is not JSON")
					w.WriteHeader(400)
					return
				}
				if calls == 1 {
					if body["title"] != "VCS lab verification" {
						t.Error("native request title missing")
					}
					switch provider {
					case "github":
						if body["head"] != "lab-proof" || body["base"] != "main" {
							t.Error("GitHub request ref mismatch")
						}
					case "gitlab":
						if body["source_branch"] != "lab-proof" || body["target_branch"] != "main" {
							t.Error("GitLab request ref mismatch")
						}
					case "azure-devops":
						if body["sourceRefName"] != "refs/heads/lab-proof" || body["targetRefName"] != "refs/heads/main" {
							t.Error("Azure request ref mismatch")
						}
					default:
						if body["source"] == nil && body["fromRef"] == nil {
							t.Error("native source ref missing")
						}
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]int{"id": 7, "number": 7, "iid": 7, "pullRequestId": 7})
					return
				}
				encoded, _ := json.Marshal(body)
				if !strings.Contains(string(encoded), "ordinary lab delivery proof") || !strings.Contains(req.URL.Path, "/7/") {
					t.Error("ordinary native comment is not scoped to the created request")
				}
				w.WriteHeader(201)
				_, _ = w.Write([]byte(`{"id":1,"publishedDate":"2026-12-09T09:02:40Z","comments":[{"id":1,"publishedDate":"2026-12-09T09:02:47.25Z"}]}`))
			})
			srv := httptest.NewServer(r)
			defer srv.Close()
			n := &Native{Provider: provider, Host: srv.URL, Namespace: "group", Repository: "repository", User: "42", token: "native-private-test-token", client: srv.Client()}
			id, err := n.OpenPullRequest(t.Context(), "lab-proof")
			if err != nil || id != 7 {
				t.Fatal("native PR creation failed")
			}
			created, err := n.Comment(t.Context(), id, "ordinary lab delivery proof")
			if err != nil {
				t.Fatal(err)
			}
			want := time.Time{}
			if provider == "azure-devops" {
				want = time.Date(2026, 12, 9, 9, 2, 47, 250_000_000, time.UTC)
			}
			if !created.Equal(want) {
				t.Fatalf("created=%v", created)
			}
			if calls != 2 {
				t.Fatal("native verification made unexpected writes")
			}
		})
	}
}

// The organization's admin token holds neither Checks nor Pull requests,
// so every GitHub API request carries the App's installation token.
func TestUnitGitHubRequestsCarryTheAppsInstallationToken(t *testing.T) {
	var sent []string
	r := chi.NewRouter()
	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		sent = append(sent, req.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	n, err := NewNative(t, NativeConfig{
		Provider: "github", Namespace: "group", Repository: "repository", User: "42",
		Tokens: func(context.Context) (string, error) { return "installation", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	n.Host, n.client = srv.URL, srv.Client()
	if err := n.send(t.Context(), http.MethodGet, n.repoPath(), nil, nil); err != nil || len(sent) != 1 || sent[0] != "Bearer installation" {
		t.Fatalf("sent %v, %v", sent, err)
	}
	refused := errors.New("GitHub answered 422")
	n.tokens = func(context.Context) (string, error) { return "", refused }
	if err := n.send(t.Context(), http.MethodGet, n.repoPath(), nil, nil); !errors.Is(err, ErrNative) || !errors.Is(err, refused) || len(sent) != 1 {
		t.Fatalf("a request without a token = %v, sent %d", err, len(sent))
	}
}

func TestUnitNativeLabConfiguredFailureAndRedirectRemainFailures(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			entered := false
			r := chi.NewRouter()
			r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
				entered = true
				if req.Header.Get("PRIVATE-TOKEN") != "long-native-private-test-token" {
					t.Error("configured lab credential was not used")
				}
				w.Header().Set("Location", "https://must-not-be-contacted.example.com/")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("private-provider-body-must-not-escape"))
			})
			srv := httptest.NewTLSServer(r)
			defer srv.Close()
			ca := filepath.Join(t.TempDir(), "ca.pem")
			if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
				t.Fatal(err)
			}
			n, err := NewNative(
				t,
				NativeConfig{Provider: "gitlab", Host: srv.URL, Namespace: "group", Repository: "repository", Token: "long-native-private-test-token", CAFile: ca},
			)
			if err != nil {
				t.Fatal(err)
			}
			err = n.send(t.Context(), http.MethodGet, n.repoPath(), nil, nil)
			if !entered || !errors.Is(err, ErrNative) || strings.Contains(err.Error(), "private-provider-body") || strings.Contains(err.Error(), n.token) {
				t.Fatal("configured failure was skipped, followed or leaked response material")
			}
			for _, v := range []string{fmt.Sprint(n), fmt.Sprintf("%#v", n)} {
				if strings.Contains(v, n.token) {
					t.Fatal("formatted native client reveals credential")
				}
			}
		})
	}
}

func TestUnitNativeGitHubCheckReadbackFiltersAppAndPages(t *testing.T) {
	var pages int
	r := chi.NewRouter()
	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		pages++
		if req.URL.Query().Get("app_id") != "42" {
			t.Error("native check lookup did not scope App identity")
		}
		var checks []map[string]any
		if pages == 1 {
			for i := 0; i < 100; i++ {
				checks = append(checks, map[string]any{"id": i + 1, "name": "infraweave/lab", "head_sha": "head", "status": "queued", "app": map[string]int{"id": 99}})
			}
		} else {
			checks = []map[string]any{
				{
					"id":          101,
					"name":        "infraweave/lab",
					"head_sha":    "head",
					"status":      "completed",
					"conclusion":  "success",
					"details_url": "https://lab.example.com/api/v1/runs/run",
					"external_id": "stack",
					"app":         map[string]int{"id": 42},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"check_runs": checks})
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	n := &Native{Provider: "github", Host: srv.URL, Namespace: "group", Repository: "repository", User: "42", token: "private-test-token", client: srv.Client()}
	checks, err := n.Checks(t.Context(), "head", "infraweave/lab")
	if err != nil || pages != 2 || len(checks) != 1 || checks[0].ID != "101" || checks[0].State != "success" || checks[0].ExternalID != "stack" {
		t.Fatal("native check readback lost completeness, identity or terminal facts")
	}
}

func TestUnitNativeCurrentChecksRefuseDuplicateOrHistoricalSuccess(t *testing.T) {
	const runURL = "https://lab.example.com/api/v1/runs/run"
	first := NativeCheck{ID: "1", Name: "infraweave/lab", State: "success", URL: runURL, ExternalID: "stack"}
	second := first
	second.ID = "2"
	if _, _, err := CurrentCheck("github", []NativeCheck{first, second}, runURL, "stack"); !errors.Is(err, ErrNative) {
		t.Fatal("duplicate GitHub run resources were accepted")
	}
	for _, provider := range []string{"gitlab", "azure-devops"} {
		second.URL = runURL
		second.State = "failed"
		got, found, err := CurrentCheck(provider, []NativeCheck{first, second}, runURL, "stack")
		if err != nil || !found || got.State != "failed" {
			t.Fatal("historical success hid a current failed context")
		}
		second.URL = "https://lab.example.com/api/v1/runs/newer-owner"
		if _, found, err := CurrentCheck(provider, []NativeCheck{first, second}, runURL, "stack"); err != nil || found {
			t.Fatal("historical run ownership hid the newer native context owner")
		}
	}
}

// A deployed target binds a GitHub check to its stack through its
// details URL, which the API resolves, so it names no stack ID.
func TestUnitAGitHubCheckIsSelectedByItsRunAloneWhenNoStackIDIsKnown(t *testing.T) {
	const runURL = "https://lab.example.com/api/v1/runs/run"
	check := NativeCheck{ID: "1", Name: "infraweave/lab", State: "success", URL: runURL, ExternalID: "stack"}
	if got, found, err := CurrentCheck("github", []NativeCheck{check}, runURL, ""); err != nil || !found || got.ID != "1" {
		t.Errorf("a check of the run with no stack ID to compare: %+v, %v, %v", got, found, err)
	}
	if _, _, err := CurrentCheck("github", []NativeCheck{check}, runURL, "other"); !errors.Is(err, ErrNative) {
		t.Errorf("a check of another stack was accepted: %v", err)
	}
}

// A refused request's status alone does not say whether the token lacks a
// permission, the request is wrong or the provider is throttling, which the
// provider's headers, message and error codes do.
func TestUnitARefusedNativeRequestNamesWhatTheProviderSaysItNeeds(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/forbidden", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Accepted-GitHub-Permissions", "checks=read; pull_requests=write")
		w.Header().Set("X-RateLimit-Remaining", "4987")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Resource not accessible by personal access token native-secret"}`))
	})
	r.Get("/throttled", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.Header().Set("X-RateLimit-Remaining", "0\r\n"+strings.Repeat("x", 500))
		w.WriteHeader(http.StatusTooManyRequests)
	})
	r.Get("/plain", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	n := &Native{
		Provider: "github", Host: srv.URL, token: "native-secret", client: srv.Client(),
		wait: func(context.Context, time.Duration) error { return nil },
	}
	for path, want := range map[string]string{
		"/forbidden": ErrNative.Error() + ": status403 (accepted permissions: checks=read; pull_requests=write; rate limit remaining: 4987): Resource not accessible by personal access token [token]",
		"/throttled": ErrNative.Error() + ": status429 (retry after: 60; rate limit remaining: 0 " + strings.Repeat("x", headerLimit-2) + "): the answer is not the API's JSON",
		"/plain":     ErrNative.Error() + ": status502: the answer is not the API's JSON",
	} {
		err := n.send(t.Context(), http.MethodGet, path, nil, nil)
		if !errors.Is(err, ErrNative) || err.Error() != want {
			t.Errorf("%s:\n got %v\nwant %s", path, err, want)
		}
	}
}

// A request the provider never answered in time is a deadline, which a
// reader must tell from a connection the provider refused.
func TestUnitANativeRequestThatRunsOutOfTimeSaysSo(t *testing.T) {
	release := make(chan struct{})
	r := chi.NewRouter()
	r.Get("/slow", func(http.ResponseWriter, *http.Request) { <-release })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	n := &Native{Provider: "github", Host: srv.URL, token: "t", client: srv.Client()}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := n.send(ctx, http.MethodGet, "/slow", nil, nil)
	if !errors.Is(err, ErrNative) || err.Error() != ErrNative.Error()+": native deadline exceeded" {
		t.Errorf("a request past its deadline: %v", err)
	}
	gone := &Native{Provider: "github", Host: "http://127.0.0.1:1", token: "t", client: srv.Client()}
	if err := gone.send(t.Context(), http.MethodGet, "/", nil, nil); err == nil || err.Error() != ErrNative.Error()+": native transport" {
		t.Errorf("a refused connection: %v", err)
	}
}
