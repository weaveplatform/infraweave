package vcslive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// TestUnitPace checks that requests sent together go out one pace apart, and
// that one sent later than that waits for nothing.
func TestUnitPace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &pace{every: gitLabPace}
		now := time.Now()
		got := []time.Duration{p.next(now), p.next(now), p.next(now), p.next(now.Add(time.Minute))}
		if want := []time.Duration{0, gitLabPace, 2 * gitLabPace, 0}; !slices.Equal(got, want) {
			t.Errorf("waits %v, want %v", got, want)
		}
	})
}

// TestUnitGitLabRequestsArePaced checks that the lab's GitLab client, and no
// other provider's, spaces its requests.
func TestUnitGitLabRequestsArePaced(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("[]")) }))
	t.Cleanup(srv.Close)
	for provider, paced := range map[string]bool{"gitlab": true, "azure-devops": false} {
		n, err := NewNative(t, NativeConfig{Provider: provider, Host: "https://lab.test", Namespace: "lab", Repository: "repo", Token: "t"})
		if err != nil {
			t.Fatal(err)
		}
		n.Host, n.client = srv.URL, srv.Client()
		var waits []time.Duration
		n.wait = func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		}
		for range 2 {
			if err := n.send(t.Context(), http.MethodGet, "/", nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		if got := len(waits) == 2 && waits[1] > 0; got != paced {
			t.Errorf("%s waited %v, want paced %t", provider, waits, paced)
		}
	}
}
