package cloudplatform

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

const testQuickTunnelIssuer = "https://unit-proof.trycloudflare.com"

func TestUnitRunnerDexKeepsTheIssuerAvailableUntilCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cloud worker runner uses a POSIX tunnel process")
	}
	t.Parallel()
	const discovery = "/dex/.well-known/openid-configuration"
	dir := t.TempDir()
	bin := testQuickTunnelExecutable(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dex, err := openRunnerDex(ctx, nil, platform.Run{Directory: dir}, bin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dex.Close(t.Context()); err != nil {
			t.Error(err)
		}
	})
	if dex.Issuer != testQuickTunnelIssuer {
		t.Fatalf("the runner reserved unexpected issuer %q", dex.Issuer)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	endpoint := "http://" + dex.relay.server.Addr + discovery
	assertDexRelay(t, client, endpoint, http.StatusServiceUnavailable)
	if err := dex.relay.attach(nil); !errors.Is(err, ErrStage) {
		t.Fatalf("expected a missing Dex deployment to fail: %v", err)
	}
	if err := dex.relay.attach(&deployment.DeployedDex{Endpoint: testQuickTunnelIssuer}); !errors.Is(err, ErrStage) {
		t.Fatalf("relay accepted a non-loopback target: %v", err)
	}
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != discovery || r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Errorf("issuer request arrived at %s with scheme %q", r.URL.Path, r.Header.Get("X-Forwarded-Proto"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":%q}`, testQuickTunnelIssuer+"/dex")
	}))
	t.Cleanup(origin.Close)
	ca := filepath.Join(dir, "dex-ca.pem")
	if err := dex.relay.attach(&deployment.DeployedDex{Endpoint: origin.URL, CAFile: ca}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("relay accepted an endpoint without a fixture CA: %v", err)
	}
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw})
	if err := os.WriteFile(ca, certificate, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dex.relay.attach(&deployment.DeployedDex{Endpoint: origin.URL, CAFile: ca}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if got, err := tunnel.ReadURL(dex.tunnel); err != nil || got != testQuickTunnelIssuer {
		t.Fatalf("cancelling work stopped the issuer needed by offboarding: %v", err)
	}
	if got := assertDexRelay(t, client, endpoint, http.StatusOK); got != `{"issuer":"`+testQuickTunnelIssuer+`/dex"}` {
		t.Fatalf("Dex discovery through the relay answered %q", got)
	}
	if err := dex.Close(ctx); err != nil {
		t.Fatalf("cleanup did not stop and join the issuer: %v", err)
	}
	if _, err := tunnel.ReadURL(dex.tunnel); !errors.Is(err, tunnel.ErrTunnel) {
		t.Fatalf("cleaned-up tunnel still reported as ready: %v", err)
	}
}

func testQuickTunnelExecutable(t *testing.T) string {
	t.Helper()
	const script = `#!/bin/sh
trap 'exit 0' INT TERM
printf '%s\n' '| ` + testQuickTunnelIssuer + ` |' >&2
while :; do /bin/sleep 1; done
`
	bin := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func assertDexRelay(t *testing.T, client *http.Client, endpoint string, status int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Forwarded-Proto", "http")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status {
		t.Fatalf("relay answered %d, want %d", resp.StatusCode, status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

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
