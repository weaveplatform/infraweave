package registry

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// runFrontSteps serve the registry host where a run's container reaches
// it: an HTTPS reverse proxy on the host's loopback, which
// World.HostPorts puts in the run containers' reach, under httptest's
// certificate for 127.0.0.1. The launchers trust it through
// launcher.ca_file, which hands it to each runner's SSL_CERT_FILE.
// Terraform and OpenTofu take a module source's first part for a host
// only when it holds a dot, which 127.0.0.1 does.
// The tools of init reach it too.
type runFrontSteps struct {
	w    *harness.World
	init *initSteps
	srv  *httptest.Server
}

// frontCA is the run front's certificate among the scenario's fakes',
// which the launchers' ca_file holds.
type frontCA struct{ ca []byte }

func (c frontCA) VCS(context.Context, *harness.World) (map[string]any, []byte, error) {
	return nil, c.ca, nil
}

func (frontCA) Stop() {}

func (s *runFrontSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc,
		`^two infraweave servers, A and B, on one database, behind the registry's HTTPS front that runs reach$`,
		s.servers)
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if s.srv != nil {
			s.srv.Close()
			s.srv = nil
		}
		return ctx, err
	})
}

// servers starts the front, the scenario's two servers with the front as
// their public URL, and then sends the front's requests to each in turn;
// the scenario keeps the front's host as registry.host.
func (s *runFrontSteps) servers(ctx context.Context) error {
	var (
		mu       sync.RWMutex
		upstream []string
		next     atomic.Uint64
	)
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		mu.RLock()
		defer mu.RUnlock()
		pr.SetURL(&url.URL{Scheme: "http", Host: upstream[next.Add(1)%uint64(len(upstream))]})
	}}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.RLock()
		ready := len(upstream) > 0
		mu.RUnlock()
		if !ready {
			http.Error(rw, "the servers are starting", http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(rw, r)
	}))
	s.srv.StartTLS()
	front, err := url.Parse(s.srv.URL)
	if err != nil {
		return err //nolint:wrapcheck // httptest's own URL
	}
	s.w.HostPorts = append(s.w.HostPorts, front.Port())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.srv.Certificate().Raw})
	s.w.Fakes = append(s.w.Fakes, frontCA{ca: ca})
	s.w.IDs["registry.host"] = front.Host
	s.w.IDs[frontOrigin] = s.srv.URL
	s.init.registry, s.init.ca = front.Host, ca
	for range 2 {
		if _, err := s.w.StartServer(ctx, map[string]any{"public_url": s.srv.URL}); err != nil {
			return err //nolint:wrapcheck // names the server
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, srv := range s.w.Servers {
		upstream = append(upstream, srv.API)
	}
	return nil
}
