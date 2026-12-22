package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// The variables the provider reads.
const (
	EnvOrganization = "LAB_GITHUB_ORGANIZATION"
	EnvAdminToken   = "LAB_GITHUB_ADMIN_TOKEN" //nolint:gosec // a variable's name
)

// API is GitHub's REST API.
const API = "https://api.github.com"

// pageSize is how many repositories a sweep lists at a time, GitHub's
// most.
const pageSize = 100

// ErrHook is returned for an App hook that is not parked before a run.
var ErrHook = errors.New("the GitHub App's hook is not parked")

// Provider is GitHub: repositories in the test organization, which an
// organization owner's token creates, and the dedicated App's hook, which
// the gherkin feature scenarios lease.
type Provider struct {
	// API is the REST API's base URL; empty is API.
	API string
	// Hooks returns the App's hook client; nil is githubapp.NewAppHooks.
	Hooks githubapp.Hooks
}

var (
	_ hostedvcsproviders.Provider = Provider{}
	_ hostedvcsproviders.AppHook  = Provider{}
)

// Spec is GitHub's.
func (Provider) Spec() hostedvcsproviders.Spec {
	return hostedvcsproviders.Spec{
		Name: "github", Adapter: "github", Test: "TestE2EGitHubSourceContract", Delivery: hostedvcsproviders.Tunnel,
		Prerequisites: []hostedvcsproviders.Prerequisite{
			{Env: EnvOrganization, Setting: "VCS_GITHUB_ORGANIZATION"},
			{Env: EnvAdminToken, Setting: "VCS_GITHUB_ADMIN_TOKEN", Secret: true},
			{Env: githubapp.EnvAppID, Setting: "VCS_GITHUB_APP_ID", Secret: true},
			{Env: githubapp.EnvAppKey, Setting: "VCS_GITHUB_APP_PRIVATE_KEY", Secret: true},
			{Env: githubapp.EnvReady, Setting: "VCS_GITHUB_HOOK_READY"},
			{Env: githubapp.EnvParkedURL, Setting: "VCS_GITHUB_HOOK_PARKED_URL"},
		},
	}
}

func (p Provider) api() string {
	if p.API != "" {
		return p.API
	}
	return API
}

func (p Provider) hooks() githubapp.Hooks {
	if p.Hooks != nil {
		return p.Hooks
	}
	return githubapp.NewAppHooks
}

// Check checks the App's setup as app check does, then that its live
// hook is parked: a hook a run left pointing elsewhere would deliver this
// run's events there.
func (p Provider) Check(ctx context.Context, h hostedvcsproviders.Host) error {
	if err := githubapp.Check(h.Getenv); err != nil {
		return fmt.Errorf("the App's setup: %w", err)
	}
	client, err := p.hooks()(h.Getenv(githubapp.EnvAppID), []byte(h.Getenv(githubapp.EnvAppKey)))
	if err != nil {
		return fmt.Errorf("the App's hook client: %w", err)
	}
	return Parked(ctx, client, h.Getenv(githubapp.EnvParkedURL))
}

// ParkInstruction is how a person parks an App's leased hook; every check
// that finds one leased prints it.
const ParkInstruction = "when no run of the same hosting environment is in flight, " +
	"infraweave-lab app restore --journal-directory <the run's hook journals> parks it, " +
	"and infraweave-lab app restore --parked, given that App's variables, parks it when the journals are gone"

// Parked fails with ErrHook unless client's live hook is the parked
// configuration of parkedURL: a hook a run left pointing elsewhere would
// deliver the next run's events there. It is the one comparison of a live
// hook with its parked configuration.
func Parked(ctx context.Context, client githubapp.AppHooks, parkedURL string) error {
	parked, err := githubapp.ParkingConfig(parkedURL)
	if err != nil {
		return fmt.Errorf("the App's parking: %w", err)
	}
	live, err := client.Get(ctx)
	if err != nil {
		return fmt.Errorf("the App's live hook: %w", err)
	}
	if live != parked {
		return fmt.Errorf("%w: its URL, content type or TLS check differs from %s; %s", ErrHook, githubapp.EnvParkedURL, ParkInstruction)
	}
	return nil
}

// Start starts nothing: GitHub is hosted.
func (Provider) Start(context.Context, hostedvcsproviders.Host) error { return nil }

// Stop stops nothing.
func (Provider) Stop(context.Context, hostedvcsproviders.Host) error { return nil }

// Environment is the root's token and organization, and the push
// credentials of the fixed history.
func (Provider) Environment(h hostedvcsproviders.Host) (map[string]string, error) {
	return map[string]string{
		"TF_VAR_token": h.Getenv(EnvAdminToken), "TF_VAR_organization": h.Getenv(EnvOrganization),
		"SEED_USER": "x-access-token", "SEED_TOKEN": h.Getenv(EnvAdminToken),
	}, nil
}

// TestEnv names the repositories and signs in as the App.
func (Provider) TestEnv(h hostedvcsproviders.Host, outputs map[string]string) (map[string]string, error) {
	return hostedvcsproviders.Outputs(outputs, map[string]string{
		"INFRAWEAVE_TEST_VCS_USER": h.Getenv(githubapp.EnvAppID), "INFRAWEAVE_TEST_VCS_TOKEN": h.Getenv(githubapp.EnvAppKey),
	})
}

func (p Provider) repository(h hostedvcsproviders.Host, name string) string {
	return p.api() + "/repos/" + url.PathEscape(h.Getenv(EnvOrganization)) + "/" + url.PathEscape(name)
}

func (p Provider) remove(h hostedvcsproviders.Host) func(context.Context, string) error {
	return func(ctx context.Context, name string) error {
		return hostedvcsproviders.Delete(ctx, h, p.repository(h, name), hostedvcsproviders.Bearer(h.Getenv(EnvAdminToken)))
	}
}

// Sweep deletes the organization's run repositories a day old.
func (p Provider) Sweep(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return p.sweep(ctx, h, p.remove(h))
}

var _ hostedvcsproviders.Reapable = Provider{}

// SweepVariables are the organization and its administrator's token: the
// sweep never reaches the App.
func (Provider) SweepVariables() []string { return []string{EnvOrganization, EnvAdminToken} }

// Stale lists the organization's run repositories a day old, deleting
// none.
func (p Provider) Stale(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return p.sweep(ctx, h, nil)
}

// SweptRemaining reads back the repositories a sweep deleted as Remaining
// reads back a run's.
func (p Provider) SweptRemaining(ctx context.Context, h hostedvcsproviders.Host, names []string) (hostedvcsproviders.Remaining, error) {
	return p.Remaining(ctx, h, hostedvcsproviders.Readback{Repositories: names})
}

func (p Provider) sweep(ctx context.Context, h hostedvcsproviders.Host, remove func(context.Context, string) error) ([]string, error) {
	var names []string
	for page := 1; ; page++ {
		var repos []struct {
			Name string `json:"name"`
		}
		r := hostedvcsproviders.Request{
			Method: http.MethodGet, Authorize: hostedvcsproviders.Bearer(h.Getenv(EnvAdminToken)), Decode: &repos,
			URL: p.api() + "/orgs/" + url.PathEscape(h.Getenv(EnvOrganization)) + "/repos?type=all&sort=created&direction=asc&per_page=" +
				strconv.Itoa(pageSize) + "&page=" + strconv.Itoa(page),
		}
		status, err := hostedvcsproviders.Call(ctx, h, r)
		if err == nil {
			err = hostedvcsproviders.Expect(r, status, http.StatusOK)
		}
		if err != nil {
			return nil, err
		}
		for _, repo := range repos {
			names = append(names, repo.Name)
		}
		if len(repos) < pageSize {
			break
		}
	}
	return hostedvcsproviders.SweepStale(ctx, h, names, remove)
}

// Remaining reads back the run's repositories. The App's hook is the
// App's, which Restore parks.
func (p Provider) Remaining(ctx context.Context, h hostedvcsproviders.Host, r hostedvcsproviders.Readback) (hostedvcsproviders.Remaining, error) {
	return hostedvcsproviders.ReadBack(ctx, h, r, func(ctx context.Context, name string) (bool, error) {
		return hostedvcsproviders.Exists(ctx, h, p.repository(h, name), hostedvcsproviders.Bearer(h.Getenv(EnvAdminToken)))
	}, p.remove(h))
}

// Section names the App's readiness and parked hook to the
// gherkin feature scenarios.
func (Provider) Section(h hostedvcsproviders.Host) *deployment.GitHubApp {
	return &deployment.GitHubApp{Ready: h.Getenv(githubapp.EnvReady), ParkedURL: h.Getenv(githubapp.EnvParkedURL)}
}

// Restore parks the App's hook from every journal the
// gherkin feature scenarios left.
func (p Provider) Restore(ctx context.Context, h hostedvcsproviders.Host, journals string) error {
	if err := githubapp.RestoreAll(ctx, journals, p.hooks(), h.Getenv(githubapp.EnvAppID), []byte(h.Getenv(githubapp.EnvAppKey))); err != nil {
		return fmt.Errorf("restore the App's hook: %w", err)
	}
	return nil
}
