package vcslive

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestUnitThrottledRequestsWaitAndRetry checks that a request refused for the
// rate limit is sent again after the wait the provider asks for, that it
// gives up with the provider's status and reason, and that it does not wait
// past its caller's deadline.
func TestUnitThrottledRequestsWaitAndRetry(t *testing.T) {
	t.Parallel()
	refusals, sent := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if sent++; sent <= refusals {
			w.Header().Set("Retry-After", "7")
			w.Header().Set("RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"429 Too Many Requests"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":3}`))
	}))
	t.Cleanup(srv.Close)
	var waits []time.Duration
	n := &Native{Provider: "azure-devops", Host: srv.URL, client: srv.Client(), wait: func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}}
	var out struct {
		ID int `json:"id"`
	}
	refusals = 2
	if err := n.send(t.Context(), http.MethodPost, "/", nil, &out); err != nil || out.ID != 3 ||
		!slices.Equal(waits, []time.Duration{7 * time.Second, 7 * time.Second}) {
		t.Errorf("got %+v, %v after %v, want the third answer after two waits of 7s", out, err, waits)
	}

	const refused = "status429 (retry after: 7; rate limit remaining: 0): 429 Too Many Requests"
	refusals, sent, waits = throttledTries+1, 0, nil
	if err := n.send(t.Context(), http.MethodGet, "/", nil, nil); err == nil || !strings.HasSuffix(err.Error(), refused) || sent != throttledTries {
		t.Errorf("after %d requests the error is %v, want %q after %d", sent, err, refused, throttledTries)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sent, waits = 0, nil
	if err := n.send(ctx, http.MethodGet, "/", nil, nil); err == nil || !strings.HasSuffix(err.Error(), refused) || sent != 1 || waits != nil {
		t.Errorf("with 5s left the error is %v after %d requests, want the refusal at once", err, sent)
	}

	n.wait = func(context.Context, time.Duration) error { return context.Canceled }
	sent = 0
	if err := n.send(t.Context(), http.MethodGet, "/", nil, nil); !errors.Is(err, context.Canceled) || !errors.Is(err, errStatusThrottled) {
		t.Errorf("a wait that is canceled gives %v, want the refusal and the cancellation", err)
	}
}

func TestUnitThrottledFor(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0)
	for name, c := range map[string]struct {
		header, value string
		want          time.Duration
	}{
		"retry after":    {"Retry-After", "30", 30 * time.Second},
		"a reset":        {"RateLimit-Reset", strconv.FormatInt(now.Unix()+42, 10), 42 * time.Second},
		"a past reset":   {"X-RateLimit-Reset", strconv.FormatInt(now.Unix()-5, 10), time.Second},
		"unreadable":     {"Retry-After", "soon", throttledWait},
		"nothing stated": {"X-Other", "1", throttledWait},
	} {
		if got := throttledFor(http.Header{http.CanonicalHeaderKey(c.header): {c.value}}, now); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
