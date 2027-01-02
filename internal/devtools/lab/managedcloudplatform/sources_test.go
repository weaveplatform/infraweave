package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// runSourcesRoot is the root every cloud environment.yaml lists as its
// run-sources stage.
const runSourcesRoot = "test/terraform/hosted-vcs-providers/github-run-sources"

// rootBlock is the body of the block of type and labels in the root
// file at rel, parsed as Terraform's native syntax, and the file's bytes.
func rootBlock(t *testing.T, rel, kind string, labels ...string) (*hclsyntax.Body, []byte) {
	t.Helper()
	src, err := repofiles.Read(t, filepath.Join(runSourcesRoot, rel))
	if err != nil {
		t.Fatal(err)
	}
	file, diags := hclsyntax.ParseConfig(src, rel, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	for _, b := range file.Body.(*hclsyntax.Body).Blocks { //nolint:forcetypeassert // hclsyntax parses into its own body
		if b.Type == kind && slices.Equal(b.Labels, labels) {
			return b.Body, src
		}
	}
	t.Fatalf("%s holds no %s %v", rel, kind, labels)
	return nil, nil
}

// expression is the source text of the attribute name of body.
func expression(t *testing.T, body *hclsyntax.Body, src []byte, name string) string {
	t.Helper()
	a, ok := body.Attributes[name]
	if !ok {
		t.Fatalf("no attribute %s", name)
	}
	return string(a.Expr.Range().SliceBytes(src))
}

// The run-sources root names its repository as the journal, the
// readback and the reaper derive it from the owner, and inventories it by
// the ID the readback reads.
func TestUnitTheRunSourcesRootNamesTheRepositoryTheJournalNames(t *testing.T) {
	repository, src := rootBlock(t, "main.tf", "resource", "github_repository", "sources")
	if got := expression(t, repository, src, "name"); got != `"infraweave-lab-${var.ownership.owner}-sources"` {
		t.Errorf("the repository's name is %s", got)
	}
	if got := expression(t, repository, src, "visibility"); got != `"private"` {
		t.Errorf("the repository's visibility is %s", got)
	}
	if got := journal.SourcesRepository("iw-lab-x"); got != "infraweave-lab-iw-lab-x-sources" {
		t.Errorf("the journal names the repository %s", got)
	}
	inventory, src := rootBlock(t, "outputs.tf", "output", "inventory")
	value := expression(t, inventory, src, "value")
	for _, want := range []string{
		`kind      = "github:repository"`,
		`id        = "${var.organization}/${github_repository.sources.name}"`,
	} {
		if !strings.Contains(strings.ReplaceAll(value, "\r\n", "\n"), want) {
			t.Errorf("the inventory output lacks %s:\n%s", want, value)
		}
	}
}

// Up applies the run-sources stage once the hosting deployment is ready
// and before any worker pool cloud, with the organization's admin token
// and login, keeps its state under runs/<owner>/run-sources/ and journals
// the repository the manifest names; Down destroys it before any stage
// but the credential federation stages applied after it, and reads it
// back absent.
func TestUnitTheRunSourcesStageIsAppliedAfterTheDeploymentAndDestroyedFirst(t *testing.T) {
	u := newUpRun(t)
	j, err := u.up(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ran := u.runner.router.events.list
	hosting, sources := slices.Index(ran, "hosting apply"), slices.Index(ran, "run-sources apply")
	if hosting < 0 || sources < hosting {
		t.Errorf("hosting applied at %d, run-sources at %d: %v", hosting, sources, ran)
	}
	for _, cloud := range u.env.env.ManagedCloudPlatform.WorkerPoolClouds {
		if cluster := slices.Index(ran, cloud+"/cluster apply"); cluster < sources {
			t.Errorf("%s's cluster applied at %d, before run-sources at %d", cloud, cluster, sources)
		}
	}
	env := u.runner.applyEnv[fake.RootRunSources]
	for _, want := range []string{"TF_VAR_token=controls-admin-token", "TF_VAR_organization=" + controlsOrganization} {
		if !slices.Contains(env, want) {
			t.Errorf("the run-sources apply lacks %s", want)
		}
	}
	for root, env := range u.runner.applyEnv {
		if root != fake.RootRunSources && slices.ContainsFunc(env, func(kv string) bool { return strings.Contains(kv, "controls-admin-token") }) {
			t.Errorf("the %s apply holds the admin token", root)
		}
	}
	owner := u.inv.run.Owner
	if status := j.Clouds["aws"].Stages[string(capabilityprofile.RootRunSources)]; status != stages.StatusApplied {
		t.Errorf("run-sources is %q", status)
	}
	key := runstate.OwnerKey(owner) + "/run-sources/variables.tfvars.json"
	raw, found, err := u.env.store.Get(t.Context(), key)
	if err != nil || !found {
		t.Fatalf("the store holds no %s: %v", key, err)
	}
	if strings.Contains(string(raw), "controls-admin-token") {
		t.Error("the run-sources variables file holds the admin token")
	}
	repository := controlsOrganization + "/" + journal.SourcesRepository(owner)
	if _, present, err := u.env.fakes.Clouds["aws"].Get(fake.KindGitHubRepository, repository); err != nil || !present {
		t.Fatalf("the organization holds no %s: %v", repository, err)
	}
	m, err := u.inv.platform.Attach(t.Context(), u.inv.run, j)
	if err != nil {
		t.Fatal(err)
	}
	want := deployment.Sources{
		Provider: "github", Organization: controlsOrganization, Name: journal.SourcesRepository(owner),
		URL: deployment.SourcesURL(controlsOrganization, journal.SourcesRepository(owner)),
	}
	if m.Sources == nil || *m.Sources != want {
		t.Errorf("the manifest's sources are %+v", m.Sources)
	}

	u.runner.router.events.list = nil
	c, err := u.inv.platform.Down(t.Context(), u.inv.run)
	if err != nil {
		t.Fatal(err)
	}
	var destroyed []string
	for _, event := range u.runner.router.events.list {
		if stage, ok := strings.CutSuffix(event, " destroy"); ok {
			destroyed = append(destroyed, stage)
		}
	}
	// Only the credential federation stages, applied after it, go first.
	after := slices.IndexFunc(destroyed, func(s string) bool {
		return !strings.HasSuffix(s, "/"+string(capabilityprofile.RootCredentialFederation))
	})
	if after < 0 || destroyed[after] != "run-sources" {
		t.Errorf("destroyed %v; want run-sources first after the credential federation stages", destroyed)
	}
	if _, present, err := u.env.fakes.Clouds["aws"].Get(fake.KindGitHubRepository, repository); err != nil || present {
		t.Errorf("the organization still holds %s: %v", repository, err)
	}
	var cleanup CloudCleanup
	if err := json.Unmarshal(c.Clouds["aws"], &cleanup); err != nil {
		t.Fatal(err)
	}
	if cleanup.Stages[string(capabilityprofile.RootRunSources)].State != stages.Destroyed {
		t.Errorf("run-sources teardown: %+v", cleanup.Stages[string(capabilityprofile.RootRunSources)])
	}
	if !slices.ContainsFunc(c.Externals, func(e journal.External) bool {
		return e.Kind == KindGitHubRepository && strings.HasSuffix(e.ID, journal.SourcesRepository(owner)) && e.Outcome == Absent
	}) {
		t.Errorf("the teardown read back no absent %s: %+v", repository, c.Externals)
	}
}

// Down parks the App's webhook a gherkin feature scenario leased and never restored, and
// removes its lease journal; one it cannot park fails the teardown.
func TestUnitDownParksALeftoverAppWebhook(t *testing.T) {
	u := newUpRun(t)
	if _, err := u.up(t.Context()); err != nil {
		t.Fatal(err)
	}
	key := []byte(u.env.getenv(githubapp.EnvAppKey))
	client, err := githubapp.NewAppHooksAt(controlsAppID, key, u.env.github.server.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	derived, err := githubapp.DeriveAppKey(controlsAppID, key)
	if err != nil {
		t.Fatal(err)
	}
	parked, err := githubapp.ParkingConfig(controlsParkedURL)
	if err != nil {
		t.Fatal(err)
	}
	lease := filepath.Join(u.inv.run.Directory, "app-hook-left.json")
	if _, err := githubapp.LeaseHook(t.Context(), client, derived, u.env.getenv(githubapp.EnvReady), parked, leasedHookURL, lease); err != nil {
		t.Fatal(err)
	}
	if !u.env.github.leased.Load() {
		t.Fatal("the lease left the App's webhook parked")
	}

	getenv := u.inv.platform.Getenv
	u.inv.platform.Getenv = func(name string) string {
		if name == githubapp.EnvAppKey {
			return ""
		}
		return getenv(name)
	}
	if _, err := u.inv.platform.Down(t.Context(), u.inv.run); !errors.Is(err, ErrCleanup) || !strings.Contains(err.Error(), "restore the App's hook") {
		t.Errorf("a teardown without the App's key = %v; want it to fail restoring the hook", err)
	}
	if _, err := os.Stat(lease); err != nil {
		t.Errorf("the failed restore removed its journal: %v", err)
	}

	u.inv.platform.Getenv = getenv
	if _, err := u.inv.platform.Down(t.Context(), u.inv.run); err != nil {
		t.Fatal(err)
	}
	if u.env.github.leased.Load() {
		t.Error("the teardown left the App's webhook leased")
	}
	if _, err := os.Stat(lease); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lease journal is still there: %v", err)
	}
}

// A run-sources stage's output is held to the run's repository: one of
// another organization, another owner or another host, or one that does
// not decode, fails the run before anything uses it.
func TestUnitTheRunSourcesOutputIsHeldToTheRunsRepository(t *testing.T) {
	const owner = "iw-lab-0123456789abcdef0123456789abcdef"
	name := journal.SourcesRepository(owner)
	good := deployment.Sources{Provider: "github", Organization: labOrganization, Name: name, URL: deployment.SourcesURL(labOrganization, name)}
	encode := func(s deployment.Sources) json.RawMessage {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if got, err := checkSources(encode(good), labOrganization, owner); err != nil || got != good {
		t.Fatalf("the run's repository = %+v, %v", got, err)
	}
	other := good
	other.Organization, other.URL = "elsewhere", deployment.SourcesURL("elsewhere", name)
	another := good
	another.Name = journal.SourcesRepository("iw-lab-ffffffffffffffffffffffffffffffff")
	another.URL = deployment.SourcesURL(labOrganization, another.Name)
	host := good
	host.URL = "https://gitlab.com/" + labOrganization + "/" + name + ".git"
	for label, raw := range map[string]json.RawMessage{
		"another organization": encode(other), "another owner": encode(another), "another host": encode(host), "not an object": json.RawMessage(`"x"`),
	} {
		if _, err := checkSources(raw, labOrganization, owner); !errors.Is(err, ErrSources) {
			t.Errorf("%s: %v", label, err)
		}
	}
	if _, err := sourcesStage(&capabilityprofile.ManagedCloudPlatform{}); !errors.Is(err, ErrSources) {
		t.Errorf("a hosting environment without a run-sources root: %v", err)
	}
}

// An Up whose run-sources stage fails returns the journal with the stage
// applying, so its teardown destroys what the apply left, and applies no
// worker pool cloud.
func TestUnitAFailedRunSourcesStageFailsUpBeforeAnyWorkerPoolCloud(t *testing.T) {
	u := newUpRun(t)
	getenv := u.inv.platform.Getenv
	u.inv.platform.Getenv = func(name string) string {
		if name == github.EnvOrganization {
			return ""
		}
		return getenv(name)
	}
	j, err := u.up(t.Context())
	if !errors.Is(err, ErrUp) || !errors.Is(err, ErrSources) {
		t.Fatalf("up = %v; want the run-sources stage to fail it", err)
	}
	if status := j.Clouds["aws"].Stages[string(capabilityprofile.RootRunSources)]; status == stages.StatusPending || status == "" {
		t.Errorf("the run-sources stage is %q", status)
	}
	for _, event := range u.runner.router.events.list {
		if strings.HasSuffix(event, "/cluster apply") {
			t.Errorf("Up went on to %s", event)
		}
	}
	u.inv.platform.Getenv = getenv
	if _, err := u.inv.platform.Down(t.Context(), u.inv.run); err != nil {
		t.Errorf("down: %v", err)
	}
}

// settling is an External that answers absent for its first reads.
type settling struct {
	absent, asked int
	err           error
}

func (*settling) Kind() string { return KindGitHubRepository }

func (s *settling) Present(context.Context, string) (bool, error) {
	s.asked++
	return s.asked > s.absent, s.err
}

func TestUnitUpWaitsForTheSourcesRepositoryToReadPresent(t *testing.T) {
	unread := errors.New("unread")
	for _, c := range []struct {
		name  string
		x     settling
		asked int
		err   string
	}{
		{"a repository present at once", settling{}, 1, ""},
		{"a repository GitHub has yet to replicate", settling{absent: 2}, 3, ""},
		{"a repository that never appears", settling{absent: 1 << 30}, 0, "still reads absent"},
		{"an answer that cannot be read", settling{err: unread}, 1, "unread"},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newUpRun(t)
			p := u.inv.platform
			p.Externals = []External{&c.x}
			p.SourcesBound, p.SourcesPoll = time.Second, time.Millisecond
			if c.err != "" {
				p.SourcesBound = 10 * time.Millisecond
			}
			_, err := u.up(t.Context())
			if c.err == "" && err != nil || c.err != "" && (!errors.Is(err, ErrSources) || !strings.Contains(err.Error(), c.err)) {
				t.Errorf("up: %v", err)
			}
			if c.asked > 0 && c.x.asked != c.asked {
				t.Errorf("asked %d times, want %d", c.x.asked, c.asked)
			}
		})
	}
}
