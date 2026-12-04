package gitlab

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestUnitGitLabReadinessRetriesUntilSignIn(t *testing.T) {
	var requests atomic.Int32
	mux := chi.NewRouter()
	mux.Get("/users/sign_in", func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := waitForSignIn(ctx, server.Client(), server.URL+"/users/sign_in", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 3 {
		t.Errorf("readiness probes = %d, want three", got)
	}
}

func TestUnitGitLabReadinessStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := waitForSignIn(ctx, http.DefaultClient, "https://localhost:1/users/sign_in", time.Hour)
	if !errors.Is(err, ErrGitLab) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled readiness = %v", err)
	}
}
