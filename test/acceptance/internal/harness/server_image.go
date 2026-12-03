package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/deps"
)

// ServerImage is a container of the server image that
// deploy/infraweave-image/server.Dockerfile builds from the module, on a
// PostgreSQL of its own, behind an HTTPS front, with the tenants
// onboarding creates: what a deployed target reaches, on the host's Docker
// alone.
type ServerImage struct {
	// Target is the deployed target of the server.
	Target *Deployed
	name   string
	image  string
	front  *httptest.Server
}

// serverDockerfile is the server image's recipe, relative to the module.
const serverDockerfile = "deploy/infraweave-image/server.Dockerfile"

// The ports the server image's listeners take by default and EXPOSEs.
const (
	imageAPIPort   = "8080/tcp"
	imageAdminPort = "9090/tcp"
)

// StartServerImage builds the server image from the module at root and
// starts it on a network of its own beside PostgreSQL, writing its
// configuration and the tenants' key files to dir. The front serves the
// server's API over HTTPS under a certificate the target alone trusts, as
// a deployment's ingress does. The tenants are seeded in the server's
// database once it is ready, standing in for onboarding.
func StartServerImage(ctx context.Context, tb testing.TB, root, dir string) (*ServerImage, error) {
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, fmt.Errorf("server image: %w", err)
	}
	s := &ServerImage{name: "infraweave-acceptance-" + hex.EncodeToString(random[:])}
	s.image = "infraweave.test/server:" + s.name
	if err := s.build(ctx, root, dir); err != nil {
		return nil, errors.Join(err, s.Close(ctx))
	}
	if err := s.start(ctx, tb, dir); err != nil {
		return nil, errors.Join(err, s.Close(ctx))
	}
	return s, nil
}

// build builds the server's Linux binary for the daemon's architecture
// and the image around it.
func (s *ServerImage) build(ctx context.Context, root, dir string) error {
	out, err := dockerCLI(ctx, nil, "info", "--format", "{{.Architecture}}")
	if err != nil {
		return err
	}
	arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[strings.TrimSpace(string(out))]
	if arch == "" {
		return fmt.Errorf("%w: %q", ErrDockerArch, strings.TrimSpace(string(out)))
	}
	head := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	head.Dir = root
	commit, err := head.Output()
	if err != nil {
		return fmt.Errorf("the module's commit: %w", err)
	}
	contextDir := filepath.Join(dir, "image")
	bin, err := buildLinux(ctx, root, contextDir, arch, strings.TrimSpace(string(commit)), "./cmd/infraweave")
	if err != nil {
		return err
	}
	if err := os.Rename(bin, filepath.Join(contextDir, "infraweave-linux-"+arch)); err != nil {
		return fmt.Errorf("server image context: %w", err)
	}
	_, err = dockerCLI(ctx, nil, "build", "--quiet", "--build-arg", "TARGETARCH="+arch,
		"--label", LabelScenario+"="+s.name, "--file", filepath.Join(root, serverDockerfile), "--tag", s.image, contextDir)
	return err
}

// start runs PostgreSQL and the server on a network of their own, fronts
// the server's API listener over HTTPS and seeds the tenants.
func (s *ServerImage) start(ctx context.Context, tb testing.TB, dir string) error {
	label := LabelScenario + "=" + s.name
	if _, err := dockerCLI(ctx, nil, "network", "create", "--label", label, s.name); err != nil {
		return err
	}
	var password [16]byte
	if _, err := rand.Read(password[:]); err != nil {
		return fmt.Errorf("server image: %w", err)
	}
	pw := hex.EncodeToString(password[:])
	if _, err := dockerCLI(ctx, nil, "run", "--detach", "--name", s.name+"-db", "--network", s.name, "--label", label,
		"--env", "POSTGRES_PASSWORD="+pw, "--env", "POSTGRES_DB=infraweave", deps.ImagePostgres); err != nil {
		return err
	}
	if err := deps.Eventually(ctx, "the server image's PostgreSQL to accept connections", func(ctx context.Context) (bool, error) {
		_, err := dockerCLI(ctx, nil, "exec", s.name+"-db", "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "infraweave")
		return err == nil, nil
	}); err != nil {
		return err
	}
	var upstream url.URL
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(&upstream)
		r.Out.Host = r.In.Host
	}}
	s.front = httptest.NewUnstartedServer(proxy)
	s.front.StartTLS()
	config, err := json.Marshal(map[string]any{
		"server":      map[string]any{"public_url": s.front.URL, "shutdown": map[string]any{"ready_delay": "0s"}},
		"database":    map[string]any{"url": "postgres://postgres:" + pw + "@" + s.name + "-db:5432/infraweave?sslmode=disable"},
		"secrets":     SecretsWith(nil),
		"objectstore": map[string]any{"driver": "fs", "fs": map[string]any{"root": "/tmp/objects", "url": s.front.URL}},
		"vendors": map[string]any{
			"terraform_index": "http://127.0.0.1:1/terraform", "opentofu_index": "http://127.0.0.1:1/opentofu",
			"terragrunt_index": "http://127.0.0.1:1/terragrunt",
		},
	})
	if err != nil {
		return fmt.Errorf("server image configuration: %w", err)
	}
	// The server runs as an unprivileged user of the image, so its
	// configuration, which holds no secret, is readable by anyone.
	configDir := filepath.Join(dir, "config")
	if err := os.MkdirAll(configDir, 0o755); err != nil { //nolint:gosec // see above
		return fmt.Errorf("server image configuration: %w", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "infraweave.yaml"), config, 0o644); err != nil { //nolint:gosec // see above
		return fmt.Errorf("server image configuration: %w", err)
	}
	if err := os.Chmod(configDir, 0o755); err != nil { //nolint:gosec // see above
		return fmt.Errorf("server image configuration: %w", err)
	}
	if _, err := dockerCLI(ctx, nil, "run", "--detach", "--name", s.name, "--network", s.name, "--label", label,
		"--read-only", "--tmpfs", "/tmp", "--volume", configDir+":/etc/infraweave:ro",
		"--env", "INFRAWEAVE_SECRETS_KEK="+deps.KEK,
		"--publish", "127.0.0.1::"+imageAPIPort, "--publish", "127.0.0.1::"+imageAdminPort,
		s.image, "--config", "/etc/infraweave/infraweave.yaml"); err != nil {
		return err
	}
	api, err := s.port(ctx, imageAPIPort)
	if err != nil {
		return err
	}
	admin, err := s.port(ctx, imageAdminPort)
	if err != nil {
		return err
	}
	upstream = url.URL{Scheme: "http", Host: api}
	if err := deps.Eventually(ctx, "/readyz on the server image's admin listener", func(ctx context.Context) (bool, error) {
		return s.ready(ctx, "http://"+admin+"/readyz")
	}); err != nil {
		return err
	}
	return s.onboard(ctx, tb, dir)
}

// port is the host address the container publishes its port on.
func (s *ServerImage) port(ctx context.Context, port string) (string, error) {
	out, err := dockerCLI(ctx, nil, "port", s.name, port)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(out)) {
		if host, p, err := net.SplitHostPort(strings.TrimSpace(line)); err == nil && net.ParseIP(host).IsLoopback() {
			return net.JoinHostPort(host, p), nil
		}
	}
	return "", fmt.Errorf("%w: the server image publishes %s nowhere on loopback: %s", ErrExited, port, out)
}

// ready reports whether the server answers 200 at u, and fails once its
// container has exited.
func (s *ServerImage) ready(ctx context.Context, u string) (bool, error) {
	state, err := dockerCLI(ctx, nil, "inspect", "--format", "{{.State.Running}}", s.name)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(state)) != "true" {
		logs, _ := dockerCLI(ctx, nil, "logs", "--tail", "50", s.name)
		return false, fmt.Errorf("%w %w: the server image: %s", deps.ErrPermanent, ErrExited, logs)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, fmt.Errorf("readyz: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, nil
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

// onboard seeds the tenants in the server's database, writes their key
// files to dir and makes the target, which trusts the front's certificate.
func (s *ServerImage) onboard(ctx context.Context, tb testing.TB, dir string) error {
	db := imageDatabase{container: s.name + "-db"}
	files := map[string]string{}
	for name, t := range Tenants {
		if err := t.Seed(ctx, db); err != nil {
			return fmt.Errorf("seed the %s tenant: %w", name, err)
		}
		key, err := json.Marshal(map[string]string{"id": t.Key, "secret": t.Secret()})
		if err != nil {
			return fmt.Errorf("the %s tenant's key file: %w", name, err)
		}
		file := filepath.Join(dir, tenantName(name)+".json")
		files[tenantName(name)] = file
		if err := os.WriteFile(file, key, 0o600); err != nil {
			return fmt.Errorf("the %s tenant's key file: %w", name, err)
		}
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.front.Certificate().Raw})
	var err error
	s.Target, err = NewDeployed(tb, s.front.URL, ca, files)
	return err
}

// Count runs sql, which selects one number, in the server's database.
func (s *ServerImage) Count(ctx context.Context, sql string) (string, error) {
	out, err := imageDatabase{container: s.name + "-db"}.Query(ctx, sql)
	return strings.TrimSpace(out), err
}

// Close removes the containers, the network and the image.
func (s *ServerImage) Close(ctx context.Context) error {
	if s.front != nil {
		s.front.Close()
	}
	var err error
	if _, rmErr := dockerCLI(ctx, nil, "rm", "--force", "--volumes", s.name, s.name+"-db"); rmErr != nil &&
		!strings.Contains(rmErr.Error(), "No such container") {
		err = rmErr
	}
	if _, rmErr := dockerCLI(ctx, nil, "network", "rm", s.name); rmErr != nil && !strings.Contains(rmErr.Error(), "not found") {
		err = errors.Join(err, rmErr)
	}
	if _, rmErr := dockerCLI(ctx, nil, "image", "rm", "--force", s.image); rmErr != nil &&
		!strings.Contains(rmErr.Error(), "No such image") {
		err = errors.Join(err, rmErr)
	}
	return err
}

// imageDatabase is the server image's database, reached through psql in
// its PostgreSQL container.
type imageDatabase struct{ container string }

func (d imageDatabase) Query(ctx context.Context, sql string) (string, error) {
	out, err := dockerCLI(ctx, strings.NewReader(sql), "exec", "--interactive", d.container,
		"psql", "-U", "postgres", "-d", "infraweave", "-v", "ON_ERROR_STOP=1", "-qtA")
	return string(out), err
}
