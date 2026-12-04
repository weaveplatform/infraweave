package dockerservices

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

const (
	dexHost          = "dex.infraweave.test"
	dexIssuer        = "https://" + dexHost + ":5556"
	deployedBucket   = "infraweave"
	dexConfigFile    = "dex-config.json"
	serverConfigFile = "server-config.json"
	serverKEKFile    = "server-kek"
	onboardingFile   = "onboarding.json"
	offboardingFile  = "offboarding.json"
	keyDirectory     = "keys"
)

var (
	errDeployed = errors.New("deployed Docker suite")
	containerID = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type dexVariables struct {
	Image      string `json:"image"`
	ConfigFile string `json:"config_file"` //nolint:tagliatelle // the root's variable
	Hostname   string `json:"hostname"`
	Issuer     string `json:"issuer"`
}

type serverVariables struct {
	Image      string `json:"image"`
	ConfigFile string `json:"config_file"` //nolint:tagliatelle // the root's variable
}

type serverOutput struct {
	Container string `json:"container"`
	Image     string `json:"image"`
}

type deployedRun struct {
	directory string
	ingress   *ingress
	image     string
	server    *serverOutput
	config    onboard.Config
	record    *onboard.Record
	redactor  evidence.Redactor
	started   bool
}

func (p *Platform) prepareDeployed(ctx context.Context, r platform.Run, vars *Variables) error {
	directory := vars.PKIDirectory
	if err := pki.IssueDeployed(directory, dexHost); err != nil {
		return fmt.Errorf("%w: %w", errDeployed, err)
	}
	front, err := newIngress(ctx, directory)
	if err != nil {
		return err
	}
	d := &deployedRun{directory: r.Directory, ingress: front}
	p.mu.Lock()
	if p.deployed == nil {
		p.deployed = make(map[string]*deployedRun)
	}
	p.deployed[r.Owner] = d
	p.mu.Unlock()
	if err := d.writeConfiguration(directory); err != nil {
		return err
	}
	d.image, err = p.buildServerImage(ctx, r)
	if err != nil {
		return err
	}
	vars.Dex = &dexVariables{
		Image: deps.ImageDex, ConfigFile: filepath.Join(directory, dexConfigFile), Hostname: dexHost, Issuer: dexIssuer,
	}
	vars.Server = &serverVariables{Image: d.image, ConfigFile: filepath.Join(directory, serverConfigFile)}
	return nil
}

func (d *deployedRun) writeConfiguration(dir string) error {
	secrets := onboard.Secrets{
		OperatorID: ulid.Make().String(), OperatorSecret: rand.Text(),
		BreakGlassPassword: rand.Text(), ClientID: "infraweave", ClientSecret: rand.Text(),
		UserEmail: "lab@example.invalid", UserPassword: rand.Text(),
	}
	var breakGlass, dexHash bytes.Buffer
	if err := password.Hash(password.PBKDF2, strings.NewReader(secrets.BreakGlassPassword), &breakGlass); err != nil {
		return fmt.Errorf("%w: break-glass password: %w", errDeployed, err)
	}
	if err := password.Hash(password.Bcrypt, strings.NewReader(secrets.UserPassword), &dexHash); err != nil {
		return fmt.Errorf("%w: Dex password: %w", errDeployed, err)
	}
	secrets.BreakGlassHash = strings.TrimSpace(breakGlass.String())
	d.config = onboard.Config{
		Platform: onboard.Platform{PublicURL: d.ingress.origin, Issuer: dexIssuer},
		Secrets:  secrets,
	}
	dex := map[string]any{
		"issuer": dexIssuer, "storage": map[string]string{"type": "memory"},
		"web": map[string]string{
			"https": "0.0.0.0:5556", "tlsCert": "/etc/dex/tls.crt", "tlsKey": "/etc/dex/tls.key",
		},
		"enablePasswordDB": true,
		"oauth2":           map[string]any{"skipApprovalScreen": true, "passwordConnector": "local"},
		"staticClients": []map[string]any{{
			"id": secrets.ClientID, "secret": secrets.ClientSecret, "name": "infraweave",
			"redirectURIs": []string{d.ingress.origin + "/auth/oidc/callback"},
		}},
		"staticPasswords": []map[string]string{{
			"email": secrets.UserEmail, "hash": strings.TrimSpace(dexHash.String()),
			"username": "lab", "userID": "infraweave-lab-user",
		}},
	}
	operatorHash := sha256.Sum256([]byte(secrets.OperatorSecret))
	server := map[string]any{
		"server": map[string]any{"public_url": d.ingress.origin, "shutdown": map[string]string{"ready_delay": "0s"}},
		"database": map[string]string{ //nolint:gosec // the isolated Terraform PostgreSQL fixture's credentials
			"url": "postgres://infraweave:infraweave@postgres:5432/infraweave?sslmode=disable",
		},
		"secrets": map[string]any{"kek": map[string]any{
			"provider": "local", "local": map[string]string{"key_file": "/etc/infraweave/kek"},
		}},
		"auth": map[string]any{"operator": map[string]any{"keys": []map[string]string{{
			"id": secrets.OperatorID, "secret_sha256": hex.EncodeToString(operatorHash[:]),
		}}}},
		"objectstore": map[string]any{"driver": "s3", "s3": map[string]any{
			"bucket": deployedBucket, "endpoint": "http://objectstore:9000", "path_style": true,
		}},
		"vendors": map[string]string{
			"terraform_index":  "http://127.0.0.1:1/terraform",
			"opentofu_index":   "http://127.0.0.1:1/opentofu",
			"terragrunt_index": "http://127.0.0.1:1/terragrunt",
		},
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return fmt.Errorf("%w: generate server KEK: %w", errDeployed, err)
	}
	kek := base64.StdEncoding.EncodeToString(key[:])
	for _, secret := range []string{secrets.ClientSecret, strings.TrimSpace(dexHash.String()), kek} {
		d.redactor.Secret(secret, "[redacted lab credential]")
	}
	if err := evidence.WritePrivate(filepath.Join(dir, serverKEKFile), []byte(kek)); err != nil {
		return fmt.Errorf("%w: write server KEK: %w", errDeployed, err)
	}
	return errors.Join(journal.WriteJSON(filepath.Join(dir, dexConfigFile), dex), journal.WriteJSON(filepath.Join(dir, serverConfigFile), server))
}

func (p *Platform) deployedFor(owner string) *deployedRun {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.deployed[owner]
}

func (p *Platform) startDeployed(ctx context.Context, r platform.Run, d *deployedRun, s Services) error {
	if s.Server == nil || !containerID.MatchString(s.Server.Container) || s.Server.Image != d.image ||
		s.Dex == nil || s.Dex.Issuer != dexIssuer {
		return fmt.Errorf("%w: server or Dex does not match the deployment inputs", ErrOutput)
	}
	d.server = s.Server
	if err := evidence.Publish(r.Directory, "server-image.json", s.Server, nil); err != nil {
		return fmt.Errorf("server image evidence: %w", err)
	}
	bucket := &deps.ObjectStore{ //nolint:gosec // the isolated RustFS fixture's credentials
		Endpoint: s.ObjectStore.Endpoint, AccessKey: "infraweave", SecretKey: "infraweave-secret",
	}
	if err := bucket.Bucket(ctx, deployedBucket); err != nil {
		return fmt.Errorf("deployed suite object store: %w", err)
	}
	if _, err := p.DockerCommand(ctx, "start", s.Server.Container); err != nil {
		return err
	}
	d.started = true
	raw, err := p.DockerCommand(ctx, "port", s.Server.Container, "8080/tcp")
	if err != nil {
		return err
	}
	address := strings.TrimSpace(string(raw))
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("%w: server API port is not bound on loopback", ErrOutput)
	}
	d.ingress.ready(address)
	issuer, err := url.Parse(s.Dex.Endpoint)
	if err != nil || issuer.Host == "" {
		return fmt.Errorf("%w: Dex has no loopback binding", ErrOutput)
	}
	d.config.IssuerDialAddress = issuer.Host
	pool := x509.NewCertPool()
	for _, file := range []string{filepath.Join(r.Directory, PKIDirectory, pki.ServerCA), s.Dex.CAFile} {
		raw, err := os.ReadFile(file) //nolint:gosec // the run's own CA fixtures
		if err != nil || !pool.AppendCertsFromPEM(raw) {
			return fmt.Errorf("%w: load %s: %w", errDeployed, filepath.Base(file), orEmpty(err))
		}
	}
	d.config.RootCAs = pool
	if r.Progress != nil {
		d.config.Progress = func(step string) { r.Progress.Line(r.Suite.Name, step) }
	}
	readiness, cancel := context.WithTimeout(ctx, ReadyBound)
	defer cancel()
	deadline, _ := readiness.Deadline()
	if err := onboard.WaitReady(readiness, d.config, deadline); err != nil {
		return fmt.Errorf("%w: %w", errDeployed, err)
	}
	keys := filepath.Join(r.Directory, keyDirectory)
	if err := os.Mkdir(keys, 0o700); err != nil {
		return fmt.Errorf("deployed tenant keys: %w", err)
	}
	record, err := onboard.Onboard(ctx, d.config, r.Owner, keys, func(record onboard.Record) error {
		d.record = &record
		return journal.WriteJSON(filepath.Join(r.Directory, onboardingFile), record)
	})
	return errors.Join(err, evidence.Publish(r.Directory, onboard.EvidenceFile, record.Evidence(), nil))
}

func (p *Platform) finishDeployed(ctx context.Context, r platform.Run, d *deployedRun) error {
	var result error
	if d.record != nil {
		offboarding, cancel := context.WithTimeout(ctx, 2*time.Minute)
		absent, err := onboard.Offboard(offboarding, d.config, *d.record)
		cancel()
		result = errors.Join(err, evidence.Publish(r.Directory, offboardingFile, absent, nil))
	}
	if d.started {
		result = errors.Join(result, p.collectServerCoverage(ctx, r.Directory, d.server.Container))
	}
	return errors.Join(result, d.ingress.server.Close())
}

func (p *Platform) collectServerCoverage(ctx context.Context, directory, container string) error {
	// The Go server writes its counters on graceful process exit. Its
	// container's writable layer remains readable until Terraform removes it.
	if _, err := p.DockerCommand(ctx, "stop", "--time", "30", container); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(directory, "server-counters-")
	if err != nil {
		return fmt.Errorf("server coverage: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if _, err := p.DockerCommand(ctx, "cp", container+":/tmp/.", scratch); err != nil {
		return err
	}
	entries, err := os.ReadDir(scratch)
	if err != nil {
		return fmt.Errorf("server coverage: %w", err)
	}
	destination := filepath.Join(directory, "coverage", "server")
	if err := os.MkdirAll(destination, 0o700); err != nil {
		return fmt.Errorf("server coverage: %w", err)
	}
	var metadata, counters bool
	for _, entry := range entries {
		name := entry.Name()
		meta := strings.HasPrefix(name, "covmeta.")
		counter := strings.HasPrefix(name, "covcounters.")
		if !entry.Type().IsRegular() || (!meta && !counter) {
			continue
		}
		if err := os.Rename(filepath.Join(scratch, name), filepath.Join(destination, name)); err != nil {
			return fmt.Errorf("server coverage: %w", err)
		}
		metadata = metadata || meta
		counters = counters || counter
	}
	if !metadata || !counters {
		return fmt.Errorf("%w: server coverage metadata or counters missing", errDeployed)
	}
	return nil
}

func (d *deployedRun) section() deployment.DeployedPlatform {
	section := d.record.PlatformSection(string(suite.PlatformDockerServices), d.ingress.origin, filepath.Join(d.directory, keyDirectory))
	section.CAFile = filepath.Join(d.directory, PKIDirectory, pki.ServerCA)
	return section
}
