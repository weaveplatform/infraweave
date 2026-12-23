package managedcloudplatform

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/deployedserver"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/deps"
)

// The run directory's entries the identity provider keeps: the quick
// tunnel's session, and the services root's run, whose journal records
// Dex's issuer and whose readiness.json records that the root was applied.
const (
	TunnelDirectory   = "tunnel"
	ServicesDirectory = "services"
	// DexSecretsFile, in the services directory, holds Dex's client
	// secret and the test user's bcrypt hash.
	DexSecretsFile = "dex.json"
)

// discoveryPath is where an OpenID Connect issuer serves its discovery
// document.
const discoveryPath = "/.well-known/openid-configuration"

// ErrIdentityProvider is returned when the runner's Dex cannot be started
// behind the run's tunnel, or no longer answers through it.
var ErrIdentityProvider = errors.New("the runner's identity provider")

// Tunnel opens the run's public URL to a loopback origin.
type Tunnel interface {
	// Open opens a tunnel to origin with its session in directory, and
	// returns its public URL and what stops it.
	Open(ctx context.Context, directory, origin string) (public string, stop func(context.Context) error, err error)
}

var _ Tunnel = tunnel.Quick{}

// IdentityProvider is the runner's Dex, which a cloud deployment and
// onboarding on the runner both sign the test user in through, at Issuer:
// the public URL of the run's tunnel. A quick tunnel's URL changes when
// its process restarts and the deployment trusts one issuer for its
// life, so a tunnel that stops answering fails the run.
type IdentityProvider struct {
	// Issuer is the tunnel's public URL, which Dex names as its issuer.
	Issuer string

	client *http.Client
	front  *dexFront
	mu     sync.Mutex
	stop   func(context.Context) error
}

// startIdentityProvider starts Dex on the runner behind the run's tunnel.
// The tunnel's URL is Dex's issuer, and a quick tunnel's URL is known only
// once it opens, so the tunnel opens first, to a loopback front that
// answers 503 until Dex exists, and is proved to reach it; then the services root applies Dex with
// that issuer, the front proxies to Dex, and the issuer's discovery
// document is read through the tunnel, as the cloud deployment reads it.
// On a failure the tunnel and the front are stopped; the services root,
// once its journal is written, is left to the run's teardown.
func (p *Platform) startIdentityProvider(ctx context.Context, r testinfrastructure.Run, secrets localdockerservices.DexSecrets, redirectURI string) (*IdentityProvider, error) {
	front, err := listenDexFront(ctx)
	if err != nil {
		return nil, err
	}
	directory := filepath.Join(r.Directory, TunnelDirectory)
	if err := mkdirPrivate(directory); err != nil {
		front.close()
		return nil, fmt.Errorf("%w: %w", ErrIdentityProvider, err)
	}
	issuer, stop, err := p.openTunnel(ctx, r, directory, front)
	if err != nil {
		front.close()
		return nil, err
	}
	idp := &IdentityProvider{Issuer: issuer, client: p.client(), front: front, stop: stop}
	failed := func(err error) (*IdentityProvider, error) {
		return nil, errors.Join(err, idp.Stop(context.WithoutCancel(ctx)))
	}
	sr := testinfrastructure.Run{
		Suite: r.Suite, Platform: r.Platform, Directory: filepath.Join(r.Directory, ServicesDirectory),
		Owner: r.Owner, Progress: r.Progress,
	}
	if err := mkdirPrivate(sr.Directory); err != nil {
		return failed(fmt.Errorf("%w: %w", ErrIdentityProvider, err))
	}
	services := p.services()
	services.IdentityProvider = dexInputs{issuer: issuer, redirectURI: redirectURI, secrets: secrets}
	j, err := services.Up(ctx, sr)
	if err != nil {
		return failed(fmt.Errorf("%w: %w", ErrIdentityProvider, err))
	}
	m, err := services.Attach(ctx, sr, j)
	if err != nil {
		return failed(fmt.Errorf("%w: %w", ErrIdentityProvider, err))
	}
	p.attach(r.Owner, *m.Services)
	if err := front.proxy(m.Services.Dex.Endpoint, filepath.Join(sr.Directory, localdockerservices.PKIDirectory, pki.CA)); err != nil {
		return failed(err)
	}
	line(r, "waiting for Dex's discovery document through the tunnel")
	if err := idp.await(ctx, p.discoveryBound(), p.poll()); err != nil {
		return failed(err)
	}
	line(r, "Dex answers at the tunnel's issuer")
	return idp, nil
}

// openTunnel opens the quick tunnel to front and proves that it carries a
// request there, returning its public URL and what stops it. Nothing holds
// the URL yet, so a tunnel that is not reached within its bound is stopped
// and another opened, up to TunnelAttempts tunnels; the evidence keeps
// cloudflared's log of each one given up.
func (p *Platform) openTunnel(ctx context.Context, r testinfrastructure.Run, directory string, front *dexFront) (string, func(context.Context) error, error) {
	var failures []error
	for attempt := 1; ; attempt++ {
		line(r, "opening the quick tunnel for Dex")
		public, stop, err := p.tunnel().Open(ctx, directory, front.origin)
		if err != nil {
			failures = append(failures, err)
			return "", nil, fmt.Errorf("%w: the quick tunnel did not open: %w", ErrIdentityProvider, errors.Join(failures...))
		}
		line(r, "waiting for the quick tunnel to resolve publicly and reach the runner")
		err = p.reached(ctx, public, front.answer)
		if err == nil {
			return public, stop, nil
		}
		if log, logErr := tunnel.ReadLog(directory); logErr == nil {
			// The log explains the failure; without it the error still stands.
			_ = evidence.Publish(r.Directory, fmt.Sprintf("cloudflared-%d.log", attempt), log, nil)
		}
		failures = append(failures, err)
		stopErr := stop(context.WithoutCancel(ctx))
		if stopErr != nil || attempt == TunnelAttempts || ctx.Err() != nil {
			return "", nil, fmt.Errorf("%w: no quick tunnel of %d reached the runner: %w", ErrIdentityProvider, attempt, errors.Join(append(failures, stopErr)...))
		}
		// A directory holds one session.
		if err := errors.Join(os.RemoveAll(directory), mkdirPrivate(directory)); err != nil {
			return "", nil, fmt.Errorf("%w: %w", ErrIdentityProvider, errors.Join(append(failures, err)...))
		}
		line(r, fmt.Sprintf("quick tunnel %d of %d was not reached; opening another", attempt, TunnelAttempts))
	}
}

// dexInputs is the services root's IdentityProvider: it writes Dex's
// secrets file and sets the dex variable with the tunnel's issuer.
type dexInputs struct {
	issuer, redirectURI string
	secrets             localdockerservices.DexSecrets
}

func (d dexInputs) Prepare(_ context.Context, r testinfrastructure.Run, v *localdockerservices.Variables) error {
	file := filepath.Join(r.Directory, DexSecretsFile)
	// A struct of strings always encodes.
	raw, _ := json.Marshal(d.secrets) //nolint:gosec // the private file Dex's configuration reads
	if err := evidence.WritePrivate(file, raw); err != nil {
		return err //nolint:wrapcheck // names the file
	}
	v.Dex = &localdockerservices.DexVariables{
		Image: deps.ImageDex, Issuer: d.issuer, ClientID: deployedserver.DexClientID,
		RedirectURI: d.redirectURI, UserEmail: deployedserver.DexUser, SecretsFile: file,
	}
	return nil
}

// Healthy reads the issuer's discovery document through the tunnel once,
// failing when it does not answer with the issuer.
func (i *IdentityProvider) Healthy(ctx context.Context) error {
	return i.discover(ctx)
}

// Stop stops the tunnel, then the front. Stopping twice does nothing more.
func (i *IdentityProvider) Stop(ctx context.Context) error {
	i.mu.Lock()
	stop := i.stop
	i.stop = nil
	i.mu.Unlock()
	if stop == nil {
		return nil
	}
	err := stop(ctx)
	i.front.close()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrIdentityProvider, err)
	}
	return nil
}

// await repeats discover until it succeeds, failing with its last error
// once bound has passed.
func (i *IdentityProvider) await(ctx context.Context, bound, poll time.Duration) error {
	deadline := time.Now().Add(bound)
	for {
		err := i.discover(ctx)
		if err == nil {
			return nil
		}
		if !time.Now().Add(poll).Before(deadline) {
			return fmt.Errorf("%w within %s", err, evidence.Duration(bound))
		}
		t := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("%w: %w", err, context.Cause(ctx))
		case <-t.C:
		}
	}
}

// discover reads the issuer's discovery document, requiring 200 and the
// issuer itself as the document's issuer.
func (i *IdentityProvider) discover(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.Issuer+discoveryPath, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrIdentityProvider, err)
	}
	resp, err := i.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: discovery through the tunnel: %w", ErrIdentityProvider, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("%w: discovery through the tunnel answered %d", ErrIdentityProvider, resp.StatusCode)
	}
	var doc struct {
		Issuer string `json:"issuer"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return fmt.Errorf("%w: discovery through the tunnel: %w", ErrIdentityProvider, err)
	}
	if doc.Issuer != i.Issuer {
		return fmt.Errorf("%w: discovery through the tunnel names issuer %q, not the tunnel's", ErrIdentityProvider, doc.Issuer)
	}
	return nil
}

// dexFront is the tunnel's origin: a plain HTTP listener on loopback, as
// cloudflared's origin must be, that proxies to Dex's HTTPS port and
// verifies Dex's certificate against the run's CA. The tunnel opens
// before Dex exists, so the front listens first, answers 503, and learns
// where to proxy once the services root has applied Dex.
type dexFront struct {
	// origin is http://127.0.0.1:<port>.
	origin  string
	server  *http.Server
	handler atomic.Pointer[http.Handler]
}

// listenDexFront starts a front on a free loopback port.
func listenDexFront(ctx context.Context) (*dexFront, error) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("%w: front listener: %w", ErrIdentityProvider, err)
	}
	f := &dexFront{origin: "http://" + ln.Addr().String()}
	f.server = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handler := f.handler.Load()
			if handler == nil {
				http.Error(w, "Dex has not started", http.StatusServiceUnavailable)
				return
			}
			(*handler).ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() { _ = f.server.Serve(ln) }()
	return f, nil
}

// answer answers every later request with h.
func (f *dexFront) answer(h http.Handler) { f.handler.Store(&h) }

// proxy sends every later request to Dex at endpoint, an HTTPS origin
// whose certificate the CA in caFile signs.
func (f *dexFront) proxy(endpoint, caFile string) error {
	target, err := url.Parse(endpoint)
	if err != nil || target.Scheme != "https" || target.Host == "" {
		return fmt.Errorf("%w: Dex's endpoint %q is no HTTPS origin", ErrIdentityProvider, endpoint)
	}
	pem, err := os.ReadFile(caFile) //nolint:gosec // the run's own CA
	if err != nil {
		return fmt.Errorf("%w: the run's CA: %w", ErrIdentityProvider, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return fmt.Errorf("%w: the run's CA %s holds no certificate", ErrIdentityProvider, caFile)
	}
	f.answer(&httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.SetXForwarded()
		},
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		},
	})
	return nil
}

// close stops the front and every connection it holds.
func (f *dexFront) close() { _ = f.server.Close() }

func line(r testinfrastructure.Run, message string) {
	if r.Progress != nil {
		r.Progress.Line(r.Suite.ID(), "identity provider: "+message)
	}
}
