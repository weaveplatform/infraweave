package rawgit

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/calllog"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/calllog/calllogtest"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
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

// TestUnitCallLogNamesSlowAndFailedCalls checks that a Git host that
// answers slowly and one that fails each leave a line naming the smart
// HTTP route, that a fast host leaves none, and that no line carries the
// repository's host or path, which holds a secret here.
func TestUnitCallLogNamesSlowAndFailedCalls(t *testing.T) {
	r := newRepository(t)
	git := gitServer{repos: map[string]*memory.Storage{"leaked-token": r.store}}.routes()
	for _, c := range []struct {
		name string
		h    http.Handler
		want []string
	}{
		{"fast", git, nil},
		{"slow", git, []string{
			`operation="GET {repository}/info/refs" status=200`,
			`operation="POST {repository}/git-upload-pack" status=200`,
		}},
		{"failed", func() http.Handler {
			m := chi.NewRouter()
			m.Get("/{repo}.git/info/refs", func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "down", http.StatusBadGateway)
			})
			return m
		}(), []string{`operation="GET {repository}/info/refs" status=502`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(c.h)
			t.Cleanup(srv.Close)
			roots := x509.NewCertPool()
			roots.AddCert(srv.Certificate())
			tr := http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // the standard library's
			tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			took := time.Duration(0)
			if c.name == "slow" {
				took = time.Second
			}
			var out callLines
			src := newSource(calllog.Transport{
				Provider: "GIT",
				Log:      slog.New(slog.NewTextHandler(&out, nil)),
				Next:     tr,
				Slow:     50 * time.Millisecond,
				Clock:    calllogtest.Elapsing(took),
			})
			_, err := src.ReadFile(t.Context(), port.Repository{URL: srv.URL + "/leaked-token.git"}, r.head, "main.tf")
			if (err == nil) != (c.name != "failed") {
				t.Fatalf("ReadFile = %v", err)
			}
			got := out.String()
			if c.want == nil {
				if got != "" {
					t.Errorf("a fast host logged %s", got)
				}
				return
			}
			for _, want := range append(c.want, "provider=GIT", "duration=") {
				if !strings.Contains(got, want) {
					t.Errorf("no %s in %s", want, got)
				}
			}
			if strings.Contains(got, "leaked") || strings.Contains(got, srv.Listener.Addr().String()) {
				t.Errorf("the line carries the repository's URL: %s", got)
			}
		})
	}
}

// TestUnitCallLogFromOptions checks that New logs through Options.Log,
// naming a request outside the smart HTTP routes by its method alone.
func TestUnitCallLogFromOptions(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	var out callLines
	src := New(Options{RootCAs: roots, Log: slog.New(slog.NewTextHandler(&out, nil))})
	_, _ = src.ResolveRef(t.Context(), port.Repository{URL: srv.URL + "/infra.git"}, "main")
	if got := out.String(); !strings.Contains(got, `provider=GIT operation="GET {repository}/info/refs" status=503`) {
		t.Errorf("logged %s", got)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://host/elsewhere", nil)
	if op := operation(req); op != "GET {repository}" {
		t.Errorf("operation of another path = %s", op)
	}
}
