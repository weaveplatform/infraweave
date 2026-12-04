package dockerservices

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
)

func TestUnitDeployedIngressKeepsItsPublicOrigin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := pki.IssueDeployed(dir, dexHost); err != nil {
		t.Fatal(err)
	}
	front, err := newIngress(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = front.server.Close() })
	client, err := trusting("server", filepath.Join(dir, pki.ServerCA))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	status := func() int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, front.origin+"/ready", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := status(); got != http.StatusServiceUnavailable {
		t.Errorf("before the server starts: %d, want 503", got)
	}
	upstream := chi.NewRouter()
	upstream.Get("/ready", func(w http.ResponseWriter, r *http.Request) {
		if "https://"+r.Host != front.origin || r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Error("reverse proxy lost the server's HTTPS origin")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	backend := httptest.NewServer(upstream)
	t.Cleanup(backend.Close)
	front.ready(strings.TrimPrefix(backend.URL, "http://"))
	if got := status(); got != http.StatusNoContent {
		t.Errorf("after the server starts: %d, want 204", got)
	}
}
