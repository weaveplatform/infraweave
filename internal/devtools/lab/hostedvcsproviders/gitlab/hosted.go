package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
)

// GitLabCom is gitlab.com, which the hosted form reaches.
const GitLabCom = "https://gitlab.com"

// The variables of the hosted form: the full path of the lab's group on
// gitlab.com, and the personal access token, scope api, of a user who
// owns it. GitLab.com grants group access tokens on paid tiers alone.
const (
	EnvGroup = "LAB_GITLAB_GROUP"
	EnvToken = "LAB_GITLAB_TOKEN" //nolint:gosec // a variable's name
)

// listPage is how many subgroups a sweep asks for in one page.
const listPage = 100

// Hosted is GitLab as a run attached to a cloud deployment reaches it:
// gitlab.com, where the root makes the run's group, named as a run
// repository is, under the lab's group, and its projects in it, with the
// stored token. The deployment reaches gitlab.com and gitlab.com reaches
// the deployment's public URL, so no container starts and no token is
// minted. A free user may make subgroups of a group they own, so the run
// never makes or deletes a top-level group.
type Hosted struct {
	// API is GitLab's base URL; empty is GitLabCom.
	API string
}

var _ hostedvcsproviders.Provider = Hosted{}

// Attached is the hosted form, which a run attached to a cloud deployment
// reaches in place of the container: the deployment cannot reach the
// runner's container.
func (p Provider) Attached() hostedvcsproviders.Provider { return Hosted{API: p.HostedAPI} }

var _ hostedvcsproviders.Attachable = Provider{}

// Spec is the hosted form's: the lab's group and its owner's token, both
// secrets, and webhooks delivered without the Docker bridge.
func (Hosted) Spec() hostedvcsproviders.Spec {
	return hostedvcsproviders.Spec{
		Name: "gitlab", Adapter: "gitlab", Test: "TestE2EGitLabSourceContract", Delivery: hostedvcsproviders.Tunnel,
		Prerequisites: []hostedvcsproviders.Prerequisite{
			{Env: EnvGroup, Setting: EnvGroup, Secret: true},
			{Env: EnvToken, Setting: EnvToken, Secret: true},
		},
	}
}

func (p Hosted) api() string {
	if p.API != "" {
		return strings.TrimSuffix(p.API, "/")
	}
	return GitLabCom
}

// Check checks nothing: the gitlab-token prerequisite of the cloud run
// reads the group with the token before anything is provisioned.
func (Hosted) Check(context.Context, hostedvcsproviders.Host) error { return nil }

// Start starts nothing.
func (Hosted) Start(context.Context, hostedvcsproviders.Host) error { return nil }

// Stop stops nothing.
func (Hosted) Stop(context.Context, hostedvcsproviders.Host) error { return nil }

// access is the lab's group and the token, or ErrPrerequisite naming each
// variable that is unset, never its value.
func access(h hostedvcsproviders.Host) (string, string, error) {
	var missing []string
	for _, name := range []string{EnvGroup, EnvToken} {
		if strings.TrimSpace(h.Getenv(name)) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return "", "", fmt.Errorf("%w: gitlab on gitlab.com needs %s", hostedvcsproviders.ErrPrerequisite, strings.Join(missing, " and "))
	}
	return strings.Trim(h.Getenv(EnvGroup), "/"), h.Getenv(EnvToken), nil
}

// Environment is the stored token for Terraform, the root's outputs and
// the push of the fixed history, and the lab's group the root makes the
// run's group under. gitlab.com's certificate chains to the system's
// roots, so the root trusts no CA file of the run's.
func (p Hosted) Environment(h hostedvcsproviders.Host) (map[string]string, error) {
	group, token, err := access(h)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"GITLAB_TOKEN": token, "TF_VAR_token": token, "TF_VAR_host": p.api(),
		"TF_VAR_parent_group": group, "TF_VAR_ca_file": "",
		"SEED_USER": "oauth2", "SEED_TOKEN": token,
	}, nil
}

// TestEnv names the host, the stored token the root hands on, the run's
// group and its projects, and the system's roots, which gitlab.com's
// certificate chains to, as the CA file the source contract trusts alone.
func (Hosted) TestEnv(h hostedvcsproviders.Host, outputs map[string]string) (map[string]string, error) {
	roots, err := hostedvcsproviders.SystemRoots(h.Getenv)
	if err != nil {
		return nil, err //nolint:wrapcheck // it names the missing bundle
	}
	return hostedvcsproviders.Outputs(outputs, map[string]string{
		hostedvcsproviders.EnvTestHost: outputs["host"], hostedvcsproviders.EnvTestToken: outputs["token"],
		hostedvcsproviders.EnvTestCAFile: roots,
	})
}

func auth(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("PRIVATE-TOKEN", token) }
}

// Sweep deletes the lab group's run groups a day old, reading the age
// from the name: the three cloud hosting environments share the group, so
// a live run's group, younger than a day, survives another run's sweep.
// It lists the lab group's own subgroups alone, so nothing outside it is
// ever listed or deleted.
func (p Hosted) Sweep(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return p.sweep(ctx, h, true)
}

var _ hostedvcsproviders.Reapable = Hosted{}

// SweepVariables are the lab's group and its owner's token.
func (Hosted) SweepVariables() []string { return []string{EnvGroup, EnvToken} }

// Stale lists the lab group's run groups a day old, deleting none.
func (p Hosted) Stale(ctx context.Context, h hostedvcsproviders.Host) ([]string, error) {
	return p.sweep(ctx, h, false)
}

// SweptRemaining reads back each run group a sweep deleted below the lab
// group by its path, which GitLab renames when it marks a group for
// deletion, and deletes for good each that still answers.
func (p Hosted) SweptRemaining(ctx context.Context, h hostedvcsproviders.Host, names []string) (hostedvcsproviders.Remaining, error) {
	group, token, err := access(h)
	if err != nil {
		return hostedvcsproviders.Remaining{}, err
	}
	return hostedvcsproviders.ReadBack(ctx, h, hostedvcsproviders.Readback{Repositories: names},
		func(ctx context.Context, name string) (bool, error) {
			return hostedvcsproviders.Exists(ctx, h, p.api()+"/api/v4/groups/"+url.PathEscape(group+"/"+name), auth(token))
		}, func(ctx context.Context, name string) error {
			return removeForGood(ctx, h, p.api()+"/api/v4/groups", group+"/"+name, auth(token))
		})
}

// sweep lists the lab group's stale run groups, and deletes each for good
// when del is set.
func (p Hosted) sweep(ctx context.Context, h hostedvcsproviders.Host, del bool) ([]string, error) {
	group, token, err := access(h)
	if err != nil {
		return nil, err
	}
	names, err := p.runGroups(ctx, h, group, token)
	if err != nil {
		return nil, err
	}
	var remove func(context.Context, string) error
	if del {
		remove = func(ctx context.Context, name string) error {
			return removeForGood(ctx, h, p.api()+"/api/v4/groups", group+"/"+name, auth(token))
		}
	}
	return hostedvcsproviders.SweepStale(ctx, h, names, remove)
}

// runGroups lists the paths of the lab group's subgroups named as run
// repositories are, page after page until a page is empty.
func (p Hosted) runGroups(ctx context.Context, h hostedvcsproviders.Host, group, token string) ([]string, error) {
	names := []string{}
	for page := 1; ; page++ {
		var found []struct {
			Path string `json:"path"`
		}
		r := hostedvcsproviders.Request{
			Method: http.MethodGet,
			URL: p.api() + "/api/v4/groups/" + url.PathEscape(group) + "/subgroups?search=" + url.QueryEscape(hostedvcsproviders.RepositoryPrefix) +
				"&per_page=" + strconv.Itoa(listPage) + "&page=" + strconv.Itoa(page),
			Authorize: auth(token), Decode: &found,
		}
		status, err := hostedvcsproviders.Call(ctx, h, r)
		if err == nil {
			err = hostedvcsproviders.Expect(r, status, http.StatusOK)
		}
		if err != nil {
			return nil, err //nolint:wrapcheck // the call names itself
		}
		if len(found) == 0 {
			return names, nil
		}
		for _, g := range found {
			if strings.HasPrefix(g.Path, hostedvcsproviders.RepositoryPrefix) {
				names = append(names, g.Path)
			}
		}
	}
}

// Remaining reads back the run's projects, then its group, below the lab
// group; the hooks go with the projects. Each is read by its path, which
// GitLab renames when it marks a group or project for deletion, so a
// marked one reads back as gone, as it does in the container.
func (p Hosted) Remaining(ctx context.Context, h hostedvcsproviders.Host, r hostedvcsproviders.Readback) (hostedvcsproviders.Remaining, error) {
	group, token, err := access(h)
	if err != nil {
		return hostedvcsproviders.Remaining{}, err
	}
	if len(r.Repositories) == 0 {
		return hostedvcsproviders.Remaining{Repositories: []string{}, Hooks: []string{}}, nil
	}
	run := r.Repositories[0]
	names := make([]string, 0, len(r.Repositories)+1)
	for _, name := range r.Repositories {
		names = append(names, run+"/"+name)
	}
	names = append(names, run)
	kind := func(name string) string {
		if strings.Contains(name, "/") {
			return "projects"
		}
		return "groups"
	}
	return hostedvcsproviders.ReadBack(ctx, h, hostedvcsproviders.Readback{Repositories: names, PublicURL: r.PublicURL},
		func(ctx context.Context, name string) (bool, error) {
			return hostedvcsproviders.Exists(ctx, h, p.api()+"/api/v4/"+kind(name)+"/"+url.PathEscape(group+"/"+name), auth(token))
		}, func(ctx context.Context, name string) error {
			return removeForGood(ctx, h, p.api()+"/api/v4/"+kind(name), group+"/"+name, auth(token))
		})
}
