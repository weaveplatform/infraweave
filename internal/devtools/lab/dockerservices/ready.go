package dockerservices

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// ReadyBound bounds the wait for every service to answer, including the
// ready does.
const ReadyBound = 90 * time.Second

// Poll is the interval between readiness probes.
const Poll = 250 * time.Millisecond

// The bounds of one probe and of Gitea's administrator bootstrap.
const (
	probeBound     = 2 * time.Second
	pgReadyBound   = 5 * time.Second
	bootstrapBound = 30 * time.Second
)

// The administrator the acceptance suite signs in to Gitea as.
const (
	GiteaAdmin         = "infraweave"
	GiteaAdminPassword = "infraweave-gitea" //nolint:gosec // the lab's fixed Gitea administrator
	giteaAdminEmail    = "infraweave@example.invalid"
)

// ErrNotReady is returned when a service does not answer within the bound.
var ErrNotReady = errors.New("Terraform lab services did not become ready") //nolint:staticcheck,revive // the message names Terraform

// ready waits for the services, then creates Gitea's administrator, its
// output in bootstrap.log.
func (p *Platform) ready(ctx context.Context, r platform.Run, s Services) error {
	if err := p.answering(ctx, s); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(r.Directory, BootstrapLog), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // the run's own log
	if err != nil {
		return fmt.Errorf("gitea bootstrap: %w", err)
	}
	defer func() { _ = log.Close() }()
	if err := command.Run(ctx, p.runner(), command.Spec{
		Path: p.Docker, Args: []string{
			"exec", "--user", "git", s.Gitea.Container, "gitea", "--config", "/data/gitea/conf/app.ini",
			"admin", "user", "create", "--admin", "--username", GiteaAdmin, "--password", GiteaAdminPassword,
			"--email", giteaAdminEmail, "--must-change-password=false",
		},
		Stdout: log, Stderr: log, Bound: bootstrapBound, Label: "gitea admin user create",
	}); err != nil {
		return fmt.Errorf("gitea bootstrap: %w", err)
	}
	if r.Progress != nil {
		r.Progress.Line(r.Suite.Name, "services ready")
	}
	return nil
}

// answering waits for the object store, Gitea, PostgreSQL and Dex when
// present. Every wait shares one deadline.
func (p *Platform) answering(ctx context.Context, s Services) error {
	bound := p.ReadyBound
	if bound <= 0 {
		bound = ReadyBound
	}
	w := wait{deadline: time.Now().Add(bound), bound: bound, interval: p.Poll}
	gitea, err := trusting("gitea", s.Gitea.CAFile)
	if err != nil {
		return err
	}
	defer gitea.CloseIdleConnections()
	for _, target := range []struct {
		url    string
		client *http.Client
	}{
		{s.ObjectStore.Endpoint + deps.ObjectStoreReady, readinessClient(nil)},
		{s.Gitea.URL + "/api/healthz", gitea},
	} {
		if err := w.until(ctx, target.url, func() bool { return answers(ctx, target.client, target.url) }); err != nil {
			return err
		}
	}
	pgReady := func() bool {
		return command.Run(ctx, p.runner(), command.Spec{
			Path: p.Docker, Args: []string{"exec", s.Postgres.Container, "pg_isready", "-U", "infraweave", "-d", "infraweave"},
			Bound: pgReadyBound,
		}) == nil
	}
	if err := w.until(ctx, "PostgreSQL", pgReady); err != nil {
		return err
	}
	if s.Dex != nil {
		return dexReady(ctx, w, s.Dex)
	}
	return nil
}

// dexReady checks that the published TLS port serves the discovery
// document for the same issuer that the server uses on the run's network.
func dexReady(ctx context.Context, w wait, dex *deployment.DeployedDex) error {
	client, err := trusting("dex", dex.CAFile)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	issuer, err := url.Parse(dex.Issuer)
	if err != nil {
		return fmt.Errorf("%w: Dex issuer: %w", ErrOutput, err)
	}
	endpoint, err := url.Parse(dex.Endpoint)
	if err != nil {
		return fmt.Errorf("%w: Dex endpoint: %w", ErrOutput, err)
	}
	discovery := issuer.JoinPath(".well-known/openid-configuration")
	endpoint.Path, endpoint.RawPath = discovery.Path, discovery.RawPath
	probe := endpoint.String()
	return w.until(ctx, "Dex discovery at "+probe, func() bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe, nil)
		if err != nil {
			return false
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		var discovery struct {
			Issuer string `json:"issuer"`
		}
		return resp.StatusCode == http.StatusOK &&
			json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&discovery) == nil &&
			discovery.Issuer == dex.Issuer
	})
}

// wait is the readiness wait every probe shares.
type wait struct {
	deadline        time.Time
	bound, interval time.Duration
}

// until polls ok until it holds, failing naming what once the deadline
// passes or ctx is done.
func (w wait) until(ctx context.Context, what string, ok func() bool) error {
	interval := w.interval
	if interval <= 0 {
		interval = Poll
	}
	for !ok() {
		if !time.Now().Before(w.deadline) {
			return fmt.Errorf("%w: %s within %s", ErrNotReady, what, evidence.Duration(w.bound))
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("%w: %s: %w", ErrNotReady, what, context.Cause(ctx))
		case <-t.C:
		}
	}
	return nil
}

// answers reports whether url answered 200; a refused, reset or slow
// connection is a service still starting.
func answers(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// trusting is a client that trusts only the CA in file.
func trusting(service, file string) (*http.Client, error) {
	pem, err := os.ReadFile(file) //nolint:gosec // the run's own fixture
	if err != nil {
		return nil, fmt.Errorf("%s CA: %w", service, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%w: %s holds no certificate", ErrOutput, file)
	}
	return readinessClient(&http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}), nil
}

// A redirected probe cannot establish that the configured endpoint is ready.
func readinessClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Timeout: probeBound, Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}
