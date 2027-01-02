package vcs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// giteaSteps are the @vcs Gitea as the local machine's sourceHost. A
// scenario names its repositories, and each name maps to a repository of
// the scenario's own, so scenarios running in parallel never share one.
//
// ref: decision 0016
type giteaSteps struct {
	w     *harness.World
	gitea *deps.Gitea
	// repos maps a scenario's repository name to the repository Gitea holds.
	repos map[string]string
}

// ErrGiteaStep reports a repository a step names that the scenario has
// not made on Gitea, or a deployment that names no Gitea URL.
var ErrGiteaStep = errors.New("gitea step")

// VCS starts the scenario's Gitea for a @vcs scenario, whose CA every
// server of the scenario trusts. A deployed server trusts the run's CA,
// which issued the deployment's Gitea its certificate, from the start, so
// on the deployed target there is nothing to configure.
func (g *giteaSteps) VCS(ctx context.Context, w *harness.World) (map[string]any, []byte, error) {
	if w.Deployed() || !slices.Contains(w.Tags, "@vcs") {
		return nil, nil, nil
	}
	if err := g.start(ctx); err != nil {
		return nil, nil, err
	}
	ca, err := repofiles.Read(w.Suite.T, g.gitea.CAFile)
	if err != nil {
		return nil, nil, fmt.Errorf("gitea CA: %w", err)
	}
	return nil, ca, nil
}

// Stop leaves the shared Gitea running for later scenarios.
func (*giteaSteps) Stop() {}

func (g *giteaSteps) start(ctx context.Context) error {
	if g.gitea != nil {
		return nil
	}
	gt, err := g.w.Suite.Deps.Gitea(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names @vcs
	}
	g.gitea = gt
	g.repos = map[string]string{}
	return nil
}

// Repository creates a Gitea repository of the scenario's own holding
// files on main, and keeps the URL the scenario's server clones it from
// as {<name>.url}.
func (g *giteaSteps) Repository(ctx context.Context, name string, files map[string]string) error {
	if err := g.start(ctx); err != nil {
		return err
	}
	if _, taken := g.repos[name]; taken {
		return fmt.Errorf("%w: the scenario has a repository %q already", ErrGiteaStep, name)
	}
	repo := name + "-" + strconv.FormatInt(g.w.Suite.Deps.Serial(), 10)
	if _, err := g.gitea.CreateRepository(ctx, repo, files); err != nil {
		return err //nolint:wrapcheck // Gitea names the refusal
	}
	g.repos[name] = repo
	if g.w.IDs != nil {
		url, err := g.cloneURL(repo)
		if err != nil {
			return err
		}
		g.w.IDs[name+".url"] = url
	}
	return nil
}

// cloneURL is the URL the scenario's server clones repo from: Gitea's own
// for a server the scenario starts on the host, and on the deployed target
// the origin the deployment's server reaches Gitea at on its network.
func (g *giteaSteps) cloneURL(repo string) (string, error) {
	url := g.gitea.CloneURL(repo)
	if !g.w.Deployed() {
		return url, nil
	}
	m := g.w.Suite.Deployment
	if m == nil || m.Services == nil || m.Services.Gitea.NetworkURL == "" {
		return "", fmt.Errorf("%w: the deployment names no Gitea URL its server reaches", ErrGiteaStep)
	}
	return m.Services.Gitea.NetworkURL + strings.TrimPrefix(url, g.gitea.URL), nil
}

func (g *giteaSteps) repo(name string) (string, error) {
	repo, ok := g.repos[name]
	if !ok {
		return "", fmt.Errorf("%w: no repository %q in this scenario", ErrGiteaStep, name)
	}
	return repo, nil
}

// Write commits files to branch of name, creating branch from main when
// it does not exist.
func (g *giteaSteps) Write(ctx context.Context, branch, name string, files map[string]string) error {
	repo, err := g.repo(name)
	if err != nil {
		return err
	}
	message := "write " + strconv.Itoa(len(files)) + " files"
	for path := range files {
		if len(files) == 1 {
			message = "write " + path
		}
	}
	_, err = g.gitea.Commit(ctx, repo, branch, files, message)
	return err //nolint:wrapcheck // Gitea names the refusal
}

// Head is the head of branch of name.
func (g *giteaSteps) Head(ctx context.Context, branch, name string) (string, error) {
	repo, err := g.repo(name)
	if err != nil {
		return "", err
	}
	return g.gitea.Head(ctx, repo, branch) //nolint:wrapcheck // Gitea names the refusal
}

// Source is the members of a stack that tracks main of name through its
// clone URL.
func (g *giteaSteps) Source(name string) (string, error) {
	repo, err := g.repo(name)
	if err != nil {
		return "", err
	}
	url, err := g.cloneURL(repo)
	if err != nil {
		return "", err
	}
	return jsonMembers("provider", "GIT", "repository", name, "repositoryURL", url, "branch", g.Branch(name)), nil
}

// Branch is main, the branch every Gitea repository is created with.
func (*giteaSteps) Branch(string) string { return "main" }
