package cloudplatform

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func TestUnitRunnerDexRelaysOnlyToATrustedLocalIssuer(t *testing.T) {
	t.Parallel()
	const path = "/.well-known/openid-configuration?probe=issuer"
	const discovery = `{"issuer":"https://lab-dex.example.invalid"}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != path || r.Header.Get("X-Forwarded-Proto") != "https" {
			http.Error(w, "wrong upstream request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(discovery))
	}))
	t.Cleanup(upstream.Close)
	dir := t.TempDir()
	trustedCA := filepath.Join(dir, "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	if err := os.WriteFile(trustedCA, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err := pki.Issue(other); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)

	for _, tt := range []struct {
		name string
		dex  *deployment.DeployedDex
		code int
	}{
		{name: "starting", code: http.StatusServiceUnavailable},
		{name: "untrusted fixture", dex: &deployment.DeployedDex{Endpoint: upstream.URL, CAFile: filepath.Join(other, pki.CA)}, code: http.StatusBadGateway},
		{name: "trusted fixture", dex: &deployment.DeployedDex{Endpoint: upstream.URL, CAFile: trustedCA}, code: http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := &dexRelay{}
			if tt.dex != nil {
				if err := d.attach(tt.dex); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(d.transport.CloseIdleConnections)
			}
			rec := httptest.NewRecorder()
			d.ServeHTTP(rec, req.Clone(t.Context()))
			if rec.Code != tt.code || tt.code == http.StatusOK && rec.Body.String() != discovery {
				t.Fatalf("relay response = %d %q, want status %d", rec.Code, rec.Body, tt.code)
			}
		})
	}
}

func TestUnitRunnerDexRefusesAnEndpointOutsideTheRunner(t *testing.T) {
	t.Parallel()
	d := &dexRelay{}
	err := d.attach(&deployment.DeployedDex{Endpoint: "https://lab-dex.example.invalid:5556"})
	if err == nil {
		t.Fatal("accepted a non-loopback Dex endpoint")
	}
}
