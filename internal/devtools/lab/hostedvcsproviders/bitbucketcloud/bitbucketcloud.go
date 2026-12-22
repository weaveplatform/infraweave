package bitbucketcloud

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
)

// The variables the provider reads.
const (
	EnvWorkspace  = "LAB_BITBUCKET_CLOUD_WORKSPACE"
	EnvProjectKey = "LAB_BITBUCKET_CLOUD_PROJECT_KEY"
	EnvEmail      = "LAB_BITBUCKET_CLOUD_EMAIL"
	EnvAPIToken   = "LAB_BITBUCKET_CLOUD_API_TOKEN" //nolint:gosec // a variable's name
)

// API is Bitbucket Cloud's REST API.
const API = "https://api.bitbucket.org/2.0"

// Provider is Bitbucket Cloud: repositories in the test workspace's
// project, which the test account's API token creates, and repository
// hooks the root sets.
type Provider struct {
	// API is the REST API's base URL; empty is API.
	API string
}

var _ hostedvcsproviders.Provider = Provider{}

// Spec is Bitbucket Cloud's.
func (Provider) Spec() hostedvcsproviders.Spec {
	return hostedvcsproviders.Spec{
		Name: "bitbucket-cloud", Adapter: "bitbucketcloud", Test: "TestE2EBitbucketCloudSourceContract", Delivery: hostedvcsproviders.Tunnel,
		Prerequisites: []hostedvcsproviders.Prerequisite{
			{Env: EnvWorkspace, Setting: "VCS_BITBUCKET_CLOUD_WORKSPACE"},
			{Env: EnvProjectKey, Setting: "VCS_BITBUCKET_CLOUD_PROJECT_KEY"},
			{Env: EnvEmail, Setting: "VCS_BITBUCKET_CLOUD_EMAIL", Secret: true},
			{Env: EnvAPIToken, Setting: "VCS_BITBUCKET_CLOUD_API_TOKEN", Secret: true},
		},
	}
}

func (p Provider) api() string {
	if p.API != "" {
		return p.API
	}
	return API
}

func auth(h hostedvcsproviders.Host) func(*http.Request) {
	return hostedvcsproviders.Basic(h.Getenv(EnvEmail), h.Getenv(EnvAPIToken))
}

func (p Provider) repositories(h hostedvcsproviders.Host) string {
	return p.api() + "/repositories/" + url.PathEscape(h.Getenv(EnvWorkspace))
}

// Check checks nothing beyond the prerequisites.
func (Provider) Check(context.Context, hostedvcsproviders.Host) error { return nil }

// Start starts nothing: Bitbucket Cloud is hosted.
func (Provider) Start(context.Context, hostedvcsproviders.Host) error { return nil }

// Stop stops nothing.
func (Provider) Stop(context.Context, hostedvcsproviders.Host) error { return nil }

// Environment is the provider's credentials, the root's workspace and
// project, and the push credentials of the fixed history.
func (Provider) Environment(h hostedvcsproviders.Host) (map[string]string, error) {
	return map[string]string{
		"BITBUCKET_USERNAME": h.Getenv(EnvEmail), "BITBUCKET_PASSWORD": h.Getenv(EnvAPIToken),
		"TF_VAR_workspace": h.Getenv(EnvWorkspace), "TF_VAR_project_key": h.Getenv(EnvProjectKey),
		"SEED_USER": "x-bitbucket-api-token-auth", "SEED_TOKEN": h.Getenv(EnvAPIToken),
	}, nil
}

// TestEnv names the repositories and signs in with the API token.
func (Provider) TestEnv(h hostedvcsproviders.Host, outputs map[string]string) (map[string]string, error) {
	return hostedvcsproviders.Outputs(outputs, map[string]string{
		hostedvcsproviders.EnvTestUser: h.Getenv(EnvEmail), hostedvcsproviders.EnvTestToken: h.Getenv(EnvAPIToken),
	})
}

func (p Provider) remove(h hostedvcsproviders.Host) func(context.Context, string) error {
	return func(ctx context.Context, name string) error {
		return hostedvcsproviders.Delete(ctx, h, p.repositories(h)+"/"+url.PathEscape(name), auth(h))
	}
}

// Sweep deletes the workspace's run repositories a day old.
func (p Provider) Sweep(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return p.sweep(ctx, h, p.remove(h))
}

var _ hostedvcsproviders.Reapable = Provider{}

// SweepVariables are the workspace and the account's API token: the
// sweep lists and deletes in the workspace, whatever its project.
func (Provider) SweepVariables() []string { return []string{EnvWorkspace, EnvEmail, EnvAPIToken} }

// Stale lists the workspace's run repositories a day old, deleting none.
func (p Provider) Stale(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return p.sweep(ctx, h, nil)
}

// SweptRemaining reads back the repositories a sweep deleted as Remaining
// reads back a run's.
func (p Provider) SweptRemaining(ctx context.Context, h hostedvcsproviders.Host, names []string) (hostedvcsproviders.Remaining, error) {
	return p.Remaining(ctx, h, hostedvcsproviders.Readback{Repositories: names})
}

func (p Provider) sweep(ctx context.Context, h hostedvcsproviders.Host, remove func(context.Context, string) error) ([]string, error) {
	names, err := p.runRepositories(ctx, h)
	if err != nil {
		return nil, err
	}
	return hostedvcsproviders.SweepStale(ctx, h, names, remove)
}

// runRepositories lists the slugs of the workspace's run repositories,
// following the listing's next page.
func (p Provider) runRepositories(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	names := []string{}
	next := p.repositories(h) + "?pagelen=100&q=" + url.QueryEscape(`name ~ "`+hostedvcsproviders.RepositoryPrefix+`"`)
	for next != "" {
		var page struct {
			Values []struct {
				Slug string `json:"slug"`
			} `json:"values"`
			Next string `json:"next"`
		}
		r := hostedvcsproviders.Request{Method: http.MethodGet, URL: next, Authorize: auth(h), Decode: &page}
		status, err := hostedvcsproviders.Call(ctx, h, r)
		if err == nil {
			err = hostedvcsproviders.Expect(r, status, http.StatusOK)
		}
		if err != nil {
			return nil, err
		}
		for _, v := range page.Values {
			names = append(names, v.Slug)
		}
		// The credentials go only to the API the provider names.
		if page.Next != "" && !strings.HasPrefix(page.Next, p.api()+"/") {
			return nil, fmt.Errorf("%w: the listing's next page is not on %s", hostedvcsproviders.ErrAPI, p.api())
		}
		next = page.Next
	}
	return names, nil
}

var _ hostedvcsproviders.Adopter = Provider{}

// keys are the root's keys of the run's repositories, in the order
// hostedvcsproviders.Names gives their names.
var keys = []string{"lab", "other"}

// Adopt returns the keys of the run's repositories that the workspace
// holds and managed lacks. The provider's read straight after a create
// can answer 404 for a repository Bitbucket Cloud has just made, which
// leaves it in the workspace and out of the state; present looks past
// that 404 so the apply imports the repository instead of creating it
// again.
func (p Provider) Adopt(ctx context.Context, h hostedvcsproviders.Host, suffix string, managed []string) ([]string, error) {
	adopt := []string{}
	for i, name := range hostedvcsproviders.Names(suffix) {
		if slices.Contains(managed, `bitbucket_repository.lab["`+keys[i]+`"]`) {
			continue
		}
		found, err := p.present(ctx, h, name)
		if err != nil {
			return nil, err
		}
		if found {
			adopt = append(adopt, keys[i])
		}
	}
	return adopt, nil
}

// present reports whether the workspace holds the repository: while its
// GET answers it or the workspace's listing names it. Bitbucket Cloud can
// answer 404 to the GET of a repository it holds, as the Terraform
// provider's read straight after a create finds, so that 404 alone is no
// proof the repository is gone.
func (p Provider) present(ctx context.Context, h hostedvcsproviders.Host, name string) (bool, error) {
	found, err := hostedvcsproviders.Exists(ctx, h, p.repositories(h)+"/"+url.PathEscape(name), auth(h))
	if err != nil || found {
		return found, err
	}
	listed, err := p.runRepositories(ctx, h)
	return slices.Contains(listed, name), err
}

// Remaining reads back the run's repositories; their hooks go with them.
// A repository remains while present says so.
func (p Provider) Remaining(ctx context.Context, h hostedvcsproviders.Host, r hostedvcsproviders.Readback) (hostedvcsproviders.Remaining, error) {
	return hostedvcsproviders.ReadBack(ctx, h, r, func(ctx context.Context, name string) (bool, error) {
		return p.present(ctx, h, name)
	}, p.remove(h))
}
