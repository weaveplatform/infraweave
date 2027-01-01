package calling_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitACallSendsOnceAndLeavesTheRestToItsCaller(t *testing.T) {
	w := newWorld(t)
	w.endpoint.Secret = secret("a-long-signing-secret")
	w.endpoint.Headers = []webhooks.Header{{Name: "X-Team", Value: *secret("ops")}}
	w.answer = func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Retry-After", "7")
		rw.WriteHeader(http.StatusServiceUnavailable)
	}
	c := calling.Call{Delivery: kernel.NewULID(), Kind: "audit_trail", Body: []byte(`{"action":"stack.create"}`)}
	got := w.sink().Call(t.Context(), w.endpoint, c)
	if got.Failure == nil || got.Unsendable || got.After != 7*time.Second || got.Attempt.Delivery != c.Delivery || got.Attempt.Status != 503 || !got.Attempt.At.Equal(now) {
		t.Errorf("a refused call came to %+v", got)
	}
	if len(w.requests) != 1 || w.failures != 0 || len(w.attempts) != 0 {
		t.Fatalf("%d requests, %d failures counted, %d attempts recorded", len(w.requests), w.failures, len(w.attempts))
	}
	r := w.requests[0]
	if r.body != string(c.Body) || r.header.Get("X-Infraweave-Delivery") != c.Delivery.String() || r.header.Get("X-Infraweave-Event") != "audit_trail" ||
		r.header.Get("X-Team") != "ops" || r.header.Get("X-Signature-256") != calling.Signature([]byte("a-long-signing-secret"), c.Body) {
		t.Errorf("sent %+v", r)
	}
	if err := w.sink().Record(t.Context(), got.Attempt); err != nil || len(w.attempts) != 1 {
		t.Errorf("recorded %d attempts, %v", len(w.attempts), err)
	}
	w.statuses(http.StatusOK)
	if got := w.sink().Call(t.Context(), w.endpoint, c); got.Failure != nil || got.After != 0 {
		t.Errorf("an accepted call came to %+v", got)
	}
	w.maxBody = 3
	if got := w.sink().Call(t.Context(), w.endpoint, c); got.Failure == nil || !got.Unsendable {
		t.Errorf("a body over the limit came to %+v", got)
	}
}
