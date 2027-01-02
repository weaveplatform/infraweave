package reap_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// TestMain clears the job's token endpoint, so no fake provider's Refresh
// asks it for a token, while every test still runs in parallel.
func TestMain(m *testing.M) {
	_ = os.Unsetenv(ciidentity.RequestURLVariable)
	os.Exit(m.Run())
}

// now is the fixed clock every test reaps at.
var now = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// revision is the commit the stand-in git names as HEAD.
const revision = "0123456789abcdef0123456789abcdef01234567"

// testRepository is the repository GH_REPO names.
const testRepository = "example/repository"

// clouds are the fixture's registered clouds; the hosting environment
// whose roots a provisioned run applies is the first.
var clouds = []string{"aws", "azure"}

// account is the account identifier of cloud, which no record may show.
func account(cloud string) string { return "acct-" + cloud + "-7f3a9c" }

// fileURI is the file:// URI of dir; a Windows path's drive letter needs
// a leading slash.
func fileURI(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}

// fixture is a reaper over fake clouds, a directory store, a stand-in gh
// and git, and the fake Terraform on the hosting cloud's fixture roots.
type fixture struct {
	clouds    map[string]*fake.Cloud
	providers map[string]*fake.Provider
	registry  *provider.Registry
	terraform *fake.Terraform
	store     runstate.Directory
	gh        *ghFake
	settings  reap.Settings
	tools     reap.Tools
	files     map[string]string
	env       capabilityprofile.Environment
}

// newFixture returns the fixture. Windows reports no owner-only mode, so
// reap refuses every identifiers file there; the fixture asserts that
// refusal and ends the test.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	env, err := c.Environment(clouds[0])
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		clouds: map[string]*fake.Cloud{}, providers: map[string]*fake.Provider{}, registry: &provider.Registry{},
		store: runstate.Directory(t.TempDir()), gh: &ghFake{statuses: map[string]string{}}, files: map[string]string{},
		env: fake.Environment(env),
	}
	ids := t.TempDir()
	for _, cloud := range clouds {
		f.clouds[cloud] = &fake.Cloud{Directory: t.TempDir()}
		f.providers[cloud] = fake.New(cloud, f.clouds[cloud])
		f.registry.Register(f.providers[cloud])
		path := filepath.Join(ids, cloud+".json")
		if err := os.WriteFile(path, []byte(`{"account":"`+account(cloud)+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		f.files[cloud] = path
	}
	f.terraform = &fake.Terraform{Cloud: f.clouds[clouds[0]]}
	f.settings = reap.Settings{
		RunState: fileURI(string(f.store)), RunStateRegion: "eu-north-1", Directory: filepath.Join(t.TempDir(), "reap"),
		Terraform: "terraform", Bound: reap.DefaultBound,
	}
	for _, cloud := range clouds {
		f.settings.CloudIdentifiers = append(f.settings.CloudIdentifiers, cloud+"="+f.files[cloud])
	}
	f.tools = reap.Tools{
		Providers: f.registry, Commands: &router{gh: f.gh, terraform: f.terraform}, GH: "gh", Git: "git",
		Getenv: func(name string) string {
			return map[string]string{"GH_REPO": testRepository, github.EnvOrganization: "test-organization"}[name]
		},
		Now:         func() time.Time { return now },
		Root:        func() (string, error) { return "repository", nil },
		Environment: func(string) (capabilityprofile.Environment, error) { return f.env, nil },
		Externals:   []managedcloudplatform.External{absent{}},
	}
	if runtime.GOOS == "windows" {
		if _, err := reap.Reap(t.Context(), f.settings, f.tools); !errors.Is(err, evidence.ErrNotPrivate) {
			t.Fatalf("Windows read an identifiers file without an owner-only mode: %v", err)
		}
		t.Skip("Windows reports no owner-only mode, so reap refuses every identifiers file, as asserted")
	}
	return f
}

// reap runs Reap and fails the test on an error.
func (f *fixture) reap(t *testing.T) reap.Report {
	t.Helper()
	r, err := reap.Reap(t.Context(), f.settings, f.tools)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// labels are the ownership labels of a resource of owner.
func labels(owner, workflowRun string, expiresAt string) map[string]string {
	l := map[string]string{fake.OwnerLabel: owner}
	if workflowRun != "" {
		l[fake.WorkflowRunLabel] = workflowRun
	}
	if expiresAt != "" {
		l[fake.ExpiresAtLabel] = expiresAt
	}
	return l
}

// put writes a labelled resource straight into cloud, as one a run left
// that no state covers.
func (f *fixture) put(t *testing.T, cloud, kind, id string, l map[string]string) {
	t.Helper()
	if err := f.clouds[cloud].Put(fake.Record{Kind: kind, ID: id, Scope: "region", Labels: l}); err != nil {
		t.Fatal(err)
	}
}

// left is every record the clouds still hold, as "<cloud> <kind> <id>".
func (f *fixture) left(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, cloud := range clouds {
		records, err := f.clouds[cloud].List()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range records {
			out = append(out, cloud+" "+r.Kind+" "+r.ID)
		}
	}
	slices.Sort(out)
	return out
}

// stored are the owners the store holds anything for.
func (f *fixture) stored(t *testing.T) []string {
	t.Helper()
	owners, err := f.store.Owners(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return owners
}

// destroys are the fixture roots the fake Terraform destroyed, in order.
func (f *fixture) destroys() []string {
	var out []string
	for _, ran := range f.terraform.Ran() {
		if root, ok := strings.CutSuffix(ran, " destroy"); ok {
			out = append(out, root)
		}
	}
	return out
}

// provision applies a run of the hosting cloud's managed cloud platform
// on the fixture roots, as a run's own process does, journalling each
// stage's output and inventory to the store, and returns its owner. Its
// run directory is not the reaper's: the reaper rebuilds one from the
// store.
func (f *fixture) provision(t *testing.T, workflowRun string, expiresAt time.Time) string {
	t.Helper()
	ctx := t.Context()
	cloud := clouds[0]
	owner := journal.NewOwner()
	directory := t.TempDir()
	hosting := stages.Stage{Role: capabilityprofile.RootHostingDeployment, Root: fake.Root(fake.RootHosting)}
	cluster := stages.Stage{Cloud: cloud, Role: capabilityprofile.RootWorkerCluster, Root: fake.Root(fake.RootCluster)}
	pool := stages.Stage{Cloud: cloud, Role: capabilityprofile.RootWorkerPoolDeployment, Root: fake.Root(fake.RootPoolDeployment)}
	j, err := stages.Create(ctx, directory, &journal.Deployment{
		Owner: owner, HostingEnvironment: cloud, Terraform: "terraform", WorkflowRun: workflowRun, ExpiresAt: expiresAt,
	}, []stages.Stage{hosting, cluster, pool}, f.store)
	if err != nil {
		t.Fatal(err)
	}
	redactor := &evidence.Redactor{}
	e := &stages.Engine{
		Terraform: "terraform", Root: "repository", Directory: directory, Processes: command.NewProcesses(f.terraform),
		Journal: j, Store: f.store, Redactor: redactor, Progress: evidence.NewProgress(io.Discard, redactor),
		Bounds: capabilityprofile.Bounds{Parallelism: 1, ProvisionSeconds: 60},
	}
	ids := map[string]string{fake.AccountKey: account(cloud)}
	name := "iw-workers-" + journal.ShortID(owner)
	clusterID := f.providers[cloud].ClusterID(ids, name)
	cloudVariable := map[string]any{"provider": cloud, "identifiers": ids}
	ownership := j.Ownership()
	apply := func(st stages.Stage, variables map[string]any) json.RawMessage {
		t.Helper()
		raw, err := e.Apply(ctx, st, variables)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	inventory := func(raw json.RawMessage) []json.RawMessage {
		t.Helper()
		_, list, err := e.Inventory(raw)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	platform := apply(hosting, map[string]any{
		"ownership": ownership, "provider_name": "fake", "domain_name": "run.example.test", "operator_keys": []string{},
		"image": "sha256:" + strings.Repeat("0", 64),
	})
	listed, err := e.Output(ctx, hosting, "inventory")
	if err != nil {
		t.Fatal(err)
	}
	platformInventory := inventory(listed)
	if err := j.Record(cloud, func(c *journal.Cloud) {
		c.Identifiers, c.Platform, c.PlatformInventory = ids, platform, platformInventory
	}); err != nil {
		t.Fatal(err)
	}
	raw := apply(cluster, map[string]any{
		"ownership": ownership, "cloud": cloudVariable, "cluster_id": clusterID, "name": name,
		"endpoint": "https://127.0.0.1:6443", "ca_certificate": "certificate",
	})
	var out struct {
		Inventory json.RawMessage `json:"inventory"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(map[string]any{"id": clusterID, "name": name, "owned": true})
	if err != nil {
		t.Fatal(err)
	}
	clusterInventory := inventory(out.Inventory)
	if err := j.Record(cloud, func(c *journal.Cloud) {
		c.Cluster, c.Inventory = record, append(c.Inventory, clusterInventory...)
	}); err != nil {
		t.Fatal(err)
	}
	raw = apply(pool, map[string]any{
		"ownership": ownership, "cloud": cloudVariable, "cluster_stage": map[string]any{"id": clusterID, "name": name, "owned": true},
		"cluster": map[string]any{}, "server": "https://run.example.test", "pools": []any{}, "module_revision": revision,
		"artifacts": map[string]any{"controller_image": "controller", "bootstrap_image": "bootstrap", "runner_images": map[string]any{}},
	})
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	poolInventory := inventory(out.Inventory)
	if err := j.Record(cloud, func(c *journal.Cloud) { c.Inventory = append(c.Inventory, poolInventory...) }); err != nil {
		t.Fatal(err)
	}
	if left := f.left(t); len(left) != 3 {
		t.Fatalf("the provisioned run holds %v", left)
	}
	return owner
}

// ownerOf is the report's entry for owner.
func ownerOf(t *testing.T, r reap.Report, owner string) reap.Owner {
	t.Helper()
	for _, o := range r.Owners {
		if o.Owner == owner {
			return o
		}
	}
	t.Fatalf("the report names no owner %s: %+v", owner, r.Owners)
	return reap.Owner{}
}

// read decodes the JSON file name of the reap's directory into v.
func (f *fixture) read(t *testing.T, name string, v any) string {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(f.settings.Directory, name))
	if err != nil {
		t.Fatal(err)
	}
	if v != nil {
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatal(err)
		}
	}
	return string(raw)
}

// absent reads every repository outside the clouds as gone.
type absent struct{}

func (absent) Kind() string                                  { return managedcloudplatform.KindGitHubRepository }
func (absent) Present(context.Context, string) (bool, error) { return false, nil }

// router sends gh to the stand-in gh, git to an answer naming revision as
// HEAD, and everything else to the fake Terraform.
type router struct {
	gh        *ghFake
	terraform *fake.Terraform
	// noHead makes git exit 128, as outside a checkout.
	noHead bool
	// slow is how long the destroy of each root kind runs before the fake
	// Terraform answers it, unless its bound terminates it first.
	slow map[string]time.Duration
}

func (r *router) Start(s command.Spec) (command.Process, error) {
	switch filepath.Base(s.Path) {
	case "gh":
		return r.gh.Start(s)
	case "git":
		if r.noHead {
			return done(128), nil
		}
		if s.Stdout != nil {
			_, _ = fmt.Fprintln(s.Stdout, revision)
		}
		return done(0), nil
	}
	hold := time.Duration(0)
	if len(s.Args) > 1 && s.Args[1] == "destroy" {
		hold = r.slow[filepath.Base(strings.TrimPrefix(s.Args[0], "-chdir="))]
	}
	if hold == 0 {
		return r.terraform.Start(s) //nolint:wrapcheck // the stand-in's answer
	}
	p := &heldProcess{done: make(chan struct{}), stop: make(chan struct{})}
	go func() {
		defer close(p.done)
		select {
		case <-time.After(hold):
		case <-p.stop:
			p.err = &command.ExitError{Code: -1}
			return
		}
		answered, err := r.terraform.Start(s)
		if err != nil {
			p.err = err
			return
		}
		p.err = answered.Wait()
	}()
	return p, nil
}

// heldProcess is a destroy that answers once its hold passes, or exits -1
// when its bound or its context terminates it first, as Terraform
// interrupted does.
type heldProcess struct {
	done, stop chan struct{}
	err        error
	once       sync.Once
}

func (p *heldProcess) Done() <-chan struct{} { return p.done }

func (p *heldProcess) Wait() error {
	<-p.done
	return p.err
}

func (p *heldProcess) Terminate(time.Duration, time.Duration) error {
	p.once.Do(func() { close(p.stop) })
	<-p.done
	return nil
}

// ghFake answers gh api repos/<repo>/actions/runs/<id> --jq .status with
// the status of each run ID: notFound answers 404 and failing a server
// error.
type ghFake struct {
	mu       sync.Mutex
	statuses map[string]string
	asked    [][]string
}

const (
	notFound = "404"
	failing  = "502"
)

func (g *ghFake) set(id, status string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.statuses[id] = status
}

func (g *ghFake) calls() [][]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asked)
}

func (g *ghFake) Start(s command.Spec) (command.Process, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, slices.Clone(s.Args))
	if len(s.Args) != 4 || s.Args[0] != "api" || s.Args[2] != "--jq" || s.Args[3] != ".status" {
		return done(2), nil
	}
	id := s.Args[1][strings.LastIndex(s.Args[1], "/")+1:]
	status, ok := g.statuses[id]
	switch {
	case !ok || status == notFound:
		_, _ = io.WriteString(stream(s.Stderr), "gh: Not Found (HTTP 404)\n")
		return done(1), nil
	case status == failing:
		_, _ = io.WriteString(stream(s.Stderr), "gh: Bad Gateway (HTTP 502)\n")
		return done(1), nil
	}
	_, _ = fmt.Fprintln(stream(s.Stdout), status)
	return done(0), nil
}

func stream(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// process is a command that has already exited with its code.
type process struct{ code int }

func done(code int) *process { return &process{code: code} }

func (p *process) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (p *process) Wait() error {
	if p.code != 0 {
		return &command.ExitError{Code: p.code}
	}
	return nil
}

func (p *process) Terminate(time.Duration, time.Duration) error { return nil }
