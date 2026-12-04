package gitlab

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/deps"
)

const (
	defaultPort    = 8443
	dockerBound    = time.Minute
	containerBound = 5 * time.Minute
	adminTokenEnv  = "LAB_TOKEN"
)

// ErrGitLab marks a local GitLab provisioning or cleanup failure.
var ErrGitLab = errors.New("GitLab CE")

// Settings select the Docker CLI and the mapped HTTPS port.
type Settings struct {
	Docker string
	Runner command.Runner
	Env    []string
	Port   uint16
}

// Service owns the Docker container and its run-private inputs.
type Service struct {
	settings  Settings
	owner     string
	name      string
	directory string
	origin    string
	token     string
}

func (*Service) String() string { return "[GitLab lab service]" }

func (*Service) Format(w fmt.State, _ rune) { _, _ = w.Write([]byte("[GitLab lab service]")) }

// New binds a local GitLab service to a run. Construction starts no tools.
func New(r platform.Run, settings Settings) (*Service, error) {
	if err := journal.CheckOwner(r.Owner); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGitLab, err)
	}
	if settings.Docker == "" {
		settings.Docker = "docker"
	}
	if settings.Runner == nil {
		settings.Runner = command.Exec{}
	}
	if settings.Port == 0 {
		settings.Port = defaultPort
	}
	port := strconv.Itoa(int(settings.Port))
	return &Service{
		settings: settings, owner: r.Owner, name: r.Owner + "-gitlab",
		directory: filepath.Join(r.Directory, "gitlab-tls"),
		origin:    "https://" + net.JoinHostPort("localhost", port),
	}, nil
}

// Up starts GitLab under the run label, waits for HTTPS and mints its
// temporary administrator token. Down can remove a partially started run.
func (s *Service) Up(ctx context.Context) error {
	if err := pki.Issue(s.directory); err != nil {
		return fmt.Errorf("%w: %w", ErrGitLab, err)
	}
	port := strconv.Itoa(int(s.settings.Port))
	omnibus := fmt.Sprintf(`external_url '%s'
letsencrypt['enable'] = false
nginx['ssl_certificate'] = '/lab-tls/%s'
nginx['ssl_certificate_key'] = '/lab-tls/%s'
prometheus_monitoring['enable'] = false
registry['enable'] = false
gitlab_kas['enable'] = false
gitlab_rails['usage_ping_enabled'] = false`, s.origin, pki.Certificate, pki.Key)
	_, err := s.docker(ctx, containerBound, nil, "run", "--detach", "--name", s.name,
		"--label", s.ownerFilter(), "--shm-size", "256m",
		"--publish", "127.0.0.1:"+port+":"+port,
		"--mount", "type=bind,src="+s.directory+",dst=/lab-tls,readonly",
		"--env", "GITLAB_OMNIBUS_CONFIG="+omnibus, deps.ImageGitLabCE)
	if err != nil {
		return err
	}
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	return s.mintToken(ctx)
}

func (s *Service) mintToken(ctx context.Context) error {
	// GitLab's set_token accepts a programmatically chosen token of
	// exactly 20 characters. Docker copies its value from the CLI environment.
	var token [10]byte
	if _, err := rand.Read(token[:]); err != nil {
		return fmt.Errorf("%w: generate the administrator token: %w", ErrGitLab, err)
	}
	s.token = hex.EncodeToString(token[:])
	env := s.settings.Env
	if env == nil {
		env = os.Environ()
	}
	env = append(append([]string(nil), env...), adminTokenEnv+"="+s.token)
	_, err := s.docker(ctx, containerBound, env,
		"exec", "--env", adminTokenEnv, s.name, "gitlab-rails", "runner", `
ApplicationSetting.current.update!(allow_local_requests_from_web_hooks_and_services: true)
token = User.find_by_username("root").personal_access_tokens.create!(
  name: "infraweave-lab", scopes: ["api"], expires_at: 2.days.from_now)
token.set_token(ENV.fetch("LAB_TOKEN"))
token.save!`)
	return err
}

// RepositoryEnv returns the fixture's input for Terraform and the seeded
// repositories. The service's outputs supply the integration credential.
func (s *Service) RepositoryEnv() []string {
	ca := filepath.Join(s.directory, pki.CA)
	return []string{
		"TF_VAR_host=" + s.origin, "TF_VAR_ca_file=" + ca,
		"GITLAB_TOKEN=" + s.token, "SEED_USER=oauth2", "SEED_TOKEN=" + s.token,
		"GIT_SSL_CAINFO=" + ca, "INFRAWEAVE_TEST_VCS_CA_FILE=" + ca,
	}
}

// Delivery reads the bridge address the local provider uses for webhooks.
func (s *Service) Delivery(ctx context.Context) (publicURL, listen string, err error) {
	raw, err := s.docker(ctx, dockerBound, nil, "inspect", "--format",
		"{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}", s.name)
	if err != nil {
		return "", "", err
	}
	address := strings.TrimSpace(raw)
	if net.ParseIP(address) == nil {
		return "", "", fmt.Errorf("%w: no Docker bridge gateway", ErrGitLab)
	}
	return "http://" + net.JoinHostPort(address, "8765"), "0.0.0.0:8765", nil
}

// Down removes the labelled GitLab container and verifies its absence.
func (s *Service) Down(ctx context.Context) error {
	id, err := s.container(ctx)
	if err != nil {
		return err
	}
	if id != "" {
		if _, err := s.docker(ctx, dockerBound, nil, "rm", "--force", "--volumes", id); err != nil {
			return err
		}
		if id, err := s.container(ctx); err != nil {
			return err
		} else if id != "" {
			return fmt.Errorf("%w: the owned container is still present", ErrGitLab)
		}
	}
	if err := os.Remove(filepath.Join(s.directory, pki.Key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: remove the private TLS key: %w", ErrGitLab, err)
	}
	return nil
}

func (s *Service) ownerFilter() string { return journal.OwnerLabel + "=" + s.owner }

func (s *Service) container(ctx context.Context) (string, error) {
	out, err := s.docker(ctx, dockerBound, nil, "ps", "--all", "--quiet", "--no-trunc",
		"--filter", "name=^/"+s.name+"$", "--filter", "label="+s.ownerFilter())
	if err != nil {
		return "", err
	}
	ids := strings.Fields(out)
	if len(ids) > 1 {
		return "", fmt.Errorf("%w: more than one container claims the run", ErrGitLab)
	}
	if len(ids) == 0 {
		return "", nil
	}
	if len(ids[0]) != 64 || strings.IndexFunc(ids[0], func(r rune) bool {
		return !strings.ContainsRune("0123456789abcdef", r)
	}) >= 0 {
		return "", fmt.Errorf("%w: Docker returned an invalid container ID", ErrGitLab)
	}
	return ids[0], nil
}

func (s *Service) docker(ctx context.Context, bound time.Duration, env []string, args ...string) (string, error) {
	var out bytes.Buffer
	if env == nil {
		env = s.settings.Env
	}
	err := command.Run(ctx, s.settings.Runner, command.Spec{
		Path: s.settings.Docker, Args: args, Env: env, Stdout: &out, Bound: bound,
	})
	if err != nil {
		return "", fmt.Errorf("%w: docker %s: %w", ErrGitLab, args[0], err)
	}
	return out.String(), nil
}
