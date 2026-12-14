package bitbucketcloud_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/calllog"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/calllog/calllogtest"
)

type callLines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *callLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p) //nolint:wrapcheck // bytes.Buffer never fails
}

func (l *callLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestUnitCallLogNamesSlowAndFailedCalls checks that a call Bitbucket Cloud
// answers slowly and one it fails each leave one line naming the route
// template, that a fast call leaves none, and that no line carries the
// token or the repository the template leaves out.
func TestUnitCallLogNamesSlowAndFailedCalls(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/2.0/user", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	r.Get("/2.0/repositories/{workspace}/{repo}/hooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"values":[]}`))
	})
	r.Get("/2.0/repositories/{workspace}/{repo}/commit/{commit}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	in := integrationOf(email, "leaked-api-token")
	for _, c := range []struct {
		name, rel, want string
	}{
		{"fast", "/user", ""},
		{"slow", "/repositories/acme/infra/hooks", `operation="GET /repositories/{workspace}/{repo_slug}/hooks" status=200`},
		{"failed", "/repositories/acme/infra/commit/abc", `operation="GET /repositories/{workspace}/{repo_slug}/commit/{commit}" status=502`},
	} {
		t.Run(c.name, func(t *testing.T) {
			took := time.Duration(0)
			if c.name == "slow" {
				took = time.Second
			}
			var out callLines
			bb := bitbucketcloud.NewOver(calllog.Transport{
				Provider: "BITBUCKET_CLOUD",
				Log:      slog.New(slog.NewTextHandler(&out, nil)),
				Next:     http.DefaultTransport,
				Slow:     50 * time.Millisecond,
				Clock:    calllogtest.Elapsing(took),
			}, srv.URL+"/2.0")
			_ = bb.Send(t.Context(), in, c.rel)
			got := out.String()
			if c.want == "" {
				if got != "" {
					t.Errorf("a fast call logged %s", got)
				}
				return
			}
			if strings.Count(got, calllog.Message) != 1 || !strings.Contains(got, c.want) ||
				!strings.Contains(got, "provider=BITBUCKET_CLOUD") || !strings.Contains(got, "duration=") {
				t.Errorf("logged %s, want one line with %s", got, c.want)
			}
			if strings.Contains(got, "leaked-api-token") || strings.Contains(got, "acme") {
				t.Errorf("the line carries the token or the repository: %s", got)
			}
		})
	}
}

// TestUnitCallLogFromOptions checks that New logs through Options.Log.
func TestUnitCallLogFromOptions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	var out callLines
	bb := bitbucketcloud.New(bitbucketcloud.Options{APIHost: srv.URL, Log: slog.New(slog.NewTextHandler(&out, nil))})
	_ = bb.Send(t.Context(), integrationOf(email, "leaked-api-token"), "/user")
	if got := out.String(); !strings.Contains(got, `provider=BITBUCKET_CLOUD operation="GET /user" status=503`) {
		t.Errorf("logged %s", got)
	}
}
