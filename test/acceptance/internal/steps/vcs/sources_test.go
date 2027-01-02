package vcs

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cucumber/godog"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	sourcelab "github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// gitRepositoryFeature drives every Git repository step on the local
// machine's sourceHost.
const gitRepositoryFeature = `Feature: Git repository steps
  Scenario: A scenario seeds, changes and reads its Git repository
    Given a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    When the file "main.tf" of the Git repository "infra" becomes:
      """
      # {prefix}changed
      """
    Then the head of "main" of "infra" is its last commit
    And the head of "main" of "infra" is kept as "changed"
    And the commits kept as "seed" and "changed" differ
    When a commit to "main" of "infra" writing the files:
      | a.tf | # a |
      | b.tf | # b |
    And a commit to "dev" of "infra" writing "dev.tf":
      """
      # dev
      """
    Then the head of "dev" of "infra" is its last commit
    And the head of "main" of "infra" is kept as "files"
    And the commits kept as "files" and "files" are the same
`

// The Git repository steps run on Gitea on the local machine, as they
// did under the step text that named it: a repository of the scenario's
// own on main, whose stack members name its clone URL.
func TestAccGitRepositoryStepIsServedByGitea(t *testing.T) {
	d := &deps.Dependencies{}
	t.Cleanup(func() { _ = d.Close(t.Context()) })
	w := &harness.World{Suite: &harness.Suite{Deps: d, T: t}, IDs: map[string]string{harness.PrefixID: ""}, Tags: []string{"@vcs"}}
	gitea := &giteaSteps{w: w}
	status := godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) { (&sourceSteps{w: w, gitea: gitea}).register(sc) },
		Options: &godog.Options{
			Format: "progress", Output: io.Discard, Strict: true,
			FeatureContents: []godog.Feature{{Name: "git_repository.feature", Contents: []byte(gitRepositoryFeature)}},
		},
	}.Run()
	if status != 0 {
		t.Fatalf("the Git repository feature exited %d", status)
	}
	repo := gitea.repos["infra"]
	if repo == "" || w.IDs["infra.url"] != gitea.gitea.CloneURL(repo) {
		t.Fatalf("infra is %q at %q", repo, w.IDs["infra.url"])
	}
	var stack map[string]string
	if err := json.Unmarshal([]byte("{"+w.IDs["infra.source"]+"}"), &stack); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"provider": "GIT", "repository": "infra", "repositoryURL": w.IDs["infra.url"], "branch": "main"}
	if !maps.Equal(stack, want) {
		t.Errorf("the stack members are %s", w.IDs["infra.source"])
	}
	head, err := gitea.gitea.Head(t.Context(), repo, "main")
	if err != nil || head != w.IDs["files"] || head == w.IDs["changed"] {
		t.Errorf("main's head is %s, %v; kept %s after %s", head, err, w.IDs["files"], w.IDs["changed"])
	}
}

// testAppKey is a new RSA key in PKCS#8 PEM, as the test GitHub App's.
func testAppKey(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// The GitHub sources push each scenario repository as an orphan branch
// of the run's repository with the admin token as the Authorization
// header alone, create the App's integration once in the scenario's
// space, give a stack the members the live lab's GitHub stack names, and
// delete the integration and every branch after the scenario.
func TestUnitGitHubSourcesBuildTheStackMembersOfTheAppIntegration(t *testing.T) {
	const (
		organization = "lab-org"
		token        = "ghs-admin-token-of-the-organization"
		prefix       = "acc-0123abcd-"
	)
	name := "infraweave-lab-iw-lab-0123-sources"
	key := testAppKey(t)
	t.Setenv(githubapp.EnvAppID, "4242")
	t.Setenv(githubapp.EnvAppKey, key)
	origin := newGitStandIn(t, organization, name)
	w := &harness.World{
		Suite: &harness.Suite{T: t}, Dir: t.TempDir(),
		IDs: map[string]string{harness.PrefixID: prefix, harness.SpaceID: "01JRUNSPACE0000000000000000"},
	}
	sources := deployment.Sources{Provider: "github", Organization: organization, Name: name, URL: deployment.SourcesURL(organization, name)}

	t.Setenv("LAB_GITHUB_ADMIN_TOKEN", "")
	if _, err := newGitHubSources(w, sources); err == nil || !strings.Contains(err.Error(), "LAB_GITHUB_ADMIN_TOKEN") {
		t.Errorf("sources without the organization's admin token: %v", err)
	}
	t.Setenv("LAB_GITHUB_ADMIN_TOKEN", token)

	g, err := newGitHubSources(w, sources)
	if err != nil {
		t.Fatal(err)
	}
	g.native.GitOrigin = origin.URL
	api := &apiStandIn{}
	g.api = api.do

	ctx := t.Context()
	if err := g.Repository(ctx, "infra", map[string]string{"main.tf": "terraform {}\n", "modules/net/main.tf": "# net\n"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Repository(ctx, "app", map[string]string{"main.tf": "# app\n"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Repository(ctx, "app", map[string]string{"main.tf": "# again\n"}); err == nil {
		t.Error("a second repository of one name was created")
	}
	if !slices.Equal(api.requests, []string{"POST /api/v1/github-enterprise-integrations"}) {
		t.Fatalf("the API received %v; want one integration", api.requests)
	}
	derived, err := githubapp.DeriveAppKey("4242", []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := api.bodies[0].(map[string]any)
	custom, _ := body["customInput"].(map[string]any)
	if body["appID"] != "4242" || body["privateKey"] != key || body["webhookSecret"] != derived.Secret() ||
		body["apiHost"] != "https://api.github.com" || body["userFacingHost"] != "https://github.com" ||
		custom["name"] != prefix+"sources" || custom["spaceID"] != w.IDs[harness.SpaceID] || custom["vcsChecks"] != "INDIVIDUAL" {
		t.Errorf("the integration body is %v", body)
	}

	source, err := g.Source("infra")
	if err != nil {
		t.Fatal(err)
	}
	var stack map[string]string
	if err := json.Unmarshal([]byte("{"+source+"}"), &stack); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"vcsIntegrationId": "01JINTEGRATION0000000000000", "provider": "GITHUB",
		"namespace": organization, "repository": name, "branch": prefix + "infra",
	}
	if !maps.Equal(stack, want) || g.Branch("infra") != prefix+"infra" {
		t.Errorf("the stack members are %s", source)
	}

	seed, found := origin.branch(t, prefix+"infra")
	if !found {
		t.Fatal("the orphan branch was not pushed")
	}
	first, err := object.GetCommit(origin.storage, seed)
	if err != nil {
		t.Fatal(err)
	}
	if first.NumParents() != 0 || !holds(t, first, "main.tf", "modules/net/main.tf") {
		t.Errorf("the branch's first commit has %d parents", first.NumParents())
	}
	if _, found := origin.branch(t, "main"); found {
		t.Error("the sources pushed main")
	}

	if err := g.Write(ctx, "main", "infra", map[string]string{"main.tf": "# changed\n"}); err != nil {
		t.Fatal(err)
	}
	head, err := g.Head(ctx, "main", "infra")
	if err != nil {
		t.Fatal(err)
	}
	pushed, _ := origin.branch(t, prefix+"infra")
	if head != pushed.String() || head == seed.String() {
		t.Errorf("the head is %s; the branch is at %s after %s", head, pushed, seed)
	}
	second, err := object.GetCommit(origin.storage, pushed)
	if err != nil {
		t.Fatal(err)
	}
	if second.NumParents() != 1 || second.ParentHashes[0] != seed || !holds(t, second, "main.tf", "modules/net/main.tf") {
		t.Errorf("the write's commit has parents %v", second.ParentHashes)
	}
	if _, err := g.Source("missing"); err == nil {
		t.Error("a repository the scenario never made has stack members")
	}

	if err := g.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if api.requests[len(api.requests)-1] != "DELETE /api/v1/github-enterprise-integrations/01JINTEGRATION0000000000000" {
		t.Errorf("the API received %v", api.requests)
	}
	for _, b := range []string{prefix + "infra", prefix + "app"} {
		if _, found := origin.branch(t, b); found {
			t.Errorf("%s is still there", b)
		}
	}
	if err := g.cleanup(ctx); err != nil {
		t.Errorf("a second cleanup: %v", err)
	}

	requests := origin.received()
	if len(requests) == 0 {
		t.Fatal("the origin received no Git request")
	}
	for _, r := range requests {
		if strings.Contains(r.URL, token) || strings.Contains(r.URL, "x-access-token") {
			t.Errorf("a Git request's URL holds the credential: %s", r.URL)
		}
		if r.Authorization == "" {
			t.Errorf("a Git request carries no credential: %s", r.URL)
		}
	}
	for _, b := range api.bodies {
		if raw, _ := json.Marshal(b); strings.Contains(string(raw), token) {
			t.Error("the deployment received the admin token")
		}
	}
	_ = filepath.WalkDir(w.Dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		if raw, _ := repofiles.Read(t, path); strings.Contains(string(raw), token) {
			t.Errorf("%s holds the admin token", path)
		}
		return nil
	})
	if g.native.String() != "[native lab client]" {
		t.Error("the lab client formats its configuration")
	}
}

// In a vcs provider phase the provider's test environment replaces
// INFRAWEAVE_TEST_VCS_* and SEED_* with its own lab's: here Bitbucket
// Cloud's, as the run's bitbucket-cloud phase names them. The sources
// host still reaches the manifest's GitHub repository, as the hosting
// environment's test GitHub App, and pushes with the organization's admin
// token.
func TestUnitGitHubSourcesInAProviderPhaseReachTheManifestsRepository(t *testing.T) {
	const (
		organization = "lab-org"
		admin        = "ghs-admin-token-of-the-organization"
		prefix       = "acc-0123abcd-"
	)
	name := "iw-lab-69c099a21537b82702538dce4f468476-sources"
	key := testAppKey(t)
	for variable, value := range map[string]string{
		sourcelab.EnvUser: "lab@example.test", sourcelab.EnvToken: "bitbucket-api-token",
		sourcelab.EnvNamespace: "lab-workspace", sourcelab.EnvRepository: "infraweave-lab-1797898542-69c099a21537",
		"SEED_USER": "x-bitbucket-api-token-auth", "SEED_TOKEN": "bitbucket-api-token",
		githubapp.EnvAppID: "4242", githubapp.EnvAppKey: key, "LAB_GITHUB_ADMIN_TOKEN": admin,
	} {
		t.Setenv(variable, value)
	}
	origin := newGitStandIn(t, organization, name)
	w := &harness.World{
		Suite: &harness.Suite{T: t}, Dir: t.TempDir(),
		IDs: map[string]string{harness.PrefixID: prefix, harness.SpaceID: "01JRUNSPACE0000000000000000"},
	}
	sources := deployment.Sources{Provider: "github", Organization: organization, Name: name, URL: deployment.SourcesURL(organization, name)}
	g, err := newGitHubSources(w, sources)
	if err != nil {
		t.Fatal(err)
	}
	g.native.GitOrigin = origin.URL
	api := &apiStandIn{}
	g.api = api.do
	if err := g.Repository(t.Context(), "infra", map[string]string{"main.tf": "terraform {}\n"}); err != nil {
		t.Fatal(err)
	}
	if _, found := origin.branch(t, prefix+"infra"); !found {
		t.Fatalf("the manifest's repository %s/%s holds no branch %s", organization, name, prefix+"infra")
	}
	body, _ := api.bodies[0].(map[string]any)
	if body["appID"] != "4242" || body["privateKey"] != key {
		t.Errorf("the sources integration is App %v, not the hosting environment's test GitHub App", body["appID"])
	}
	push := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+admin))
	for _, r := range origin.received() {
		if r.Authorization != push {
			t.Errorf("a Git request to the sources repository carries %q, not the organization's admin token", r.Authorization)
		}
	}
	source, err := g.Source("infra")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(source, `"namespace":"`+organization+`"`) || !strings.Contains(source, `"repository":"`+name+`"`) {
		t.Errorf("the stack members %s do not name the manifest's repository", source)
	}
	if err := g.cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// holds reports whether c's tree holds exactly paths.
func holds(t *testing.T, c *object.Commit, paths ...string) bool {
	t.Helper()
	tree, err := c.Tree()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = tree.Files().ForEach(func(f *object.File) error { got = append(got, f.Name); return nil })
	slices.Sort(got)
	return slices.Equal(got, paths)
}
