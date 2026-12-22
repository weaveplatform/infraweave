package azuredevops

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
)

// The variables the provider reads.
const (
	EnvOrganizationURL = "LAB_AZURE_DEVOPS_ORGANIZATION_URL"
	EnvProject         = "LAB_AZURE_DEVOPS_PROJECT"
	EnvPAT             = "LAB_AZURE_DEVOPS_PAT"
)

// version is the REST API version every call names.
const version = "api-version=7.1"

// Provider is Azure DevOps: repositories in the test organization's
// project, which a personal access token creates, and the project's
// service hook subscriptions the root sets. A deleted repository waits in
// the project's recycle bin until it is purged, so a readback purges the
// run's.
type Provider struct{}

var _ hostedvcsproviders.Provider = Provider{}

// Spec is Azure DevOps'.
func (Provider) Spec() hostedvcsproviders.Spec {
	return hostedvcsproviders.Spec{
		Name: "azure-devops", Adapter: "azuredevops", Test: "TestE2EAzureDevOpsSourceContract", Delivery: hostedvcsproviders.Tunnel,
		Prerequisites: []hostedvcsproviders.Prerequisite{
			{Env: EnvOrganizationURL, Setting: "VCS_AZURE_DEVOPS_ORGANIZATION_URL"},
			{Env: EnvProject, Setting: "VCS_AZURE_DEVOPS_PROJECT"},
			{Env: EnvPAT, Setting: "VCS_AZURE_DEVOPS_PAT", Secret: true},
		},
	}
}

func organization(h hostedvcsproviders.Host) string {
	return strings.TrimSuffix(h.Getenv(EnvOrganizationURL), "/")
}

func git(h hostedvcsproviders.Host) string {
	return organization(h) + "/" + url.PathEscape(h.Getenv(EnvProject)) + "/_apis/git"
}

func auth(h hostedvcsproviders.Host) func(*http.Request) {
	return hostedvcsproviders.Basic("pat", h.Getenv(EnvPAT))
}

// Check checks nothing beyond the prerequisites.
func (Provider) Check(context.Context, hostedvcsproviders.Host) error { return nil }

// Start starts nothing: Azure DevOps is hosted.
func (Provider) Start(context.Context, hostedvcsproviders.Host) error { return nil }

// Stop stops nothing.
func (Provider) Stop(context.Context, hostedvcsproviders.Host) error { return nil }

// Environment is the provider's organization and token, the root's
// project, and the push credentials of the fixed history.
func (Provider) Environment(h hostedvcsproviders.Host) (map[string]string, error) {
	return map[string]string{
		"AZDO_ORG_SERVICE_URL": h.Getenv(EnvOrganizationURL), "AZDO_PERSONAL_ACCESS_TOKEN": h.Getenv(EnvPAT),
		"TF_VAR_project": h.Getenv(EnvProject), "SEED_USER": "pat", "SEED_TOKEN": h.Getenv(EnvPAT),
	}, nil
}

// TestEnv names the repositories and the organization, and signs in with
// the token.
func (Provider) TestEnv(h hostedvcsproviders.Host, outputs map[string]string) (map[string]string, error) {
	return hostedvcsproviders.Outputs(outputs, map[string]string{
		hostedvcsproviders.EnvTestHost: h.Getenv(EnvOrganizationURL), hostedvcsproviders.EnvTestToken: h.Getenv(EnvPAT),
	})
}

// repository is one entry of a repository listing.
type repository struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// list returns the repositories at u, a listing of value.
func list(ctx context.Context, h hostedvcsproviders.Host, u string) ([]repository, error) {
	var page struct {
		Value []repository `json:"value"`
	}
	r := hostedvcsproviders.Request{Method: http.MethodGet, URL: u, Authorize: auth(h), Decode: &page}
	status, err := hostedvcsproviders.Call(ctx, h, r)
	if err == nil {
		err = hostedvcsproviders.Expect(r, status, http.StatusOK)
	}
	return page.Value, err
}

// remove deletes the repository with id and purges it from the recycle
// bin.
func remove(ctx context.Context, h hostedvcsproviders.Host, id string) error {
	if err := hostedvcsproviders.Delete(ctx, h, git(h)+"/repositories/"+url.PathEscape(id)+"?"+version, auth(h)); err != nil {
		return err
	}
	return purge(ctx, h, id)
}

func purge(ctx context.Context, h hostedvcsproviders.Host, id string) error {
	return hostedvcsproviders.Delete(ctx, h, git(h)+"/recycleBin/repositories/"+url.PathEscape(id)+"?"+version, auth(h))
}

// Sweep deletes and purges the project's run repositories a day old, and
// purges those a day old that wait in the recycle bin.
func (Provider) Sweep(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return sweep(ctx, h, true)
}

var _ hostedvcsproviders.Reapable = Provider{}

// SweepVariables are the organization, the project and the PAT.
func (Provider) SweepVariables() []string { return []string{EnvOrganizationURL, EnvProject, EnvPAT} }

// Stale lists the project's run repositories a day old, and those a day
// old in the recycle bin, deleting and purging none.
func (Provider) Stale(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return sweep(ctx, h, false)
}

// SweptRemaining reads back the repositories a sweep deleted as Remaining
// reads back a run's, purging each the recycle bin still holds.
func (p Provider) SweptRemaining(ctx context.Context, h hostedvcsproviders.Host, names []string) (hostedvcsproviders.Remaining, error) {
	return p.Remaining(ctx, h, hostedvcsproviders.Readback{Repositories: names})
}

// sweep lists the stale repositories of the project and its recycle bin,
// and deletes and purges them when del is set.
func sweep(ctx context.Context, h hostedvcsproviders.Host, del bool) ([]string, error) {
	repos, err := list(ctx, h, git(h)+"/repositories?"+version)
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	names := make([]string, 0, len(repos))
	for _, r := range repos {
		ids[r.Name] = r.ID
		names = append(names, r.Name)
	}
	swept, err := hostedvcsproviders.SweepStale(ctx, h, names, removal(del, func(ctx context.Context, name string) error {
		return remove(ctx, h, ids[name])
	}))
	if err != nil {
		return swept, err
	}
	binned, err := list(ctx, h, git(h)+"/recycleBin/repositories?"+version)
	if err != nil {
		return swept, err
	}
	ids, names = map[string]string{}, names[:0]
	for _, r := range binned {
		ids[r.Name] = r.ID
		names = append(names, r.Name)
	}
	purged, err := hostedvcsproviders.SweepStale(ctx, h, names, removal(del, func(ctx context.Context, name string) error {
		return purge(ctx, h, ids[name])
	}))
	return append(swept, purged...), err
}

// removal is remove when del is set, and otherwise nil, which SweepStale
// reads as a listing.
func removal(del bool, remove func(context.Context, string) error) func(context.Context, string) error {
	if del {
		return remove
	}
	return nil
}

// Remaining reads back the run's repositories, purges those the destroy
// left in the recycle bin, and reads back the project's service hook
// subscriptions that deliver to the run's public URL, deleting each it
// finds.
func (Provider) Remaining(ctx context.Context, h hostedvcsproviders.Host, rb hostedvcsproviders.Readback) (hostedvcsproviders.Remaining, error) {
	ids := map[string]string{}
	out, err := hostedvcsproviders.ReadBack(ctx, h, rb, func(ctx context.Context, name string) (bool, error) {
		var repo repository
		r := hostedvcsproviders.Request{Method: http.MethodGet, URL: git(h) + "/repositories/" + url.PathEscape(name) + "?" + version, Authorize: auth(h), Decode: &repo}
		status, err := hostedvcsproviders.Call(ctx, h, r)
		if err != nil || status == http.StatusNotFound {
			return false, err
		}
		ids[name] = repo.ID
		return true, hostedvcsproviders.Expect(r, status, http.StatusOK)
	}, func(ctx context.Context, name string) error { return remove(ctx, h, ids[name]) })
	if err != nil {
		return out, err
	}
	binned, err := list(ctx, h, git(h)+"/recycleBin/repositories?"+version)
	if err != nil {
		return out, err
	}
	for _, r := range binned {
		if !slices.Contains(rb.Repositories, r.Name) {
			continue
		}
		if err := purge(ctx, h, r.ID); err != nil {
			return out, err
		}
		out.Purged = append(out.Purged, r.Name)
	}
	if rb.PublicURL == "" {
		return out, nil
	}
	var subscriptions struct {
		Value []struct {
			ID             string `json:"id"`
			ConsumerInputs struct {
				URL string `json:"url"`
			} `json:"consumerInputs"`
		} `json:"value"`
	}
	r := hostedvcsproviders.Request{Method: http.MethodGet, URL: organization(h) + "/_apis/hooks/subscriptions?" + version, Authorize: auth(h), Decode: &subscriptions}
	status, err := hostedvcsproviders.Call(ctx, h, r)
	if err == nil {
		err = hostedvcsproviders.Expect(r, status, http.StatusOK)
	}
	if err != nil {
		return out, err
	}
	for _, s := range subscriptions.Value {
		if !strings.HasPrefix(s.ConsumerInputs.URL, rb.PublicURL) {
			continue
		}
		out.Hooks = append(out.Hooks, "service hook subscription "+s.ID)
		if err := hostedvcsproviders.Delete(ctx, h, organization(h)+"/_apis/hooks/subscriptions/"+url.PathEscape(s.ID)+"?"+version, auth(h)); err != nil {
			return out, err
		}
	}
	return out, nil
}
