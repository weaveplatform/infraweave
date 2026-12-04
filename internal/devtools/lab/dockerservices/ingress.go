package dockerservices

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
)

// ingress reserves the server's public origin before Terraform creates
// the containers. Dex and the server both configure that origin before
// Docker allocates the server's private binding.
type ingress struct {
	origin string
	server *http.Server
	proxy  atomic.Pointer[httputil.ReverseProxy]
}

func newIngress(ctx context.Context, directory string) (*ingress, error) {
	certificate, err := tls.LoadX509KeyPair(
		filepath.Join(directory, pki.ServerCertificate),
		filepath.Join(directory, pki.ServerKey),
	)
	if err != nil {
		return nil, fmt.Errorf("server ingress TLS: %w", err)
	}
	var listen net.ListenConfig
	listener, err := listen.Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("server ingress: %w", err)
	}
	in := &ingress{origin: "https://" + listener.Addr().String()}
	in.server = &http.Server{
		Handler:           http.HandlerFunc(in.serve),
		ReadHeaderTimeout: 5 * time.Second,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12},
	}
	go func() { _ = in.server.Serve(tls.NewListener(listener, in.server.TLSConfig)) }()
	return in, nil
}

func (in *ingress) ready(address string) {
	upstream := &url.URL{Scheme: "http", Host: address}
	in.proxy.Store(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(upstream)
		r.Out.Host = r.In.Host
		r.SetXForwarded()
	}})
}

func (in *ingress) serve(w http.ResponseWriter, r *http.Request) {
	if proxy := in.proxy.Load(); proxy != nil {
		proxy.ServeHTTP(w, r)
		return
	}
	http.Error(w, "server is starting", http.StatusServiceUnavailable)
}
