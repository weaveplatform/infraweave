package calllog

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/calllog/calllogtest"
)

// token is a credential a request carries in its header and query; no
// line may hold it.
const token = "leaked-provider-token"

type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p) //nolint:wrapcheck // bytes.Buffer never fails
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func provider(t *testing.T) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/repos/{repo}/fast", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Get("/repos/{repo}/missing", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	r.Get("/repos/{repo}/limited", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
	r.Get("/repos/{repo}/broken", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	r.Get("/repos/{repo}/slow", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

func send(t *testing.T, tr http.RoundTripper, rawURL, op string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rawURL+"?access_token="+token, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if op != "" {
		req = Name(req, op)
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

// TestUnitTransportLogsSlowAndFailedCalls checks that a slow call, a
// refused connection, a 429 and a 5xx each log one line naming the
// provider, operation, status and duration, that a fast answer, a 4xx
// included, logs none, and that no line carries the token.
func TestUnitTransportLogsSlowAndFailedCalls(t *testing.T) {
	t.Parallel()
	srv := provider(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for _, c := range []struct {
		name, url, op string
		lines         int
		status        string
	}{
		{"fast", srv.URL + "/repos/acme/fast", "GET /repos/{repo}/fast", 0, ""},
		{"a fast 4xx", srv.URL + "/repos/acme/missing", "GET /repos/{repo}/missing", 0, ""},
		{"slow", srv.URL + "/repos/acme/slow", "GET /repos/{repo}/slow", 1, "status=200"},
		{"rate limited", srv.URL + "/repos/acme/limited", "GET /repos/{repo}/limited", 1, "status=429"},
		{"5xx", srv.URL + "/repos/acme/broken", "GET /repos/{repo}/broken", 1, "status=502"},
		{"refused", closed.URL + "/repos/acme/fast", "GET /repos/{repo}/fast", 1, "status=0"},
		{"unnamed", srv.URL + "/repos/acme/broken", "", 1, "operation=unnamed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			took := time.Duration(0)
			if c.name == "slow" {
				took = time.Second
			}
			var out lines
			tr := Transport{
				Provider: "BITBUCKET_CLOUD",
				Log:      slog.New(slog.NewTextHandler(&out, nil)),
				Next:     http.DefaultTransport,
				Slow:     50 * time.Millisecond,
				Clock:    calllogtest.Elapsing(took),
			}
			send(t, tr, c.url, c.op)
			got := out.String()
			if n := strings.Count(got, Message); n != c.lines {
				t.Fatalf("%d lines, want %d:\n%s", n, c.lines, got)
			}
			if c.lines == 0 {
				return
			}
			for _, want := range []string{"provider=BITBUCKET_CLOUD", "duration=", c.status} {
				if !strings.Contains(got, want) {
					t.Errorf("no %q in %s", want, got)
				}
			}
			if c.op != "" && !strings.Contains(got, `operation="`+c.op+`"`) {
				t.Errorf("no operation %q in %s", c.op, got)
			}
			if strings.Contains(got, token) || strings.Contains(got, "/repos/acme") {
				t.Errorf("the line carries the request's path, query or token: %s", got)
			}
			if c.name == "refused" && !strings.Contains(got, "error=") {
				t.Errorf("no error in %s", got)
			}
		})
	}
}

type failing struct{ err error }

func (f failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// TestUnitTransportUnlogged checks that a transport with no logger sends
// as its next would, and that an error naming the request's URL is logged
// without it.
func TestUnitTransportUnlogged(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/x?access_token="+token, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (Transport{Next: failing{boom}}).RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, boom) {
		t.Errorf("unlogged transport answered %v", err)
	}
	var out lines
	tr := Transport{Provider: "GITLAB", Log: slog.New(slog.NewTextHandler(&out, nil)), Next: failing{
		&url.Error{Op: "Get", URL: req.URL.String(), Err: boom},
	}}
	resp, err = tr.RoundTrip(Name(req, "GET /x"))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, boom) {
		t.Errorf("logged transport answered %v", err)
	}
	if got := out.String(); !strings.Contains(got, "error=boom") || strings.Contains(got, token) {
		t.Errorf("logged %s", got)
	}
}
