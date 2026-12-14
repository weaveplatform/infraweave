package bitbucketdc_test

import (
	"bytes"
	"crypto/x509"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/bitbucketdc"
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

// callServer answers one route at once, another after 100ms and a third
// with 502, over TLS its pool trusts.
func callServer(t *testing.T) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/rest/api/1.0/repos", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	r.Get("/rest/api/1.0/projects/ACME/repos/infra/webhooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{}"))
	})
	r.Get("/rest/api/1.0/projects/ACME/repos/infra", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	srv := httptest.NewTLSServer(r)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, pool
}

// TestUnitCallLogNamesSlowAndFailedCalls checks that a call the provider
// answers slowly and one it fails each leave one line naming the route
// template, that a fast call leaves none, and that no line carries the
// token or the repository the template leaves out.
func TestUnitCallLogNamesSlowAndFailedCalls(t *testing.T) {
	srv, pool := callServer(t)
	in := integrationOf(srv.URL, "leaked-api-token")
	for _, c := range []struct {
		name, rel, want string
	}{
		{"fast", "/repos", ""},
		{"slow", "/projects/ACME/repos/infra/webhooks", `operation="GET /rest/api/1.0/projects/{projectKey}/repos/{repositorySlug}/webhooks" status=200`},
		{"failed", "/projects/ACME/repos/infra", `operation="GET /rest/api/1.0/projects/{projectKey}/repos/{repositorySlug}" status=502`},
	} {
		t.Run(c.name, func(t *testing.T) {
			took := time.Duration(0)
			if c.name == "slow" {
				took = time.Second
			}
			var out callLines
			p := bitbucketdc.NewOver(calllog.Transport{
				Provider: "BITBUCKET_DATACENTER",
				Log:      slog.New(slog.NewTextHandler(&out, nil)),
				Next:     trusting(pool),
				Slow:     50 * time.Millisecond,
				Clock:    calllogtest.Elapsing(took),
			})
			_ = p.Send(t.Context(), in, c.rel)
			got := out.String()
			if c.want == "" {
				if got != "" {
					t.Errorf("a fast call logged %s", got)
				}
				return
			}
			if strings.Count(got, calllog.Message) != 1 || !strings.Contains(got, c.want) ||
				!strings.Contains(got, "provider=BITBUCKET_DATACENTER") || !strings.Contains(got, "duration=") {
				t.Errorf("logged %s, want one line with %s", got, c.want)
			}
			if strings.Contains(got, "leaked-api-token") || strings.Contains(got, "infra") {
				t.Errorf("the line carries the token or the repository: %s", got)
			}
		})
	}
}

// TestUnitCallLogFromOptions checks that New logs through Options.Log.
func TestUnitCallLogFromOptions(t *testing.T) {
	srv, pool := callServer(t)
	in := integrationOf(srv.URL, "leaked-api-token")
	var out callLines
	p := bitbucketdc.New(bitbucketdc.Options{RootCAs: pool, Log: slog.New(slog.NewTextHandler(&out, nil))})
	_ = p.Send(t.Context(), in, "/projects/ACME/repos/infra")
	if got := out.String(); !strings.Contains(got, `provider=BITBUCKET_DATACENTER operation="GET /rest/api/1.0/projects/{projectKey}/repos/{repositorySlug}" status=502`) {
		t.Errorf("logged %s", got)
	}
}
