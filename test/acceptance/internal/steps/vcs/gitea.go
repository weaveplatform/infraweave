package vcs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// giteaSteps seed and read the scenario's repositories on the @vcs Gitea.
// A scenario names its repositories, and each name maps to a repository of
// the scenario's own, so scenarios running in parallel never share one.
//
// ref: decision 0016
type giteaSteps struct {
	w     *harness.World
	gitea *deps.Gitea
	// repos maps a scenario's repository name to the repository Gitea holds.
	repos map[string]string
	// last is each repository's newest commit the scenario made.
	last map[string]string
	// kept are commit SHAs the scenario kept by name.
	kept map[string]string
}

func (g *giteaSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^a Gitea repository "([^"]+)" with the files:$`, g.repository)
	harness.ProcessOnly(sc, `^a commit to "([^"]+)" of "([^"]+)" changing "([^"]+)"$`, g.commit)
	sc.Step(`^a commit to "([^"]+)" of "([^"]+)" writing "([^"]+)":$`, g.writeFile)
	sc.Step(`^a commit to "([^"]+)" of "([^"]+)" writing the files:$`, g.writeFiles)
	sc.Step(`^the head of "([^"]+)" of "([^"]+)" is kept as "([^"]+)"$`, g.keepHead)
	sc.Step(`^the head of "([^"]+)" of "([^"]+)" is its last commit$`, g.headIsLast)
	sc.Step(`^the commits kept as "([^"]+)" and "([^"]+)" differ$`, g.differ)
	sc.Step(`^the commits kept as "([^"]+)" and "([^"]+)" are the same$`, g.same)
}

// ErrGiteaStep reports a repository or commit a step names that the
// scenario has not made, or a head that is not the one expected.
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
	g.repos, g.last, g.kept = map[string]string{}, map[string]string{}, map[string]string{}
	return nil
}

func (g *giteaSteps) repository(ctx context.Context, name string, table *godog.Table) error {
	if err := g.start(ctx); err != nil {
		return err
	}
	files := map[string]string{}
	for i, row := range table.Rows {
		if len(row.Cells) != 2 {
			return fmt.Errorf("%w: row %d: want path and content", ErrGiteaStep, i+1)
		}
		files[row.Cells[0].Value] = row.Cells[1].Value
	}
	repo := name + "-" + strconv.FormatInt(g.w.Suite.Deps.Serial(), 10)
	sha, err := g.gitea.CreateRepository(ctx, repo, files)
	if err != nil {
		return err
	}
	g.repos[name], g.last[name] = repo, sha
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

// commit changes path on branch to content no earlier commit wrote, so
// every commit has a tree of its own.
func (g *giteaSteps) commit(ctx context.Context, branch, name, path string) error {
	repo, err := g.repo(name)
	if err != nil {
		return err
	}
	content := "change " + strconv.FormatInt(g.w.Suite.Deps.Serial(), 10) + "\n"
	sha, err := g.gitea.Commit(ctx, repo, branch, map[string]string{path: content}, "change "+path)
	if err != nil {
		return err
	}
	g.last[name] = sha
	return nil
}

// writeFile commits the supplied source verbatim, so a run can read a
// repository configuration at a named immutable commit.
func (g *giteaSteps) writeFile(ctx context.Context, branch, name, path string, content *godog.DocString) error {
	repo, err := g.repo(name)
	if err != nil {
		return err
	}
	sha, err := g.gitea.Commit(ctx, repo, branch,
		map[string]string{path: g.w.Resolve(content.Content)}, "write "+path)
	if err != nil {
		return err
	}
	g.last[name] = sha
	return nil
}

// writeFiles commits each path of table with its content in one commit,
// so one push changes several stacks' project roots together.
func (g *giteaSteps) writeFiles(ctx context.Context, branch, name string, table *godog.Table) error {
	repo, err := g.repo(name)
	if err != nil {
		return err
	}
	files := map[string]string{}
	for i, row := range table.Rows {
		if len(row.Cells) != 2 {
			return fmt.Errorf("%w: row %d: want path and content", ErrGiteaStep, i+1)
		}
		files[row.Cells[0].Value] = g.w.Resolve(row.Cells[1].Value)
	}
	sha, err := g.gitea.Commit(ctx, repo, branch, files, "write "+strconv.Itoa(len(files))+" files")
	if err != nil {
		return err
	}
	g.last[name] = sha
	return nil
}

func (g *giteaSteps) head(ctx context.Context, branch, name string) (string, error) {
	repo, err := g.repo(name)
	if err != nil {
		return "", err
	}
	return g.gitea.Head(ctx, repo, branch)
}

func (g *giteaSteps) keepHead(ctx context.Context, branch, name, key string) error {
	sha, err := g.head(ctx, branch, name)
	if err != nil {
		return err
	}
	g.kept[key] = sha
	if g.w.IDs != nil {
		g.w.IDs[key] = sha
	}
	return nil
}

func (g *giteaSteps) headIsLast(ctx context.Context, branch, name string) error {
	sha, err := g.head(ctx, branch, name)
	if err != nil {
		return err
	}
	if sha != g.last[name] {
		return fmt.Errorf(
			"%w: head of %s of %s is %s, want %s",
			ErrGiteaStep,
			branch,
			name,
			sha,
			g.last[name],
		)
	}
	return nil
}

func (g *giteaSteps) differ(a, b string) error {
	if g.kept[a] == "" || g.kept[b] == "" {
		return fmt.Errorf("%w: %q and %q are not both kept", ErrGiteaStep, a, b)
	}
	if g.kept[a] == g.kept[b] {
		return fmt.Errorf("%w: %q and %q are both %s", ErrGiteaStep, a, b, g.kept[a])
	}
	return nil
}

func (g *giteaSteps) same(a, b string) error {
	if g.kept[a] == "" || g.kept[a] != g.kept[b] {
		return fmt.Errorf("%w: %q is %s and %q is %s", ErrGiteaStep, a, g.kept[a], b, g.kept[b])
	}
	return nil
}
