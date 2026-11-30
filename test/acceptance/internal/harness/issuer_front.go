package harness

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/weaveplatform/infraweave/test/deps"
)

// IssuerHost is the name a relying party's container dials the host by:
// Docker Desktop resolves it in every container, and a container started
// with deps.HostGateway resolves it on a Linux daemon too.
const IssuerHost = deps.HostName

// ErrNoBridgeGateway is a Docker daemon whose default bridge network has
// no IPv4 gateway for a listener of the host to bind.
var ErrNoBridgeGateway = errors.New("the Docker bridge network has no IPv4 gateway")

// ContainerListenHost is the IP a listener of this process binds for
// containers that dial IssuerHost. On Linux the daemon is the host's, and
// host-gateway is the default bridge network's gateway, an address of the
// host's own. Elsewhere the daemon runs in a virtual machine, which takes
// IssuerHost's connections to the host's loopback.
func ContainerListenHost(ctx context.Context) (string, error) {
	if runtime.GOOS != "linux" {
		return "127.0.0.1", nil
	}
	out, err := dockerCLI(ctx, nil, "network", "inspect", "--format",
		"{{range .IPAM.Config}}{{.Gateway}} {{end}}", "bridge")
	if err != nil {
		return "", err
	}
	return bridgeGateway(string(out))
}

// bridgeGateway is the first IPv4 address of the gateways docker network
// inspect listed.
func bridgeGateway(listed string) (string, error) {
	for _, gw := range strings.Fields(listed) {
		if ip := net.ParseIP(gw); ip != nil && ip.To4() != nil {
			return gw, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrNoBridgeGateway, strings.TrimSpace(listed))
}

// IssuerFront is a scenario's OIDC federation issuer as relying parties in
// containers reach it: an HTTPS reverse proxy at https://IssuerHost:port,
// under a certificate of its own authority, to the scenario's servers in
// turn. Its listener is bound before the servers start, so their
// auth.federation.issuer can name it, and it serves once they run.
type IssuerFront struct {
	// URL is the issuer, https://IssuerHost:port with no path; CA is the
	// PEM certificate a relying party trusts it by.
	URL string
	CA  []byte
	ln  net.Listener
	srv *http.Server
}

// ReserveIssuerFront binds the front on listen, an IP from
// ContainerListenHost, without serving.
func ReserveIssuerFront(ctx context.Context, listen string) (*IssuerFront, error) {
	cert, err := issuerCertificate()
	if err != nil {
		return nil, err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort(listen, "0"))
	if err != nil {
		return nil, fmt.Errorf("the issuer front's listener: %w", err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return &IssuerFront{
		URL: "https://" + net.JoinHostPort(IssuerHost, port),
		CA:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}),
		ln:  tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}),
	}, nil
}

// issuerCertificate is a self-signed P-256 certificate for IssuerHost,
// which is its own authority: a relying party trusts the one certificate
// as its CA bundle.
func issuerCertificate() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("the issuer front's key: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: "infraweave acceptance issuer"},
		DNSNames: []string{IssuerHost}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("the issuer front's certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// ErrNoUpstream is a front given no server to send requests to.
var ErrNoUpstream = errors.New("no server to front")

// Serve starts sending each request to the next of apis, the host:port of
// each server's API listener, keeping its path and query. A relying party
// that fetches the JWKS twice so reads both replicas' caches.
func (f *IssuerFront) Serve(apis []string) error {
	if len(apis) == 0 {
		return ErrNoUpstream
	}
	var next atomic.Uint64
	upstream := slices.Clone(apis)
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.SetURL(&url.URL{Scheme: "http", Host: upstream[next.Add(1)%uint64(len(upstream))]})
	}}
	f.srv = &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = f.srv.Serve(f.ln) }()
	return nil
}

// Close stops the front, serving or only reserved.
func (f *IssuerFront) Close(ctx context.Context) error {
	if f.srv == nil {
		return f.ln.Close() //nolint:wrapcheck // the listener's own error
	}
	return f.srv.Shutdown(ctx) //nolint:wrapcheck // the server's own error
}

// Host is the issuer's host and port, the prefix of its federation
// tokens' audience when auth.federation.audience is unset.
func (f *IssuerFront) Host() string {
	u, _ := url.Parse(f.URL)
	return u.Host
}
