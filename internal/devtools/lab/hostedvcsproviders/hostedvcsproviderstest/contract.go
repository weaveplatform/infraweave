package hostedvcsproviderstest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Contract is one provider under the contract every provider passes.
type Contract struct {
	// New returns the provider reaching its API at api, the fake's URL.
	New func(api string) hostedvcsproviders.Provider
	// API returns a new fake of the provider's API.
	API func() API
	// Env returns the run's environment with every prerequisite set, for
	// the fake at api.
	Env func(api string) map[string]string
}

// errContract stands for what the contract's fakes refuse, and for a run
// another process interrupts.
var errContract = errors.New("the provider contract")

// fixture is one provider, its fake API and a run's host, ready for a
// contract test.
type fixture struct {
	provider hostedvcsproviders.Provider
	api      API
	faults   *faults
	server   *httptest.Server
	env      map[string]string
	events   *Events
	waits    []time.Duration
}

func (c Contract) fixture(t *testing.T) *fixture {
	t.Helper()
	api := c.API()
	f := &fixture{api: api, events: &Events{}}
	f.faults = &faults{h: api}
	f.server = httptest.NewServer(f.faults)
	t.Cleanup(f.server.Close)
	f.provider = c.New(f.server.URL)
	f.env = c.Env(f.server.URL)
	bundle := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(bundle, []byte("-----BEGIN CERTIFICATE-----\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env["LAB_CA_BUNDLE"] = bundle
	return f
}

func (f *fixture) getenv(k string) string { return f.env[k] }

// serveWhile makes a bridged provider's API answer only while cmds runs
// a container: the provider's server is its container, and goes with it.
func (f *fixture) serveWhile(cmds *Commands) {
	if _, bridged := f.provider.(hostedvcsproviders.Bridged); !bridged {
		return
	}
	f.faults.mu.Lock()
	f.faults.unreachable = func() bool { return len(cmds.Running()) == 0 }
	f.faults.mu.Unlock()
}

func (f *fixture) host(t *testing.T, cmds *Commands) hostedvcsproviders.Host {
	t.Helper()
	f.serveWhile(cmds)
	dir := filepath.Join(t.TempDir(), "provider")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return hostedvcsproviders.Host{
		Getenv: f.getenv, Directory: dir, Owner: journal.NewOwner(), Docker: "docker", Commands: cmds,
		Client: f.server.Client(), Now: time.Now,
		Wait: func(_ context.Context, d time.Duration) error {
			f.waits = append(f.waits, d)
			return nil
		},
		Secret: func(string) {},
	}
}

// Run holds the provider of c to the contract every provider passes:
// a valid spec; prerequisites that fail a run unless the capability
// profile lists the provider as optional, which skips it, reported as
// skipped and never as passed; a sweep that deletes only run repositories
// a day old, which a hosted provider also lists for the scheduled reaper
// without deleting and reads back as absent;
// transient server errors retried and persistent ones failing; a readback
// that finds, deletes and reports what a destroy left; any one call the
// API refuses failing the sweep or readback that makes it; and a whole run,
// from the provider's start to its cleanup's readback, in order.
func Run(t *testing.T, c Contract) {
	t.Helper()
	t.Run("spec", func(t *testing.T) { c.spec(t) })
	t.Run("fail unless optional", func(t *testing.T) { c.optional(t) })
	t.Run("sweep", func(t *testing.T) { c.sweep(t) })
	t.Run("reaper sweep", func(t *testing.T) { c.reaperSweep(t) })
	t.Run("transient answers", func(t *testing.T) { c.transient(t) })
	t.Run("readback", func(t *testing.T) { c.readback(t) })
	t.Run("refused calls", func(t *testing.T) { c.refused(t) })
	t.Run("run", func(t *testing.T) { c.run(t) })
	t.Run("interrupted run", func(t *testing.T) { c.interrupted(t) })
}

func (c Contract) spec(t *testing.T) {
	f := c.fixture(t)
	s := f.provider.Spec()
	if _, err := hostedvcsproviders.NewRegistry(f.provider); err != nil {
		t.Fatalf("the registry refuses %s: %v", s.Name, err)
	}
	if err := s.Admit(f.getenv, nil); err != nil {
		t.Errorf("with every prerequisite set: %v", err)
	}
	// The source contract runs `go test` on the adapter's directory, so a
	// directory that does not declare the test would run no test at all.
	if !declares(t, filepath.Join(moduleRoot(t), filepath.FromSlash(hostedvcsproviders.Adapters), s.Adapter), s.Test) {
		t.Errorf("%s/%s declares no func %s", hostedvcsproviders.Adapters, s.Adapter, s.Test)
	}
	for _, q := range s.Prerequisites {
		env := maps.Clone(f.env)
		delete(env, q.Env)
		get := func(k string) string { return env[k] }
		err := s.Admit(get, nil)
		if !errors.Is(err, hostedvcsproviders.ErrPrerequisite) || !strings.Contains(err.Error(), q.Setting) {
			t.Errorf("without %s, a required %s = %v", q.Env, s.Name, err)
		}
		err = s.Admit(get, []string{s.Name})
		if !errors.Is(err, hostedvcsproviders.ErrSkipped) || !strings.Contains(err.Error(), q.Setting) {
			t.Errorf("without %s, an optional %s = %v", q.Env, s.Name, err)
		}
	}
}

// declares reports whether a test file in dir declares func test.
func declares(t *testing.T, dir, test string) bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		src, err := repofiles.Read(t, name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "\nfunc "+test+"(") {
			return true
		}
	}
	return false
}

// repository makes a temporary repository with copies of the module's
// Terraform files of the provider's root and the services root, which
// Preflight requires and whose backend the fake Terraform reads.
func repository(t *testing.T, s hostedvcsproviders.Spec) string {
	t.Helper()
	module := moduleRoot(t)
	repo := t.TempDir()
	for _, dir := range []string{filepath.Join(hostedvcsproviders.Roots, s.Name), localdockerservices.DefaultRoot} {
		from := filepath.Join(module, filepath.FromSlash(dir))
		to := filepath.Join(repo, filepath.FromSlash(dir))
		if err := os.MkdirAll(to, 0o700); err != nil {
			t.Fatal(err)
		}
		files, err := filepath.Glob(filepath.Join(from, "*.tf"))
		if err != nil || len(files) == 0 {
			t.Fatalf("the root %s has no Terraform files: %v", from, err)
		}
		for _, f := range files {
			b, err := repofiles.Read(t, f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(to, filepath.Base(f)), b, 0o600); err != nil { //nolint:gosec // f is one of the module's own root files
				t.Fatal(err)
			}
		}
	}
	return repo
}

// moduleRoot is the directory of the go.mod above the test's package.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's package")
		}
		dir = parent
	}
}

// phase is what a feature phase was handed.
type phase struct {
	options acceptancerun.Options
	section deployment.VCS
}

// platformOf returns the vcs platform of f's provider in a temporary
// repository, with its fakes, and the phases its runs hand.
func (f *fixture) platformOf(t *testing.T, cmds *Commands, tun *Tunnels, env map[string]string) (*hostedvcsproviders.Provisioner, *[]phase) {
	t.Helper()
	f.serveWhile(cmds)
	spec := f.provider.Spec()
	registry, err := hostedvcsproviders.NewRegistry(f.provider)
	if err != nil {
		t.Fatal(err)
	}
	var phases []phase
	p := hostedvcsproviders.New(hostedvcsproviders.Settings{Provider: spec.Name}, repository(t, spec), registry)
	p.Commands, p.Client, p.Tunnels = cmds, f.server.Client(), tun
	// The fake tunnel's URL reaches nothing; the platform's own tests
	// prove where the reach check sits and what its failure does.
	p.Reach = func(context.Context, string, string) error { return nil }
	p.Environ = func() []string {
		out := make([]string, 0, len(env))
		for k, v := range env {
			out = append(out, k+"="+v)
		}
		return out
	}
	p.Wait = func(context.Context, time.Duration) error { return nil }
	p.RunPhase = func(_ context.Context, _ acceptancerun.Lab, pl testinfrastructure.Provisioner, o acceptancerun.Options) (journal.Result, error) {
		f.events.Add("phase " + filepath.Base(o.Directory))
		ds, ok := pl.(*localdockerservices.Provisioner)
		if !ok || ds.VCS == nil {
			return journal.Result{}, fmt.Errorf("%w: phase on %T without a vcs section", errContract, pl)
		}
		section, err := ds.VCS.Section()
		if err != nil {
			return journal.Result{}, fmt.Errorf("%w: %w", errContract, err)
		}
		phases = append(phases, phase{options: o, section: section})
		return journal.Result{Passed: true, Census: &journal.Census{GherkinFeatureScenarios: 1, Steps: 3}}, nil
	}
	return p, &phases
}

func vcsSuite(optional []string) capabilityprofile.Definition {
	return capabilityprofile.Definition{
		HostingEnvironment:              capabilityprofile.HostingEnvironmentLocalMachine,
		Name:                            "vcs",
		Target:                          capabilityprofile.TargetProcess,
		ProvisionedTestInfrastructure:   capabilityprofile.InfrastructureHostedVCSProviders,
		GherkinPlacement:                "vcs-provider-integration",
		GherkinFeaturePath:              "features",
		OptionalVersionControlProviders: optional,
	}
}

func (c Contract) lab(cmds *Commands) acceptancerun.Lab {
	return acceptancerun.Lab{Commands: cmds, Go: "go", Git: "git", Progress: evidence.NewProgress(&strings.Builder{}, &evidence.Redactor{})}
}

func (c Contract) options(t *testing.T, repo string, optional []string) acceptancerun.Options {
	t.Helper()
	return acceptancerun.Options{
		Suite:     vcsSuite(optional),
		Platform:  capabilityprofile.InfrastructureHostedVCSProviders,
		Root:      repo,
		Directory: t.TempDir(),
		Environ:   []string{"HOME=/home/runner"},
	}
}

func (c Contract) optional(t *testing.T) {
	f := c.fixture(t)
	spec := f.provider.Spec()
	if len(spec.Prerequisites) == 0 {
		if err := spec.Admit(func(string) string { return "" }, nil); err != nil {
			t.Errorf("%s declares no prerequisite and is refused without them: %v", spec.Name, err)
		}
		return
	}
	missing := maps.Clone(f.env)
	delete(missing, spec.Prerequisites[0].Env)
	for _, optional := range [][]string{{spec.Name}, nil} {
		cmds := NewCommands(t, f.api, f.events, false)
		p, phases := f.platformOf(t, cmds, &Tunnels{Events: f.events}, missing)
		o := c.options(t, p.Repository, optional)
		result, err := p.RunSuite(t.Context(), c.lab(cmds), o)
		var recorded journal.Result
		if rerr := journal.ReadJSON(filepath.Join(o.Directory, journal.ResultFile), &recorded); rerr != nil {
			t.Fatalf("result.json: %v", rerr)
		}
		switch {
		case recorded.Passed || result.Passed:
			t.Errorf("optional %v: a run without %s passed", optional, spec.Prerequisites[0].Env)
		case optional != nil && (err != nil || recorded.Skipped == "" || !strings.Contains(recorded.Skipped, spec.Prerequisites[0].Setting)):
			t.Errorf("an optional %s without its prerequisite = %v, skipped %q", spec.Name, err, recorded.Skipped)
		case optional == nil && (!errors.Is(err, hostedvcsproviders.ErrPrerequisite) || recorded.Skipped != ""):
			t.Errorf("a required %s without its prerequisite = %v, skipped %q", spec.Name, err, recorded.Skipped)
		}
		if len(*phases) > 0 || len(cmds.Ran("docker"))+len(cmds.Ran("terraform")) > 0 {
			t.Errorf("optional %v: a run without its prerequisites started something", optional)
		}
	}
}

// stale is a run repository name made the given time before now.
func stale(age time.Duration, run int) string {
	return hostedvcsproviders.RepositoryPrefix + strconv.FormatInt(time.Now().Add(-age).Unix(), 10) + "-" + strconv.Itoa(run)
}

func (c Contract) sweep(t *testing.T) {
	f := c.fixture(t)
	cmds := NewCommands(t, f.api, f.events, false)
	h := f.host(t, cmds)
	if err := f.provider.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	old := make([]string, 0, 120)
	for i := range 120 {
		old = append(old, stale(48*time.Hour, i))
	}
	keep := []string{stale(time.Hour, 1), "infraweave-lab-other", "unrelated"}
	for _, name := range slices.Concat(old, keep) {
		f.api.Create(name)
	}
	swept, err := f.provider.Sweep(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	if _, bridged := f.provider.(hostedvcsproviders.Bridged); bridged {
		if len(swept) > 0 || !f.api.Exists(old[0]) {
			t.Errorf("a container that lives for one run swept %v", swept)
		}
		return
	}
	slices.Sort(swept)
	slices.Sort(old)
	if !slices.Equal(swept, old) {
		t.Errorf("swept %d repositories, want the %d a day old", len(swept), len(old))
	}
	for _, name := range old {
		if f.api.Exists(name) {
			t.Errorf("%s survived the sweep", name)
		}
	}
	for _, name := range keep {
		if !f.api.Exists(name) {
			t.Errorf("the sweep deleted %s", name)
		}
	}
}

// reaperSweep holds a hosted provider to what the scheduled reaper runs:
// its stale listing deletes nothing, its sweep reads only variables its
// spec names, and its readback of the swept names deletes and reports one
// that answers again. A container lives for one run, so the reaper has
// nothing of it to sweep.
func (c Contract) reaperSweep(t *testing.T) {
	f := c.fixture(t)
	h := f.host(t, NewCommands(t, f.api, f.events, false))
	p, reapable := f.provider.(hostedvcsproviders.Reapable)
	name := f.provider.Spec().Name
	if _, bridged := f.provider.(hostedvcsproviders.Bridged); bridged {
		if reapable {
			t.Errorf("%s runs as a container on the runner, which the reaper never reaches", name)
		}
		return
	}
	if !reapable {
		t.Fatalf("%s is hosted, and the reaper cannot sweep it", name)
	}
	prerequisites := map[string]bool{}
	for _, pr := range f.provider.Spec().Prerequisites {
		prerequisites[pr.Env] = true
	}
	if len(p.SweepVariables()) == 0 {
		t.Errorf("%s's sweep reads no variable", name)
	}
	for _, v := range p.SweepVariables() {
		if !prerequisites[v] {
			t.Errorf("%s's sweep reads %s, which its spec does not name", name, v)
		}
	}
	old := []string{stale(48*time.Hour, 1), stale(30*time.Hour, 2), stale(72*time.Hour, 3)}
	keep := []string{stale(time.Hour, 4), "infraweave-lab-other", "unrelated"}
	for _, n := range slices.Concat(old, keep) {
		f.api.Create(n)
	}
	listed, err := p.Stale(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(listed)
	slices.Sort(old)
	if !slices.Equal(listed, old) {
		t.Errorf("the stale listing = %v; want %v", listed, old)
	}
	for _, n := range slices.Concat(old, keep) {
		if !f.api.Exists(n) {
			t.Errorf("the stale listing deleted %s", n)
		}
	}
	swept, err := p.Sweep(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.SweptRemaining(t.Context(), h, swept)
	if err != nil || !got.Absent() {
		t.Errorf("the readback of a sweep = %+v, %v", got, err)
	}
	f.api.Create(old[0])
	got, err = p.SweptRemaining(t.Context(), h, swept)
	if err != nil || !slices.Equal(got.Repositories, old[:1]) || f.api.Exists(old[0]) {
		t.Errorf("a swept repository that answers again = %+v, %v; want it reported and deleted", got, err)
	}
	for _, n := range keep {
		if !f.api.Exists(n) {
			t.Errorf("the reaper's sweep deleted %s", n)
		}
	}
}

func (c Contract) transient(t *testing.T) {
	f := c.fixture(t)
	cmds := NewCommands(t, f.api, f.events, false)
	h := f.host(t, cmds)
	if err := f.provider.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	rb := hostedvcsproviders.Readback{Repositories: hostedvcsproviders.Names("1-run")}
	f.faults.fail(http.StatusInternalServerError, http.StatusServiceUnavailable)
	if _, err := f.provider.Remaining(t.Context(), h, rb); err != nil {
		t.Errorf("two server errors are not retried: %v", err)
	}
	if !slices.Equal(f.waits, []time.Duration{hostedvcsproviders.APIBackoff, 2 * hostedvcsproviders.APIBackoff}) {
		t.Errorf("the retries waited %v", f.waits)
	}
	statuses := make([]int, hostedvcsproviders.APIAttempts)
	for i := range statuses {
		statuses[i] = http.StatusBadGateway
	}
	f.faults.fail(statuses...)
	_, err := f.provider.Remaining(t.Context(), h, rb)
	if !errors.Is(err, hostedvcsproviders.ErrAPI) || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("persistent server errors = %v", err)
	}
}

func (c Contract) readback(t *testing.T) {
	f := c.fixture(t)
	cmds := NewCommands(t, f.api, f.events, false)
	h := f.host(t, cmds)
	if err := f.provider.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	names := hostedvcsproviders.Names("1-run")
	rb := hostedvcsproviders.Readback{Repositories: names, PublicURL: "https://run.trycloudflare.com"}
	got, err := f.provider.Remaining(t.Context(), h, rb)
	if err != nil || !got.Absent() {
		t.Fatalf("a run with nothing left = %+v, %v", got, err)
	}
	f.api.Create(names[1])
	f.api.Destroy(names[1])
	f.api.Linger(names[1], 3)
	if got, err := f.provider.Remaining(t.Context(), h, rb); err != nil || !got.Absent() {
		t.Fatalf("a deleted repository that still answers for a while = %+v, %v", got, err)
	}
	f.api.Create(names[0])
	f.api.Create(names[1])
	f.api.Destroy(names[1])
	hooks, hooked := f.api.(Hooks)
	if hooked {
		hooks.Hook(rb.PublicURL + "/webhooks/1")
		hooks.Hook("https://elsewhere.example.test/hook")
	}
	got, err = f.provider.Remaining(t.Context(), h, rb)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Repositories, names[:1]) || got.Absent() {
		t.Errorf("a repository the destroy left = %+v", got)
	}
	if hooked && (len(got.Hooks) != 1 || hooks.Hooked(rb.PublicURL+"/webhooks/1") != 0 || hooks.Hooked("https://elsewhere.example.test/hook") != 1) {
		t.Errorf("the run's hook = %+v", got)
	}
	for _, name := range names {
		if f.api.Exists(name) {
			t.Errorf("%s survived the readback", name)
		}
	}
	if got, err := f.provider.Remaining(t.Context(), h, rb); err != nil || !got.Absent() {
		t.Errorf("a second readback = %+v, %v", got, err)
	}
}

// refusals bounds the calls one sweep or readback of the contract makes.
const refusals = 400

// refused refuses each call of a sweep and of a readback in turn, until
// one makes no more calls than that: each refusal fails the step with
// ErrAPI.
func (c Contract) refused(t *testing.T) {
	names := hostedvcsproviders.Names("1-run")
	steps := []struct {
		name  string
		setup func(api API)
		run   func(ctx context.Context, p hostedvcsproviders.Provider, h hostedvcsproviders.Host) error
	}{
		{"sweep", func(api API) {
			for i := range 3 {
				api.Create(stale(48*time.Hour, i))
			}
			api.Create(stale(48*time.Hour, 9))
			api.Destroy(stale(48*time.Hour, 9))
		}, func(ctx context.Context, p hostedvcsproviders.Provider, h hostedvcsproviders.Host) error {
			_, err := p.Sweep(ctx, h)
			return err //nolint:wrapcheck // the contract checks the provider's own error
		}},
		{"readback", func(api API) {
			api.Create(names[0])
			api.Create(names[1])
			api.Destroy(names[1])
			if hooks, ok := api.(Hooks); ok {
				hooks.Hook("https://run.trycloudflare.com/webhooks/1")
			}
		}, func(ctx context.Context, p hostedvcsproviders.Provider, h hostedvcsproviders.Host) error {
			_, err := p.Remaining(ctx, h, hostedvcsproviders.Readback{Repositories: names, PublicURL: "https://run.trycloudflare.com"})
			return err //nolint:wrapcheck // the contract checks the provider's own error
		}},
	}
	for _, step := range steps {
		for n := 1; ; n++ {
			if n > refusals {
				t.Fatalf("%s makes more than %d calls", step.name, refusals)
			}
			f := c.fixture(t)
			h := f.host(t, NewCommands(t, f.api, f.events, false))
			if err := f.provider.Start(t.Context(), h); err != nil {
				t.Fatal(err)
			}
			step.setup(f.api)
			f.faults.refuse(n)
			err := step.run(t.Context(), f.provider, h)
			if !f.faults.refused() {
				if err != nil {
					t.Errorf("%s = %v", step.name, err)
				}
				break
			}
			if !errors.Is(err, hostedvcsproviders.ErrAPI) {
				t.Errorf("%s with call %d refused = %v", step.name, n, err)
			}
		}
	}
}

// before reports whether the first event of first comes before the first
// event of then in list, and both occur.
func before(list []string, first, then string) bool {
	a := slices.IndexFunc(list, func(e string) bool { return strings.HasPrefix(e, first) })
	b := slices.IndexFunc(list, func(e string) bool { return strings.HasPrefix(e, then) })
	return a >= 0 && b >= 0 && a < b
}

func (c Contract) run(t *testing.T) {
	f := c.fixture(t)
	spec := f.provider.Spec()
	_, app := f.provider.(hostedvcsproviders.AppHook)
	cmds := NewCommands(t, f.api, f.events, !app)
	cmds.FailApply = []string{"Error: POST /repositories: 500 Internal Server Error", "Error: local-exec provisioner error\n  error: failed to push some refs (failed)"}
	tun := &Tunnels{Events: f.events, Public: "https://run.trycloudflare.com"}
	p, phases := f.platformOf(t, cmds, tun, f.env)
	o := c.options(t, p.Repository, nil)
	o.Tags = "@case:success"
	result, err := p.RunSuite(t.Context(), c.lab(cmds), o)
	if err != nil || !result.Passed {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	names := make([]string, 0, len(result.Phases))
	for _, ph := range result.Phases {
		names = append(names, ph.Name)
	}
	if !slices.Equal(names, append([]string{hostedvcsproviders.SourcePhase}, hostedvcsproviders.Phases...)) || result.VersionControlProvider != spec.Name {
		t.Errorf("phases %v of %s", names, result.VersionControlProvider)
	}
	if len(*phases) != len(hostedvcsproviders.Phases) {
		t.Fatalf("%d feature phases ran", len(*phases))
	}
	for i, ph := range *phases {
		want := hostedvcsproviders.FeatureFile(hostedvcsproviders.Phases[i])
		if !slices.Equal(ph.options.Features, []string{want}) || ph.options.Tags != "(@version-control-provider:"+spec.Name+") and (@case:success)" ||
			ph.options.Directory != filepath.Join(o.Directory, hostedvcsproviders.Phases[i]) {
			t.Errorf("phase %d ran %v with %q in %s", i, ph.options.Features, ph.options.Tags, ph.options.Directory)
		}
		env := strings.Join(ph.options.Environ, "\n")
		for _, k := range []string{hostedvcsproviders.EnvTestNamespace, hostedvcsproviders.EnvTestRepository, hostedvcsproviders.EnvTestOther, "SEED_USER"} {
			if !strings.Contains(env, k+"=") {
				t.Errorf("phase %d's environment lacks %s", i, k)
			}
		}
		if (ph.section.GitHub != nil) != app || ph.section.HookJournals != filepath.Join(o.Directory, hostedvcsproviders.HookDirectory) {
			t.Errorf("phase %d's vcs section %+v", i, ph.section)
		}
	}
	tests := cmds.Ran("go")
	if len(tests) != 1 || !slices.Contains(tests[0].Args, "^"+spec.Test+"$") ||
		!slices.Contains(tests[0].Args, "./"+hostedvcsproviders.Adapters+"/"+spec.Adapter) {
		t.Errorf("the source contract ran %v", tests)
	}
	list := f.events.All()
	start := "tunnel open"
	stop := "tunnel stop"
	if _, bridged := f.provider.(hostedvcsproviders.Bridged); bridged {
		start, stop = "docker run", "docker rm"
	}
	order := []string{start, "terraform apply", "go test", "phase sources", "phase webhooks", "phase feedback", "terraform destroy", stop}
	for i := 1; i < len(order); i++ {
		if !before(list, order[i-1], order[i]) {
			t.Errorf("%s does not come before %s: %v", order[i-1], order[i], list)
		}
	}
	if n := strings.Count(strings.Join(list, "\n"), "terraform apply"); n != 3+boolInt(!app) {
		t.Errorf("%d applies: two transient failures, the apply that passed and, with repository hooks, the detach", n)
	}
	for _, name := range hostedvcsproviders.Names(suffixOf(t, o.Directory)) {
		if f.api.Exists(name) {
			t.Errorf("%s survived the run", name)
		}
	}
	if len(cmds.Running()) > 0 || tun.Opened() > 0 {
		t.Errorf("the run left containers %v or %d tunnels", cmds.Running(), tun.Opened())
	}
	var cleanup journal.Cleanup
	if err := journal.ReadJSON(filepath.Join(o.Directory, journal.CleanupFile), &cleanup); err != nil || !cleanup.Passed {
		t.Errorf("cleanup.json = %+v, %v", cleanup, err)
	}
	c.downAgain(t, f, cmds, p.Repository, o.Directory)
}

// downAgain runs a cleanup in another process over the finished run in
// dir, as the job's down step does after every run: it verifies absence
// again and passes, a bridged provider's through its container's
// absence, since its API went with the container.
func (c Contract) downAgain(t *testing.T, f *fixture, cmds *Commands, repo, dir string) {
	t.Helper()
	other, _ := f.platformOf(t, cmds, &Tunnels{Events: f.events}, f.env)
	other.Repository = repo
	again, err := other.Down(t.Context(), testinfrastructure.Run{Suite: vcsSuite(nil), Platform: capabilityprofile.InfrastructureHostedVCSProviders, Directory: dir})
	if err != nil || !again.Passed {
		t.Fatalf("a second down = %+v, %v", again, err)
	}
	var v hostedvcsproviders.Cleanup
	if err := json.Unmarshal(again.VCS, &v); err != nil || v.Remaining == nil {
		t.Fatalf("a second down's vcs section %s: %v", again.VCS, err)
	}
	if _, bridged := f.provider.(hostedvcsproviders.Bridged); v.Remaining.ContainerGone != bridged || !v.Remaining.Absent() {
		t.Errorf("a second down's readback = %+v", *v.Remaining)
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// suffixOf reads the run's repository suffix from its provider journal.
func suffixOf(t *testing.T, dir string) string {
	t.Helper()
	var rec map[string]any
	if err := journal.ReadJSON(filepath.Join(dir, hostedvcsproviders.RecordFile), &rec); err != nil {
		t.Fatal(err)
	}
	suffix, _ := rec["suffix"].(string)
	return suffix
}

func (c Contract) interrupted(t *testing.T) {
	f := c.fixture(t)
	cmds := NewCommands(t, f.api, f.events, false)
	tun := &Tunnels{Events: f.events, Public: "https://run.trycloudflare.com"}
	p, _ := f.platformOf(t, cmds, tun, f.env)
	o := c.options(t, p.Repository, nil)
	var resumed journal.Cleanup
	var resumeErr error
	p.RunPhase = func(ctx context.Context, _ acceptancerun.Lab, _ testinfrastructure.Provisioner, _ acceptancerun.Options) (journal.Result, error) {
		other, _ := f.platformOf(t, cmds, &Tunnels{Events: f.events}, f.env)
		other.Repository = p.Repository
		resumed, resumeErr = other.Down(ctx, testinfrastructure.Run{Suite: vcsSuite(nil), Platform: capabilityprofile.InfrastructureHostedVCSProviders, Directory: o.Directory})
		return journal.Result{}, errContract
	}
	result, err := p.RunSuite(t.Context(), c.lab(cmds), o)
	if !errors.Is(err, acceptancerun.ErrFailed) || result.Passed {
		t.Errorf("an interrupted run = %+v, %v", result, err)
	}
	if resumeErr != nil || !resumed.Passed {
		t.Errorf("down from another process = %+v, %v", resumed, resumeErr)
	}
	for _, name := range hostedvcsproviders.Names(suffixOf(t, o.Directory)) {
		if f.api.Exists(name) {
			t.Errorf("%s survived the resumed cleanup", name)
		}
	}
	if len(cmds.Running()) > 0 {
		t.Errorf("containers %v remain", cmds.Running())
	}
	if result.Cleanup == nil {
		t.Error("the run's own cleanup, after the resumed one, recorded nothing")
	}
}
