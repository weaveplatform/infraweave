package cloudplatform

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// RunnerDex holds the local services and the public OIDC issuer for a cloud
// run. Keep it open through tenant offboarding, then call Close.
type RunnerDex struct {
	Manifest deployment.Deployment
	Issuer   string

	services *dockerservices.Platform
	localRun platform.Run
	journal  journal.Deployment
	relay    *dexRelay
	tunnel   string
	cancel   context.CancelFunc
	done     chan error
}

// openRunnerDex reserves the public issuer before the platform is applied.
// Its relay waits for Dex until the platform reports its callback origin.
func openRunnerDex(ctx context.Context, services *dockerservices.Platform, r platform.Run, cloudflared string) (_ *RunnerDex, result error) {
	local := r
	local.Directory = filepath.Join(r.Directory, "runner-services")
	if err := os.Mkdir(local.Directory, 0o700); err != nil {
		return nil, fmt.Errorf("create the runner services directory: %w", err)
	}
	d := &RunnerDex{services: services, localRun: local, tunnel: filepath.Join(local.Directory, "dex-tunnel")}
	if err := os.Mkdir(d.tunnel, 0o700); err != nil {
		return nil, fmt.Errorf("create the Dex tunnel directory: %w", err)
	}
	relay, err := newDexRelay(ctx)
	if err != nil {
		return nil, err
	}
	d.relay = relay
	defer func() {
		if result != nil {
			result = errors.Join(result, d.Close(context.WithoutCancel(ctx)))
		}
	}()

	// A timed-out scenario still needs Dex to offboard. Close joins the
	// process before the local services and their TLS files are destroyed.
	tunnelCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	d.cancel = cancel
	cmd, err := tunnel.Process(tunnelCtx, cloudflared, "http://"+relay.server.Addr, d.tunnel)
	if err != nil {
		return nil, fmt.Errorf("configure the Dex tunnel: %w", err)
	}
	d.done = make(chan error, 1)
	go func() { d.done <- tunnel.Run(tunnelCtx, cmd, d.tunnel) }()
	d.Issuer, err = tunnel.URL(ctx, d.tunnel, tunnel.DefaultWait)
	if err != nil {
		return nil, fmt.Errorf("open the Dex tunnel: %w", err)
	}
	return d, nil
}

func (d *RunnerDex) startServices(ctx context.Context, fixture dockerservices.DexFixture) error {
	fixture.Issuer = d.Issuer
	var err error
	d.journal, err = d.services.UpWithDex(ctx, d.localRun, fixture)
	if err != nil {
		return fmt.Errorf("start runner services: %w", err)
	}
	d.Manifest, err = d.services.Attach(ctx, d.journal)
	if err != nil {
		return fmt.Errorf("attach runner services: %w", err)
	}
	if err := d.relay.attach(d.Manifest.Services.Dex); err != nil {
		return err
	}
	if _, err := tunnel.ReadURL(d.tunnel); err != nil {
		return fmt.Errorf("the Dex tunnel ended before the local issuer was ready: %w", err)
	}
	return nil
}

// Close stops the tunnel, closes its loopback listener, and verifies local
// service teardown. Call it after the final work that needs the issuer.
func (d *RunnerDex) Close(ctx context.Context) error {
	var stopErr, servicesErr error
	if d.done != nil {
		stopErr = tunnel.Stop(ctx, d.tunnel)
	}
	if d.cancel != nil {
		d.cancel()
	}
	if d.done != nil {
		stopErr = errors.Join(stopErr, <-d.done)
		d.done = nil
	}
	d.relay.close()
	if d.journal.Owner != "" {
		_, servicesErr = d.services.Down(ctx, d.localRun)
		if servicesErr == nil {
			d.journal = journal.Deployment{}
		}
	}
	return errors.Join(stopErr, servicesErr)
}

// dexRelay is the tunnel's HTTP origin. It serves only the local Dex
// container over TLS and returns 503 until Dex has passed local readiness.
type dexRelay struct {
	server    *http.Server
	proxy     atomic.Pointer[httputil.ReverseProxy]
	transport *http.Transport
}

func newDexRelay(ctx context.Context) (*dexRelay, error) {
	var listen net.ListenConfig
	listener, err := listen.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind the runner Dex relay: %w", err)
	}
	d := &dexRelay{}
	d.server = &http.Server{
		Addr:              listener.Addr().String(),
		Handler:           d,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	go func() { _ = d.server.Serve(listener) }()
	return d, nil
}

func (d *dexRelay) close() {
	_ = d.server.Close()
	if d.transport != nil {
		d.transport.CloseIdleConnections()
	}
}

func (d *dexRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if proxy := d.proxy.Load(); proxy != nil {
		proxy.ServeHTTP(w, r)
		return
	}
	http.Error(w, "identity provider starting", http.StatusServiceUnavailable)
}

func (d *dexRelay) attach(dex *deployment.DeployedDex) error {
	if dex == nil {
		return fmt.Errorf("%w: runner services did not report Dex", ErrStage)
	}
	origin, err := url.Parse(dex.Endpoint)
	if err != nil || !httpsOrigin(dex.Endpoint) || origin.Hostname() != "127.0.0.1" || origin.Port() == "" {
		return fmt.Errorf("%w: the Dex relay requires a loopback HTTPS endpoint", ErrStage)
	}
	pem, err := os.ReadFile(dex.CAFile) //nolint:gosec // the local manifest gives the runner's fixture CA
	if err != nil {
		return fmt.Errorf("read the Dex fixture CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return fmt.Errorf("%w: the Dex fixture CA contains no certificate", ErrStage)
	}
	transport := &http.Transport{
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	d.transport = transport
	d.proxy.Store(&httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(origin)
			r.Out.Header.Set("X-Forwarded-Proto", "https")
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		},
	})
	return nil
}
