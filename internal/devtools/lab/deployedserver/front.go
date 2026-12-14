package deployedserver

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"time"
)

// front is the deployed server's public URL: an HTTPS listener on loopback
// under the certificate the run's CA signs for the server, which proxies
// to the server container's published API port. The server listens on
// plain HTTP, as behind a deployment's ingress, and its public URL must be
// known before its container exists, so the front listens first and
// learns where to proxy once the container has started.
type front struct {
	// URL is the public origin, https://127.0.0.1:<port>.
	URL      string
	server   *http.Server
	ln       net.Listener
	upstream atomic.Pointer[url.URL]
}

// listen starts a front on a free loopback port under the certificate and
// key in certFile and keyFile. Until proxy names the upstream it answers
// 503.
func listen(ctx context.Context, certFile, keyFile string) (*front, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("front certificate: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("front listener: %w", err)
	}
	f := &front{URL: "https://" + ln.Addr().String(), ln: ln}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(f.upstream.Load())
			// The server sees the host its public URL names, and HTTPS, as
			// an ingress forwards them.
			r.Out.Host = r.In.Host
			r.SetXForwarded()
		},
		// Streamed answers reach the client as the server writes them.
		FlushInterval: -1,
	}
	f.server = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f.upstream.Load() == nil {
				http.Error(w, "the server has not started", http.StatusServiceUnavailable)
				return
			}
			proxy.ServeHTTP(w, r)
		}),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() { _ = f.server.ServeTLS(ln, "", "") }()
	return f, nil
}

// proxy sends every later request to the server at address, a host and
// port.
func (f *front) proxy(address string) {
	f.upstream.Store(&url.URL{Scheme: "http", Host: address})
}

// close stops the front and every connection it holds; a front already
// closed stays closed. It closes the listener itself: Server.Close closes
// only listeners Serve has already registered, so a close that beats the
// serving goroutine would return with the port still accepting.
func (f *front) close() {
	_ = f.ln.Close()
	_ = f.server.Close()
}
