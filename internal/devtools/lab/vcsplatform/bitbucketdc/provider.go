package bitbucketdc

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/localcontainer"
	"github.com/weaveplatform/infraweave/test/deps"
)

const (
	defaultPort = 7990
	keystore    = "bitbucket.p12"
)

var errBitbucket = errors.New("Bitbucket Data Center") //nolint:staticcheck // the provider's name is a proper noun

// Settings are the local executables and the fixture's licensed input.
type Settings struct {
	Docker, License string
	Runner          command.Runner
	Env             []string
	Port            uint16
}

// Provider owns a Bitbucket instance, its certificate and administrator.
type Provider struct {
	*localcontainer.Container
	settings  Settings
	directory string
	origin    string
	password  string
}

// New binds the fixture to the run owner without starting it.
func New(r platform.Run, s Settings) (*Provider, error) {
	container, err := localcontainer.New(r.Owner, "bitbucket", s.Docker, s.Runner)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBitbucket, err)
	}
	if s.Runner == nil {
		s.Runner = command.Exec{}
	}
	if s.Env == nil {
		s.Env = os.Environ()
	}
	if s.Port == 0 {
		s.Port = defaultPort
	}
	port := strconv.Itoa(int(s.Port))
	return &Provider{
		Container: container, settings: s, directory: filepath.Join(r.Directory, "bitbucket-tls"),
		origin: "https://" + net.JoinHostPort("localhost", port),
	}, nil
}

// Check verifies the pinned image's keystore tool is present.
func (p *Provider) Check(ctx context.Context) error {
	if err := command.Run(ctx, p.settings.Runner, command.Spec{Path: "openssl", Args: []string{"version"}, Bound: 15 * time.Second}); err != nil {
		return fmt.Errorf("%w: check OpenSSL: %w", errBitbucket, err)
	}
	return nil
}

// Up starts the owned container with a run-private TLS key and licence.
func (p *Provider) Up(ctx context.Context) error {
	if err := pki.Issue(p.directory); err != nil {
		return fmt.Errorf("issue Bitbucket Data Center TLS: %w", err)
	}
	p.password = rand.Text()
	pass := rand.Text()
	store := filepath.Join(p.directory, keystore)
	env := append(append([]string(nil), p.settings.Env...), "VCS_KEYSTORE_PASSWORD="+pass)
	if err := command.Run(ctx, p.settings.Runner, command.Spec{
		Path: "openssl", Env: env, Bound: 15 * time.Second,
		Args: []string{
			"pkcs12", "-export", "-name", "bitbucket", "-inkey", filepath.Join(p.directory, pki.Key),
			"-in", filepath.Join(p.directory, pki.Certificate), "-certfile", filepath.Join(p.directory, pki.CA),
			"-out", store, "-passout", "env:VCS_KEYSTORE_PASSWORD",
		},
	}); err != nil {
		return fmt.Errorf("encode Bitbucket TLS keystore: %w", err)
	}
	// The container's service user must read the individually mounted file.
	// The containing host directory remains private to this invocation.
	if err := os.Chmod(store, 0o644); err != nil { //nolint:gosec // private directory with an encrypted keystore
		return fmt.Errorf("make Bitbucket TLS keystore readable by the service: %w", err)
	}
	env = append(append([]string(nil), p.settings.Env...), "SERVER_SSL_KEY_STORE_PASSWORD="+pass,
		"SERVER_SSL_KEY_PASSWORD="+pass, "SETUP_LICENSE="+p.settings.License, "SETUP_SYSADMIN_PASSWORD="+p.password)
	port := strconv.Itoa(int(p.settings.Port))
	if err := p.Container.Up(ctx, env, "--publish", "127.0.0.1:"+port+":7990",
		"--mount", "type=bind,src="+store+",dst=/opt/lab.p12,readonly",
		"--env", "SERVER_SSL_ENABLED=true", "--env", "SERVER_SSL_KEY_STORE=/opt/lab.p12",
		"--env", "SERVER_SSL_KEY_STORE_TYPE=PKCS12", "--env", "SERVER_SSL_KEY_ALIAS=bitbucket",
		"--env", "SERVER_SSL_KEY_STORE_PASSWORD", "--env", "SERVER_SSL_KEY_PASSWORD",
		"--env", "SEARCH_ENABLED=false", "--env", "SETUP_DISPLAYNAME=infraweave lab", "--env", "SETUP_BASEURL="+p.origin,
		"--env", "SETUP_LICENSE", "--env", "SETUP_SYSADMIN_USERNAME=admin", "--env", "SETUP_SYSADMIN_PASSWORD",
		"--env", "SETUP_SYSADMIN_DISPLAYNAME=infraweave lab", "--env", "SETUP_SYSADMIN_EMAILADDRESS=lab@infraweave.invalid",
		deps.ImageBitbucketDC,
	); err != nil {
		return fmt.Errorf("%w: %w", errBitbucket, err)
	}
	return p.ready(ctx)
}

func (p *Provider) ready(ctx context.Context) error {
	ca, err := os.ReadFile(filepath.Join(p.directory, pki.CA)) //nolint:gosec // this run issued the fixture's CA
	if err != nil {
		return fmt.Errorf("read Bitbucket Data Center CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return fmt.Errorf("%w: CA holds no certificate", errBitbucket)
	}
	client := &http.Client{
		Timeout:       3 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	bounded, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return waitRunning(bounded, client, p.origin+"/status", 5*time.Second)
}

func waitRunning(ctx context.Context, client *http.Client, endpoint string, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return fmt.Errorf("create Bitbucket Data Center readiness request: %w", err)
		}
		if response, err := client.Do(request); err == nil {
			var status struct {
				State string `json:"state"`
			}
			decodeErr := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&status)
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK && decodeErr == nil && status.State == "RUNNING" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: did not reach RUNNING: %w", errBitbucket, context.Cause(ctx))
		case <-ticker.C:
		}
	}
}

// RepositoryEnv supplies the Terraform credentials and CA for this instance.
func (p *Provider) RepositoryEnv() []string {
	ca := filepath.Join(p.directory, pki.CA)
	return []string{
		"TF_VAR_host=" + p.origin, "TF_VAR_ca_file=" + ca,
		"TF_VAR_admin_password=" + p.password, "SEED_USER=admin", "SEED_TOKEN=" + p.password,
		"GIT_SSL_CAINFO=" + ca, "INFRAWEAVE_TEST_VCS_CA_FILE=" + ca,
	}
}

// Down removes the fixture and its TLS secrets after Docker readback.
func (p *Provider) Down(ctx context.Context) error {
	if err := p.Container.Down(ctx); err != nil {
		return fmt.Errorf("%w: %w", errBitbucket, err)
	}
	for _, file := range []string{pki.Key, keystore} {
		if err := os.Remove(filepath.Join(p.directory, file)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove Bitbucket Data Center TLS input: %w", err)
		}
	}
	return nil
}
