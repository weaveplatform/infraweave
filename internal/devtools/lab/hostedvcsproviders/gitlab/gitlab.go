package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/test/deps"
)

// Host is where the container serves GitLab: its external URL, which
// its certificate names and its clone URLs carry.
const Host = "https://localhost:8443"

// The container's start: GitLab's first start takes several minutes.
const (
	readyBound    = 15 * time.Minute
	readyInterval = 5 * time.Second
)

// The files Start keeps in the provider's directory.
const (
	pkiDirectory = "gitlab-pki"
	bundleFile   = "gitlab-bundle.pem"
	accessFile   = "gitlab-token.json"
)

// omnibus configures the container: the run's certificate, and the
// services a run never calls turned off, which shortens the start.
const omnibus = `external_url '` + Host + `'
letsencrypt['enable'] = false
nginx['ssl_certificate'] = '/lab-ssl/cert.pem'
nginx['ssl_certificate_key'] = '/lab-ssl/key.pem'
prometheus_monitoring['enable'] = false
registry['enable'] = false
gitlab_kas['enable'] = false
gitlab_rails['usage_ping_enabled'] = false`

// grant lets the container's hooks reach the runner and makes the
// administrator's token the run made, which it reads from LAB_TOKEN.
//
// GitLab reads the local-request allowance from the application_settings
// row alone: no gitlab.rb setting allows an address. Each Puma and Sidekiq
// process keeps the row in memory for application_settings_cache_seconds,
// and the grant runs in a process of its own, which clears only its own
// copy. A process that read the row before the grant refuses hooks to the
// runner's address until its copy expires, and GitLab never retries a
// refused delivery. So Start restarts Puma and Sidekiq after the grant:
// a process started after the grant has only ever read the allowance as
// granted, and rereads the row, never defaults, when its copy expires.
const grant = `ApplicationSetting.current.update!(allow_local_requests_from_web_hooks_and_services: true)
t = User.find_by_username("root").personal_access_tokens.create!(
  name: "infraweave-lab", scopes: ["api"], expires_at: 2.days.from_now)
t.set_token(ENV.fetch("LAB_TOKEN"))
t.save!`

// ErrStart is returned for a container that does not start.
var ErrStart = errors.New("GitLab did not start")

// Provider is GitLab Community Edition in a container the run starts:
// GitLab.com offers group and project access tokens on paid tiers alone,
// and a self-managed instance on every tier. It serves Host under a
// certificate the run issues, with an administrator's token the run
// makes, and its hooks reach the run over the Docker bridge. A run
// attached to a cloud deployment reaches its Attached form instead.
type Provider struct {
	// Image is the container's image; empty is test/deps' pin.
	Image string
	// Host is where GitLab answers the runner; empty is Host.
	Host string
	// HostedAPI is the API of the attached form; empty is GitLabCom.
	HostedAPI string
}

var (
	_ hostedvcsproviders.Provider = Provider{}
	_ hostedvcsproviders.Bridged  = Provider{}
)

// Spec is GitLab's: it needs no prerequisite, since the run makes every
// credential.
func (Provider) Spec() hostedvcsproviders.Spec {
	return hostedvcsproviders.Spec{Name: "gitlab", Adapter: "gitlab", Test: "TestE2EGitLabSourceContract", Delivery: hostedvcsproviders.Bridge}
}

func (p Provider) host() string {
	if p.Host != "" {
		return p.Host
	}
	return Host
}

func (p Provider) image() string {
	if p.Image != "" {
		return p.Image
	}
	return deps.ImageGitLabCE
}

// Container is the run's GitLab container.
func (Provider) Container(h hostedvcsproviders.Host) string {
	return hostedvcsproviders.ContainerName(h.Owner, "gitlab")
}

// Check checks nothing: the Docker services' preflight checks Docker.
func (Provider) Check(context.Context, hostedvcsproviders.Host) error { return nil }

func ca(h hostedvcsproviders.Host) string { return filepath.Join(h.Directory, pkiDirectory, pki.CA) }

// Start issues the run's certificate, starts the container, waits for
// its sign-in page, grants the hooks the runner's address, makes the
// administrator's token, and restarts Puma and Sidekiq so that every
// process serving the run reads the grant.
func (p Provider) Start(ctx context.Context, h hostedvcsproviders.Host) error {
	if err := pki.Issue(filepath.Join(h.Directory, pkiDirectory)); err != nil {
		return fmt.Errorf("%w: %w", ErrStart, err)
	}
	if err := hostedvcsproviders.Bundle(h.Getenv, ca(h), filepath.Join(h.Directory, bundleFile)); err != nil {
		return err
	}
	mount, err := hostedvcsproviders.Mounted(h.Directory, map[string]string{
		filepath.Join(h.Directory, pkiDirectory, pki.Certificate): "cert.pem",
		filepath.Join(h.Directory, pkiDirectory, pki.Key):         "key.pem",
	})
	if err != nil {
		return err
	}
	token := hostedvcsproviders.Token(10)
	h.Secret(token)
	if err := journal.WriteJSON(filepath.Join(h.Directory, accessFile), map[string]string{"token": token}); err != nil {
		return fmt.Errorf("%w: %w", ErrStart, err)
	}
	u, err := url.Parse(Host)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStart, err)
	}
	name := p.Container(h)
	if err := hostedvcsproviders.RunContainer(ctx, h, name, p.image(), []string{"GITLAB_OMNIBUS_CONFIG=" + omnibus},
		"-p", "127.0.0.1:"+u.Port()+":"+u.Port(), "--shm-size", "256m", "-v", mount+":/lab-ssl:ro",
		"-e", "GITLAB_OMNIBUS_CONFIG"); err != nil {
		return err
	}
	th, err := hostedvcsproviders.Trusting(h, ca(h))
	if err != nil {
		return err
	}
	if err := p.signIn(ctx, h, th, name); err != nil {
		return err
	}
	if err := hostedvcsproviders.Docker(ctx, h, readyBound, nil, []string{"LAB_TOKEN=" + token},
		"exec", "-e", "LAB_TOKEN", name, "gitlab-rails", "runner", grant); err != nil {
		return err
	}
	// gitlab-ctl restart acts on its first service alone.
	for _, service := range []string{"puma", "sidekiq"} {
		err := hostedvcsproviders.Docker(ctx, h, readyBound, nil, nil,
			"exec", name, "gitlab-ctl", "restart", service)
		if err != nil && !restartTimedOut(err) {
			return err
		}
	}
	return p.signIn(ctx, h, th, name)
}

// restartTimedOut reports whether err is a gitlab-ctl restart that exited
// non-zero because runit's wait for the service timed out. runit prints
// "timeout: run: <service>: (pid N) Ns, got TERM" and exits 1, and the
// service is still being restarted: signIn bounds the wait for it.
func restartTimedOut(err error) bool {
	return errors.Is(err, command.ErrExit) && strings.Contains(err.Error(), "timeout: run: ")
}

// signIn waits until GitLab's sign-in page answers 200.
func (p Provider) signIn(ctx context.Context, h, th hostedvcsproviders.Host, name string) error {
	err := hostedvcsproviders.Poll(ctx, h, readyBound, readyInterval, "GitLab's sign-in page answered 200", func(ctx context.Context) (bool, string, error) {
		r := hostedvcsproviders.Request{Method: http.MethodGet, URL: p.host() + "/users/sign_in", Accept: "text/html"}
		status, err := hostedvcsproviders.Call(ctx, th, r)
		if err != nil {
			return false, err.Error(), nil
		}
		return status == http.StatusOK, fmt.Sprintf("HTTP %d", status), nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w\n%s", ErrStart, err, hostedvcsproviders.Logs(context.WithoutCancel(ctx), h, name))
	}
	return nil
}

func token(h hostedvcsproviders.Host) (string, error) {
	var t struct {
		Token string `json:"token"`
	}
	raw, err := os.ReadFile(filepath.Join(h.Directory, accessFile)) //nolint:gosec // the run's own file
	if err == nil {
		err = json.Unmarshal(raw, &t)
	}
	if err != nil || t.Token == "" {
		return "", fmt.Errorf("%w: the administrator's token Start made is unreadable", ErrStart)
	}
	return t.Token, nil
}

// Environment is the administrator's token for the root and the push
// of the fixed history, and the run's CA for Terraform, git and the
// tests.
func (p Provider) Environment(h hostedvcsproviders.Host) (map[string]string, error) {
	t, err := token(h)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"GITLAB_TOKEN": t, "TF_VAR_host": p.host(), "TF_VAR_ca_file": ca(h),
		"SEED_USER": "oauth2", "SEED_TOKEN": t,
		"GIT_SSL_CAINFO": filepath.Join(h.Directory, bundleFile), hostedvcsproviders.EnvTestCAFile: ca(h),
	}, nil
}

// TestEnv names the repositories, the host, the integration's token the root
// made and the container, which the tests read GitLab's own logs from when a
// webhook delivery fails.
func (p Provider) TestEnv(h hostedvcsproviders.Host, outputs map[string]string) (map[string]string, error) {
	return hostedvcsproviders.Outputs(outputs, map[string]string{
		hostedvcsproviders.EnvTestHost: outputs["host"], hostedvcsproviders.EnvTestToken: outputs["token"],
		hostedvcsproviders.EnvTestContainer: p.Container(h),
	})
}

// Sweep sweeps nothing: the container lives for one run.
func (Provider) Sweep(context.Context, hostedvcsproviders.Host) ([]string, error) { return nil, nil }

// Remaining reads back the run's projects in the root's group; their hooks
// go with them.
func (p Provider) Remaining(ctx context.Context, h hostedvcsproviders.Host, r hostedvcsproviders.Readback) (hostedvcsproviders.Remaining, error) {
	t, err := token(h)
	if err != nil {
		return hostedvcsproviders.Remaining{}, err
	}
	th, err := hostedvcsproviders.Trusting(h, ca(h))
	if err != nil {
		return hostedvcsproviders.Remaining{}, err
	}
	auth := func(r *http.Request) { r.Header.Set("PRIVATE-TOKEN", t) }
	project := func(name string) string {
		return p.host() + "/api/v4/projects/" + url.PathEscape("lab/"+name)
	}
	return hostedvcsproviders.ReadBack(ctx, h, r, func(ctx context.Context, name string) (bool, error) {
		return hostedvcsproviders.Exists(ctx, th, project(name), auth)
	}, func(ctx context.Context, name string) error {
		return removeForGood(ctx, th, p.host()+"/api/v4/projects", "lab/"+name, auth)
	})
}

// removeForGood deletes the group or project at path in collection, the
// API's groups or projects, for good. GitLab first marks one for deletion
// and renames it, and removes it at once only when asked again, by its id,
// with the renamed path as full_path: asking that of one not yet marked
// answers 400.
func removeForGood(ctx context.Context, h hostedvcsproviders.Host, collection, path string, auth func(*http.Request)) error {
	u := collection + "/" + url.PathEscape(path)
	var found struct {
		ID int64 `json:"id"`
	}
	read := hostedvcsproviders.Request{Method: http.MethodGet, URL: u, Authorize: auth, Decode: &found}
	status, err := hostedvcsproviders.Call(ctx, h, read)
	if err != nil || status == http.StatusNotFound {
		return err
	}
	if err := hostedvcsproviders.Expect(read, status, http.StatusOK); err != nil {
		return err
	}
	byID := collection + "/" + strconv.FormatInt(found.ID, 10)
	if err := hostedvcsproviders.Delete(ctx, h, byID, auth); err != nil {
		return err
	}
	// A project names its renamed path path_with_namespace, a group
	// full_path.
	var marked struct {
		Project string `json:"path_with_namespace"` //nolint:tagliatelle // GitLab's key
		Group   string `json:"full_path"`           //nolint:tagliatelle // GitLab's key
	}
	read = hostedvcsproviders.Request{Method: http.MethodGet, URL: byID, Authorize: auth, Decode: &marked}
	status, err = hostedvcsproviders.Call(ctx, h, read)
	if err != nil || status == http.StatusNotFound {
		return err
	}
	if err := hostedvcsproviders.Expect(read, status, http.StatusOK); err != nil {
		return err
	}
	full := marked.Project
	if full == "" {
		full = marked.Group
	}
	return hostedvcsproviders.Delete(ctx, h, byID+"?permanently_remove=true&full_path="+url.QueryEscape(full), auth)
}

// Stop removes the container and reads back that it is gone.
func (p Provider) Stop(ctx context.Context, h hostedvcsproviders.Host) error {
	return hostedvcsproviders.RemoveContainer(ctx, h, p.Container(h))
}
