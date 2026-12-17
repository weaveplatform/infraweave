package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// Prerequisite is something outside the clouds a run needs before it
// starts, which preflight checks through the run's environment.
type Prerequisite interface {
	Check(ctx context.Context, getenv func(string) string) error
}

// RunPrerequisite is a Prerequisite that reads the run as well: its
// hosting environment and the inputs preflight read. Preflight checks one
// through CheckRun.
type RunPrerequisite interface {
	Prerequisite
	CheckRun(ctx context.Context, run PrerequisiteRun) error
}

// PrerequisiteRun is what a RunPrerequisite reads of the run.
type PrerequisiteRun struct {
	Getenv             func(string) string
	HostingEnvironment string
	// Inputs are the worker pool clouds' inputs whose files passed.
	Inputs inputs.Clouds
	// WorkerPoolClouds are the clouds the run attaches worker pools on.
	WorkerPoolClouds []string
}

// ErrPrerequisite is returned for a prerequisite a run lacks.
var ErrPrerequisite = errors.New("a prerequisite outside the clouds is missing")

// The variables of the hosted GitLab group.
const (
	EnvGitLabGroup = "LAB_GITLAB_GROUP"
	EnvGitLabToken = "LAB_GITLAB_TOKEN" //nolint:gosec // a variable's name
)

// GitLabAPI is gitlab.com, where the run's GitLab group lives.
const GitLabAPI = "https://gitlab.com"

// prerequisiteBound bounds one prerequisite's requests.
const prerequisiteBound = 30 * time.Second

// Registered returns the implementation of every prerequisite an environment.yaml
// may name, under that name.
func Registered() map[string]Prerequisite {
	return map[string]Prerequisite{
		capabilityprofile.PrerequisiteGitHubApp:             GitHubApp{},
		capabilityprofile.PrerequisiteGitLabToken:           GitLabToken{},
		capabilityprofile.PrerequisiteServerCloudTrust:      ServerCloudTrust{},
		capabilityprofile.PrerequisiteLauncherCloudIdentity: LauncherCloudIdentity{},
	}
}

// app names the App in every problem: its ID, its organization and its
// hook URL are the run's private values.
const app = "the GitHub App of the run's hosting environment"

// GitHubApp is the hosting environment's GitHub App, through which a
// cloud run clones its source repository: set up, installed on the
// GitHub organization for every repository, and parked.
type GitHubApp struct {
	// Hooks builds the App's client; nil is githubapp.NewAppHooks.
	Hooks githubapp.Hooks
}

// Check checks, stopping at the first problem: every variable the hosted
// github provider reads is set and the App's setup is consistent; the App
// is installed on the GitHub organization for all its repositories; and its
// webhook is parked, so no run holds its lease.
func (g GitHubApp) Check(ctx context.Context, getenv func(string) string) error {
	for _, p := range (github.Provider{}).Spec().Prerequisites {
		if getenv(p.Env) == "" {
			return fmt.Errorf("%w: %s: %s is not set", ErrPrerequisite, app, p.Env)
		}
	}
	if err := githubapp.Check(getenv); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrPrerequisite, app, err)
	}
	hooks := g.Hooks
	if hooks == nil {
		hooks = githubapp.NewAppHooks
	}
	client, err := hooks(getenv(githubapp.EnvAppID), []byte(getenv(githubapp.EnvAppKey)))
	if err != nil {
		return fmt.Errorf("%w: %s: its client: %w", ErrPrerequisite, app, err)
	}
	installations, ok := client.(githubapp.Installations)
	if !ok {
		return fmt.Errorf("%w: %s: its client cannot read installations", ErrPrerequisite, app)
	}
	found, selection, err := installations.Installation(ctx, getenv(github.EnvOrganization))
	switch {
	case err != nil:
		return fmt.Errorf("%w: %s: %w", ErrPrerequisite, app, err)
	case !found:
		return fmt.Errorf("%w: %s is not installed on the GitHub organization %s names", ErrPrerequisite, app, github.EnvOrganization)
	case selection != "all":
		return fmt.Errorf("%w: %s is installed on selected repositories only, so a new run repository would be unreachable",
			ErrPrerequisite, app)
	}
	if err := github.Parked(ctx, client, getenv(githubapp.EnvParkedURL)); err != nil {
		if errors.Is(err, github.ErrHook) {
			return fmt.Errorf("%w: %s has its webhook leased: another run of the same hosting environment holds it, or a run left it leased; %s: %w",
				ErrPrerequisite, app, github.ParkInstruction, github.ErrHook)
		}
		return fmt.Errorf("%w: %s: %w", ErrPrerequisite, app, err)
	}
	return nil
}

// GitLabToken is the token of the run's group on gitlab.com.
type GitLabToken struct {
	// API is GitLab's base URL; empty is GitLabAPI.
	API string
	// Client sends the request; nil is a client bounded by
	// prerequisiteBound.
	Client *http.Client
}

// Check fails, naming the variable, unless LAB_GITLAB_GROUP and
// LAB_GITLAB_TOKEN are set and GitLab answers the group's page for the
// token. Neither the token nor the group's path reaches a problem.
func (g GitLabToken) Check(ctx context.Context, getenv func(string) string) error {
	for _, name := range []string{EnvGitLabGroup, EnvGitLabToken} {
		if getenv(name) == "" {
			return fmt.Errorf("%w: %s is not set", ErrPrerequisite, name)
		}
	}
	api := g.API
	if api == "" {
		api = GitLabAPI
	}
	client := g.Client
	if client == nil {
		client = &http.Client{Timeout: prerequisiteBound}
	}
	target := strings.TrimSuffix(api, "/") + "/api/v4/groups/" + url.PathEscape(getenv(EnvGitLabGroup))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("%w: the request for the group %s names: %s", ErrPrerequisite, EnvGitLabGroup, scrubbed(err))
	}
	req.Header.Set("PRIVATE-TOKEN", getenv(EnvGitLabToken))
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: GitLab could not be reached for the group %s names", ErrPrerequisite, EnvGitLabGroup)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return fmt.Errorf("%w: %s is not accepted for the group %s names", ErrPrerequisite, EnvGitLabToken, EnvGitLabGroup)
	}
	return fmt.Errorf("%w: GitLab answered %d for the group %s names", ErrPrerequisite, resp.StatusCode, EnvGitLabGroup)
}

// scrubbed is err's kind alone: a URL error would print the group's path.
func scrubbed(err error) string {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Op
	}
	return "invalid request"
}

// ServerCloudTrust is the hosting environment's stable server identity
// and the trust the other two clouds give it: every value of the hosting
// environment's server row, which inputs.Clouds.Server composes from the
// three clouds' inputs. It fails naming each missing key and the
// maintainer step that supplies it, before anything is provisioned.
type ServerCloudTrust struct{}

// Check refuses: the trust is in the run's inputs, which only CheckRun
// reads.
func (ServerCloudTrust) Check(context.Context, func(string) string) error {
	return fmt.Errorf("%w: the server's cloud trust is read from the run's inputs", ErrPrerequisite)
}

// CheckRun checks that the inputs hold every value of the hosting
// environment's server row.
func (ServerCloudTrust) CheckRun(_ context.Context, run PrerequisiteRun) error {
	missing, err := run.Inputs.Missing(run.HostingEnvironment)
	if err != nil {
		return fmt.Errorf("%w: the server's cloud trust: %w", ErrPrerequisite, err)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: the server's cloud trust: the inputs lack %s; add each cloud's serverIdentity and serverTrust "+
			"from `terraform output -json server_inputs` of its workers-identity root, as docs/testing/bootstrap.md describes",
			ErrPrerequisite, strings.Join(missing, ", "))
	}
	return nil
}

// LauncherCloudIdentity is the stable identity each worker pool cloud's
// launchers run as, and what they sign in to AWS with: every value of the
// cloud's launcher variable, which inputs.Clouds.Launcher composes from
// the three clouds' inputs. It fails naming each missing key and the
// maintainer step that supplies it, before anything is provisioned.
type LauncherCloudIdentity struct{}

// Check refuses: the identities are in the run's inputs, which only
// CheckRun reads.
func (LauncherCloudIdentity) Check(context.Context, func(string) string) error {
	return fmt.Errorf("%w: the launchers' cloud identity is read from the run's inputs", ErrPrerequisite)
}

// CheckRun checks that the inputs hold every value of each worker pool
// cloud's launcher variable.
func (LauncherCloudIdentity) CheckRun(_ context.Context, run PrerequisiteRun) error {
	var missing []string
	for _, cloud := range run.WorkerPoolClouds {
		m, err := run.Inputs.LauncherMissing(cloud)
		if err != nil {
			return fmt.Errorf("%w: the launchers' cloud identity: %w", ErrPrerequisite, err)
		}
		for _, key := range m {
			if !slices.Contains(missing, key) {
				missing = append(missing, key)
			}
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("%w: the launchers' cloud identity: the inputs lack %s; add each cloud's launcherIdentity "+
			"from `terraform output -json launcher_inputs` of its workers-identity root, and its serverTrust from server_inputs, "+
			"as docs/testing/bootstrap.md describes", ErrPrerequisite, strings.Join(missing, ", "))
	}
	return nil
}
