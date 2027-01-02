package vcs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
	lab "github.com/weaveplatform/infraweave/test/lab/vcslive"
)

// sourceHost holds a scenario's Git repositories: Gitea on the local
// machine, and on a cloud deployment the run's private GitHub repository,
// which the hosting environment's test GitHub App reaches.
type sourceHost interface {
	// Repository creates the scenario's repository name holding files.
	Repository(ctx context.Context, name string, files map[string]string) error
	// Write commits files to branch of name in one commit.
	Write(ctx context.Context, branch, name string, files map[string]string) error
	// Head is the head of branch of name.
	Head(ctx context.Context, branch, name string) (string, error)
	// Source is the JSON members, without braces, a stack's body needs to
	// track name: its provider, repository and branch, and on GitHub the
	// integration the stack reaches it through.
	Source(name string) (string, error)
	// Branch is the branch of name a stack tracks.
	Branch(name string) string
}

// ErrSourceStep reports a repository or commit a step names that the
// scenario has not made, or a head that is not the one expected.
var ErrSourceStep = errors.New("git repository step")

// sourceSteps are the steps that seed and read a scenario's Git
// repositories on whichever sourceHost the run has: the run's GitHub
// repository when the deployment manifest has a sources section, Gitea
// otherwise. A scenario names its repositories, and each name maps to a
// repository or branch of the scenario's own, so scenarios running in
// parallel never share one.
type sourceSteps struct {
	w      *harness.World
	gitea  *giteaSteps
	github *githubSources
	// last is each repository's newest commit the scenario made.
	last map[string]string
	// kept are commit SHAs the scenario kept by name.
	kept map[string]string
}

func (s *sourceSteps) register(sc *godog.ScenarioContext) {
	s.last, s.kept = map[string]string{}, map[string]string{}
	sc.Step(`^a Git repository "([^"]+)" with the files:$`, s.repository)
	sc.Step(`^a Git repository "([^"]+)" holding the fixtures "([^"]+)" beside the files:$`, s.repositoryWithFixtures)
	harness.ProcessOnly(sc, `^a commit to "([^"]+)" of "([^"]+)" changing "([^"]+)"$`, s.commit)
	sc.Step(`^a commit to "([^"]+)" of "([^"]+)" writing "([^"]+)":$`, s.writeFile)
	sc.Step(`^a commit to "([^"]+)" of "([^"]+)" writing the files:$`, s.writeFiles)
	sc.Step(`^the file "([^"]+)" of the Git repository "([^"]+)" becomes:$`, s.becomes)
	sc.Step(`^the head of "([^"]+)" of "([^"]+)" is kept as "([^"]+)"$`, s.keepHead)
	sc.Step(`^the head of "([^"]+)" of "([^"]+)" is its last commit$`, s.headIsLast)
	sc.Step(`^the commits kept as "([^"]+)" and "([^"]+)" differ$`, s.differ)
	sc.Step(`^the commits kept as "([^"]+)" and "([^"]+)" are the same$`, s.same)
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if s.github == nil {
			return ctx, nil
		}
		return ctx, s.github.cleanup(context.WithoutCancel(ctx))
	})
}

// host is the run's sourceHost.
func (s *sourceSteps) host() (sourceHost, error) {
	m := s.w.Suite.Deployment
	if m == nil || m.Sources == nil {
		return s.gitea, nil
	}
	if s.github == nil {
		g, err := newGitHubSources(s.w, *m.Sources)
		if err != nil {
			return nil, err
		}
		s.github = g
	}
	return s.github, nil
}

func (s *sourceSteps) repository(ctx context.Context, name string, table *godog.Table) error {
	files, err := tableFiles(table, func(v string) string { return v })
	if err != nil {
		return err
	}
	return s.create(ctx, name, files)
}

// repositoryWithFixtures creates name holding the table's files and each
// of the comma-separated fixtures, a path below test/fixtures, at its base
// name in the repository's root, so a run's hook runs a committed script
// as the repository's own.
func (s *sourceSteps) repositoryWithFixtures(ctx context.Context, name, fixtures string, table *godog.Table) error {
	files, err := tableFiles(table, func(v string) string { return v })
	if err != nil {
		return err
	}
	for p := range strings.SplitSeq(fixtures, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		b, err := repofiles.Read(s.w.Suite.T, "test/fixtures/"+p)
		if err != nil {
			return fmt.Errorf("%w: the fixture %s: %w", ErrSourceStep, p, err)
		}
		files[path.Base(p)] = string(b)
	}
	return s.create(ctx, name, files)
}

// create makes name holding files on the run's host and keeps its source
// as {name.source} and its head.
func (s *sourceSteps) create(ctx context.Context, name string, files map[string]string) error {
	h, err := s.host()
	if err != nil {
		return err
	}
	if err := h.Repository(ctx, name, files); err != nil {
		return err
	}
	source, err := h.Source(name)
	if err != nil {
		return err
	}
	if s.w.IDs != nil {
		s.w.IDs[name+".source"] = source
	}
	return s.recordHead(ctx, h, h.Branch(name), name)
}

// recordHead keeps branch's head as name's last commit.
func (s *sourceSteps) recordHead(ctx context.Context, h sourceHost, branch, name string) error {
	sha, err := h.Head(ctx, branch, name)
	if err != nil {
		return err
	}
	s.last[name] = sha
	return nil
}

func (s *sourceSteps) write(ctx context.Context, branch, name string, files map[string]string) error {
	if _, ok := s.last[name]; !ok {
		return fmt.Errorf("%w: no repository %q in this scenario", ErrSourceStep, name)
	}
	h, err := s.host()
	if err != nil {
		return err
	}
	if err := h.Write(ctx, branch, name, files); err != nil {
		return err
	}
	return s.recordHead(ctx, h, branch, name)
}

// commit changes path on branch to content no earlier commit wrote, so
// every commit has a tree of its own.
func (s *sourceSteps) commit(ctx context.Context, branch, name, path string) error {
	content := "change " + strconv.FormatInt(s.w.Suite.Deps.Serial(), 10) + "\n"
	return s.write(ctx, branch, name, map[string]string{path: content})
}

// writeFile commits the supplied source verbatim, so a run can read a
// repository configuration at a named immutable commit.
func (s *sourceSteps) writeFile(ctx context.Context, branch, name, path string, content *godog.DocString) error {
	return s.write(ctx, branch, name, map[string]string{path: s.w.Resolve(content.Content)})
}

// becomes commits the supplied content of path to the branch name's
// stacks track.
func (s *sourceSteps) becomes(ctx context.Context, path, name string, content *godog.DocString) error {
	h, err := s.host()
	if err != nil {
		return err
	}
	return s.write(ctx, h.Branch(name), name, map[string]string{path: s.w.Resolve(content.Content)})
}

// writeFiles commits each path of table with its content in one commit,
// so one push changes several stacks' project roots together.
func (s *sourceSteps) writeFiles(ctx context.Context, branch, name string, table *godog.Table) error {
	files, err := tableFiles(table, s.w.Resolve)
	if err != nil {
		return err
	}
	return s.write(ctx, branch, name, files)
}

func tableFiles(table *godog.Table, resolve func(string) string) (map[string]string, error) {
	files := map[string]string{}
	for i, row := range table.Rows {
		if len(row.Cells) != 2 {
			return nil, fmt.Errorf("%w: row %d: want path and content", ErrSourceStep, i+1)
		}
		files[row.Cells[0].Value] = resolve(row.Cells[1].Value)
	}
	return files, nil
}

func (s *sourceSteps) head(ctx context.Context, branch, name string) (string, error) {
	if _, ok := s.last[name]; !ok {
		return "", fmt.Errorf("%w: no repository %q in this scenario", ErrSourceStep, name)
	}
	h, err := s.host()
	if err != nil {
		return "", err
	}
	return h.Head(ctx, branch, name)
}

func (s *sourceSteps) keepHead(ctx context.Context, branch, name, key string) error {
	sha, err := s.head(ctx, branch, name)
	if err != nil {
		return err
	}
	s.kept[key] = sha
	if s.w.IDs != nil {
		s.w.IDs[key] = sha
	}
	return nil
}

func (s *sourceSteps) headIsLast(ctx context.Context, branch, name string) error {
	sha, err := s.head(ctx, branch, name)
	if err != nil {
		return err
	}
	if sha != s.last[name] {
		return fmt.Errorf("%w: head of %s of %s is %s, want %s", ErrSourceStep, branch, name, sha, s.last[name])
	}
	return nil
}

func (s *sourceSteps) differ(a, b string) error {
	if s.kept[a] == "" || s.kept[b] == "" {
		return fmt.Errorf("%w: %q and %q are not both kept", ErrSourceStep, a, b)
	}
	if s.kept[a] == s.kept[b] {
		return fmt.Errorf("%w: %q and %q are both %s", ErrSourceStep, a, b, s.kept[a])
	}
	return nil
}

func (s *sourceSteps) same(a, b string) error {
	if s.kept[a] == "" || s.kept[a] != s.kept[b] {
		return fmt.Errorf("%w: %q is %s and %q is %s", ErrSourceStep, a, s.kept[a], b, s.kept[b])
	}
	return nil
}

// jsonMembers is the JSON object members of keys and their string
// values, in order, without braces.
func jsonMembers(pairs ...string) string {
	members := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		k, _ := json.Marshal(pairs[i])
		v, _ := json.Marshal(pairs[i+1])
		members = append(members, string(k)+":"+string(v))
	}
	return strings.Join(members, ",")
}

// The variables the cloud run's job sets for the sources repository, which
// no vcs provider phase replaces: a phase's test environment names its own
// provider's lab in INFRAWEAVE_TEST_VCS_* and SEED_*. The organization's
// admin token, which the scenarios push with as user sourcesPushUser,
// never reaches the deployment, whose worker clones with the installation
// token the product mints through the hosting environment's test GitHub
// App, githubapp.EnvAppID and githubapp.EnvAppKey.
const (
	// envAdminToken is the hosted github provider's EnvAdminToken.
	envAdminToken   = "LAB_GITHUB_ADMIN_TOKEN" //nolint:gosec // a variable's name
	sourcesPushUser = "x-access-token"
)

// The hosts the test GitHub App's integration names.
const (
	gitHubAPIHost        = "https://api.github.com"
	gitHubUserFacingHost = "https://github.com"
)

// sourcesAPI is the scenario's request to the deployment through the
// token its steps exchanged.
type sourcesAPI func(ctx context.Context, method, path string, body any) (harness.Response, error)

// githubSources is the run's private GitHub repository as a sourceHost.
// Each scenario repository is an orphan branch of it named for the
// scenario's prefix, which every branch name a step gives maps to, and
// the scenario's stacks track it through the test GitHub App, created
// once per scenario as an integration of the scenario's space.
type githubSources struct {
	w       *harness.World
	sources deployment.Sources
	native  *lab.Native
	// credential is the organization's admin token, which the pushes
	// send as their Authorization header alone.
	credential lab.GitCredentials
	// appID and appKey are the test GitHub App's ID and private key.
	appID, appKey string
	api           sourcesAPI

	mu sync.Mutex
	// integration is the ID of the scenario's App integration.
	integration string
	// branches maps each scenario repository to its branch.
	branches map[string]string
}

func newGitHubSources(w *harness.World, sources deployment.Sources) (*githubSources, error) {
	appID, appKey := os.Getenv(githubapp.EnvAppID), os.Getenv(githubapp.EnvAppKey)
	credential := lab.GitCredentials{User: sourcesPushUser, Token: os.Getenv(envAdminToken)}
	if appID == "" || appKey == "" || credential.Token == "" {
		return nil, fmt.Errorf("%w: %s, %s and %s must name the test GitHub App and the organization's admin token",
			ErrSourceStep, githubapp.EnvAppID, githubapp.EnvAppKey, envAdminToken)
	}
	native, err := lab.NewNative(w.Suite.T, lab.NativeConfig{
		Provider: "github", Namespace: sources.Organization, Repository: sources.Name, User: credential.User, Token: credential.Token,
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // the lab names no credential
	}
	api := func(ctx context.Context, method, path string, body any) (harness.Response, error) {
		return w.Do(ctx, "A", "h", method, path, body)
	}
	return &githubSources{w: w, sources: sources, native: native, credential: credential, appID: appID, appKey: appKey, api: api, branches: map[string]string{}}, nil
}

// Repository pushes name's files as the first commit of an orphan branch,
// then, once per scenario, creates the App's integration.
func (g *githubSources) Repository(ctx context.Context, name string, files map[string]string) error {
	branch := g.w.IDs[harness.PrefixID] + name
	g.mu.Lock()
	_, taken := g.branches[name]
	if !taken {
		g.branches[name] = branch
	}
	g.mu.Unlock()
	if taken {
		return fmt.Errorf("%w: the scenario has a repository %q already", ErrSourceStep, name)
	}
	if _, err := g.native.PushBranch(ctx, g.w.Suite.T, g.w.Dir, branch, files, true, g.credential); err != nil {
		return err //nolint:wrapcheck // the lab names only the operation and status
	}
	return g.integrate(ctx)
}

// integrate creates the scenario's App integration, the body the live
// lab's GitHub setup posts, in the scenario's space. It is a non-default
// integration, since a default one belongs in the account's top space
// and there is one per provider, so concurrent scenarios would contend
// for it; a non-default integration needs multiple-vcs-integrations,
// which the lab organization's onboarded tier holds.
func (g *githubSources) integrate(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.integration != "" {
		return nil
	}
	key, err := githubapp.DeriveAppKey(g.appID, []byte(g.appKey))
	if err != nil {
		return err //nolint:wrapcheck // the App's key names itself
	}
	body := map[string]any{
		"customInput": map[string]any{
			"name": g.w.IDs[harness.PrefixID] + "sources", "spaceID": g.w.IDs[harness.SpaceID], "isDefault": false, "vcsChecks": "INDIVIDUAL",
		},
		"apiHost": gitHubAPIHost, "userFacingHost": gitHubUserFacingHost,
		"appID": g.appID, "privateKey": g.appKey, "webhookSecret": key.Secret(),
	}
	response, err := g.api(ctx, http.MethodPost, "/api/v1/github-enterprise-integrations", body)
	if err != nil {
		return fmt.Errorf("%w: create the sources integration: %w", ErrSourceStep, err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if response.Status != http.StatusCreated || json.Unmarshal(response.Body, &created) != nil || created.ID == "" {
		return fmt.Errorf("%w: create the sources integration answered %d: %s", ErrSourceStep, response.Status, response.Body)
	}
	g.integration = created.ID
	return nil
}

func (g *githubSources) branch(name string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	b, ok := g.branches[name]
	if !ok {
		return "", fmt.Errorf("%w: no repository %q in this scenario", ErrSourceStep, name)
	}
	return b, nil
}

// Write commits files to name's branch, whatever branch the step names:
// the scenario's repository is that one branch.
func (g *githubSources) Write(ctx context.Context, _, name string, files map[string]string) error {
	b, err := g.branch(name)
	if err != nil {
		return err
	}
	_, err = g.native.PushBranch(ctx, g.w.Suite.T, g.w.Dir, b, files, false, g.credential)
	return err //nolint:wrapcheck // the lab names only the operation and status
}

// Head is the head of name's branch, whatever branch the step names.
func (g *githubSources) Head(ctx context.Context, _, name string) (string, error) {
	b, err := g.branch(name)
	if err != nil {
		return "", err
	}
	return g.native.BranchHead(ctx, g.w.Suite.T, b, g.credential) //nolint:wrapcheck // the lab names only the operation and status
}

// Source is the members the live lab's GitHub stack body names: the
// integration, the provider, the organization, the run's repository and
// name's branch.
func (g *githubSources) Source(name string) (string, error) {
	b, err := g.branch(name)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	integration := g.integration
	g.mu.Unlock()
	if integration == "" {
		return "", fmt.Errorf("%w: the scenario has no sources integration", ErrSourceStep)
	}
	return jsonMembers(
		"vcsIntegrationId", integration, "provider", "GITHUB",
		"namespace", g.sources.Organization, "repository", g.sources.Name, "branch", b,
	), nil
}

// Branch is name's branch of the run's repository.
func (g *githubSources) Branch(name string) string {
	b, _ := g.branch(name)
	return b
}

// cleanup deletes the scenario's integration, which detaches its stacks,
// and every branch it pushed, and returns every failure.
func (g *githubSources) cleanup(ctx context.Context) error {
	g.mu.Lock()
	integration, branches := g.integration, slices.Sorted(maps.Values(g.branches))
	g.integration, g.branches = "", map[string]string{}
	g.mu.Unlock()
	var err error
	if integration != "" {
		response, derr := g.api(ctx, http.MethodDelete, "/api/v1/github-enterprise-integrations/"+integration, nil)
		switch {
		case derr != nil:
			err = fmt.Errorf("%w: delete the sources integration: %w", ErrSourceStep, derr)
		case response.Status >= 300 && response.Status != http.StatusNotFound:
			err = fmt.Errorf("%w: delete the sources integration answered %d", ErrSourceStep, response.Status)
		}
	}
	for _, b := range branches {
		err = errors.Join(err, g.native.DeleteBranch(ctx, g.w.Suite.T, b, g.credential))
	}
	return err
}
