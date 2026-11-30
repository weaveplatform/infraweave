package harness

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// frontClient dials the front's listener whatever host a URL names, and
// trusts only the front's CA, so the certificate must name IssuerHost.
func frontClient(t *testing.T, f *IssuerFront) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(f.CA) {
		t.Fatal("the front's CA is no PEM certificate")
	}
	addr := f.ln.Addr().String()
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
}

func TestUnitIssuerFrontServesEachServerInTurnOverTLS(t *testing.T) {
	ctx := t.Context()
	apis := make([]string, 0, 2)
	for _, name := range []string{"a", "b"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, name+" "+r.URL.RequestURI())
		}))
		t.Cleanup(srv.Close)
		u, _ := url.Parse(srv.URL)
		apis = append(apis, u.Host)
	}
	f, err := ReserveIssuerFront(ctx, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(context.WithoutCancel(ctx)) })
	if !strings.HasPrefix(f.URL, "https://"+IssuerHost+":") || f.Host() != strings.TrimPrefix(f.URL, "https://") {
		t.Fatalf("URL %q, host %q", f.URL, f.Host())
	}
	if err := f.Serve(apis); err != nil {
		t.Fatal(err)
	}
	client := frontClient(t, f)
	got := make([]string, 0, 2)
	for range 2 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.URL+"/.well-known/jwks?x=1", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		got = append(got, string(b))
	}
	if got[0] == got[1] || !strings.HasSuffix(got[0], " /.well-known/jwks?x=1") ||
		!strings.HasSuffix(got[1], " /.well-known/jwks?x=1") {
		t.Fatalf("answers %q, want each server once with the path and query kept", got)
	}
}

func TestUnitIssuerFrontRefusesNoUpstreamAndClosesReserved(t *testing.T) {
	f, err := ReserveIssuerFront(t.Context(), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Serve(nil); !errors.Is(err, ErrNoUpstream) {
		t.Fatalf("Serve(nil) = %v, want ErrNoUpstream", err)
	}
	if err := f.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", f.ln.Addr().String()); err == nil {
		t.Fatal("the reserved listener still accepts after Close")
	}
}

func TestUnitIssuerFrontRefusesAnUnreservableAddress(t *testing.T) {
	if _, err := ReserveIssuerFront(t.Context(), "192.0.2.1"); err == nil {
		t.Fatal("reserved a TEST-NET-1 address this host does not hold")
	}
}

func TestUnitBridgeGateway(t *testing.T) {
	for listed, want := range map[string]string{
		"172.17.0.1 ":         "172.17.0.1",
		"fd00::1 172.18.0.1 ": "172.18.0.1",
		"":                    "",
		"fd00::1 not-an-ip ":  "",
	} {
		got, err := bridgeGateway(listed)
		if got != want || (want == "") != errors.Is(err, ErrNoBridgeGateway) {
			t.Errorf("bridgeGateway(%q) = %q, %v; want %q", listed, got, err, want)
		}
	}
}

func TestUnitContainerListenHost(t *testing.T) {
	host, err := ContainerListenHost(t.Context())
	if err != nil {
		t.Skipf("no Docker daemon to inspect: %v", err)
	}
	if net.ParseIP(host).To4() == nil {
		t.Fatalf("ContainerListenHost = %q, want an IPv4 address", host)
	}
}
