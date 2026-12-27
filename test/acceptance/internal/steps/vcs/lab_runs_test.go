package vcs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// throttledSearch models the run search behind the expensive rate limit:
// it answers its first throttled requests 429 with Retry-After: 1, every
// request when throttled is negative, then one run of the live stack, or
// status when it is set.
type throttledSearch struct {
	throttled int32
	status    int
	calls     atomic.Int32
}

func (f *throttledSearch) router() http.Handler {
	r := chi.NewRouter()
	r.Post("/api/v1/runs/search", func(w http.ResponseWriter, _ *http.Request) {
		n := f.calls.Add(1)
		if f.throttled < 0 || n <= f.throttled {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"edges": []any{map[string]any{"node": map[string]any{"run": map[string]any{"id": "01KRUN0000000000000000000A"}}}},
			"total": 1,
		})
	})
	return r
}

func throttledLab(t *testing.T, throttled int32) (*liveLabSteps, *throttledSearch) {
	t.Helper()
	f := &throttledSearch{throttled: throttled}
	srv := httptest.NewServer(f.router())
	t.Cleanup(srv.Close)
	return &liveLabSteps{
		w: &harness.World{
			IDs:     map[string]string{},
			Tokens:  map[string]string{"h": "home-token"},
			Servers: []*harness.Server{{URL: srv.URL}, {URL: srv.URL}},
		},
		slug: "acc-lab",
	}, f
}

// liveRunReads are the live steps' reads of the run search, each giving
// the stack's run count.
var liveRunReads = map[string]func(context.Context, *liveLabSteps) (int, error){
	"runCount": func(ctx context.Context, s *liveLabSteps) (int, error) { return s.runCount(ctx) },
	"stackRuns": func(ctx context.Context, s *liveLabSteps) (int, error) {
		count, _, err := s.stackRuns(ctx, "TRACKED", strings.Repeat("a", 40))
		return count, err
	},
}

func TestUnitLiveRunReadsWaitOutTheSearchsRetryAfter(t *testing.T) {
	for name, read := range liveRunReads {
		t.Run(name, func(t *testing.T) {
			s, f := throttledLab(t, 1)
			started := time.Now()
			count, err := read(t.Context(), s)
			if err != nil || count != 1 {
				t.Fatalf("after one 429 the read gave %d runs, %v; want the stack's 1 run", count, err)
			}
			if waited := time.Since(started); waited < time.Second || f.calls.Load() != 2 {
				t.Errorf("the read searched %d times in %s; want a second search once Retry-After's 1s passed", f.calls.Load(), waited)
			}
		})
	}
}

func TestUnitLiveRunReadsFailNaming429WhenTheSearchStaysThrottled(t *testing.T) {
	for name, read := range liveRunReads {
		t.Run(name, func(t *testing.T) {
			s, _ := throttledLab(t, -1)
			ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer cancel()
			_, err := read(ctx, s)
			if err == nil || !strings.Contains(err.Error(), "status 429") {
				t.Fatalf("a search throttled past the step's deadline gave %v; want an error naming status 429", err)
			}
			if ctx.Err() == nil {
				t.Errorf("the read gave up before the step's deadline: %v", err)
			}
		})
	}
}

func TestUnitLiveRunReadsFailAtOnceOnAnotherStatus(t *testing.T) {
	for name, read := range liveRunReads {
		t.Run(name, func(t *testing.T) {
			s, f := throttledLab(t, 0)
			f.status = http.StatusServiceUnavailable
			_, err := read(t.Context(), s)
			if err == nil || !strings.Contains(err.Error(), "status 503") || f.calls.Load() != 1 {
				t.Fatalf("a 503 gave %v after %d searches; want one search failing on status 503", err, f.calls.Load())
			}
		})
	}
}

// A deployed target prefixes the live stack's slug, and the product names
// a stack's native check for the slug.
func TestUnitTheNativeCheckIsNamedForTheLiveStacksSlug(t *testing.T) {
	s, _ := throttledLab(t, 0)
	s.kinds = map[string]string{"proposed": "PROPOSED", "tracked": "TRACKED"}
	for run, want := range map[string]string{"proposed": "infraweave/acc-lab", "tracked": "infraweave/acc-lab/tracked"} {
		if got, err := s.checkName(run); err != nil || got != want {
			t.Errorf("the check of the %s run is named %q, %v; want %q", run, got, err, want)
		}
	}
	if _, err := s.checkName("other"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("the check of a run the scenario never kept: %v", err)
	}
}

// The search reads its page before it counts, so a run created in between
// is counted and not listed. The step searches again for it, and fails at
// once on a second run.
func TestUnitTheLiveRunIsKeptOnceTheSearchListsIt(t *testing.T) {
	const id = "01KRVN0000000000000000000A"
	edge := map[string]any{"node": map[string]any{"run": map[string]any{"id": id}}}
	for name, tc := range map[string]struct {
		pages []map[string]any
		fails bool
	}{
		"counted before it is listed": {pages: []map[string]any{{"edges": []any{}, "total": 1}, {"edges": []any{edge}, "total": 1}}},
		"two runs":                    {pages: []map[string]any{{"edges": []any{edge, edge}, "total": 2}}, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			r := chi.NewRouter()
			r.Post("/api/v1/runs/search", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(tc.pages[min(int(calls.Add(1)), len(tc.pages))-1])
			})
			srv := httptest.NewServer(r)
			t.Cleanup(srv.Close)
			s, _ := throttledLab(t, 0)
			s.w.Servers = []*harness.Server{{URL: srv.URL}, {URL: srv.URL}}
			got, err := s.liveRun(t.Context(), "TRACKED", strings.Repeat("a", 40))
			if tc.fails {
				if err == nil || calls.Load() != 1 {
					t.Fatalf("two runs gave %q, %v after %d searches; want a failure at once", got, err, calls.Load())
				}
				return
			}
			if err != nil || got != id || calls.Load() != 2 {
				t.Errorf("the live run is %q, %v after %d searches; want %s after 2", got, err, calls.Load(), id)
			}
		})
	}
}
