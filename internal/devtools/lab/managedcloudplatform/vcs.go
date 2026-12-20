package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// VCSProfile is the capability profile whose run reaches each of its
// version control providers from the deployment: one phase per provider,
// in the order the run selects them.
const VCSProfile = "vcs-provider-integration"

// ErrVersionControlProvider is returned when a version control provider
// of the run cannot be run against the deployment.
var ErrVersionControlProvider = errors.New("the version control provider")

// VersionControlProviders run VCSProfile's providers against the run's
// deployment, each provider's root a stage of the run.
type VersionControlProviders interface {
	// Admit refuses, before anything of the run is provisioned, a provider
	// the deployment of hostingEnvironment cannot run against: one not
	// registered, one that runs as a container on the runner or one
	// lacking a variable getenv does not set, which it names.
	Admit(name, hostingEnvironment string, getenv func(string) string) error
	// Environment is what the provider's root's Terraform commands start
	// with, which a teardown in another process destroys the root with.
	Environment(name string, getenv func(string) string) (map[string]string, error)
	// Secrets are the values of getenv the provider reads that evidence
	// must never show.
	Secrets(name string, getenv func(string) string) []string
	// Run runs the provider's phases against the deployment m, in o's
	// directory, applying and destroying its root as st, and writes the
	// provider's result.json there.
	Run(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options, name string, m *deployment.Manifest, st hostedvcsproviders.Stage) (journal.Result, error)
}

// vcsTargets are the version control providers the run reaches, in the
// order environment.yaml lists their roots: none unless the run selects
// VCSProfile, which an empty selection does; then the providers
// Settings.VersionControlProviders narrows to, or every one the profile's
// file declares. A provider without a root is an error, never skipped.
func (p *Platform) vcsTargets(environment string, m *capabilityprofile.ManagedCloudPlatform) ([]string, error) {
	selected := p.Settings.CapabilityProfiles
	if !slices.Contains(m.CapabilityProfiles, VCSProfile) || len(selected) > 0 && !slices.Contains(selected, VCSProfile) {
		return nil, nil
	}
	want := p.Settings.VersionControlProviders
	if len(want) == 0 {
		d, err := p.definition(environment, VCSProfile)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrVersionControlProvider, err)
		}
		want = d.Dimensions[capabilityprofile.DimensionVersionControlProvider]
	}
	var out []string
	for _, r := range m.Roots {
		if r.Role == capabilityprofile.RootVersionControlProvider && slices.Contains(want, r.Cloud()) {
			out = append(out, r.Cloud())
		}
	}
	for _, name := range want {
		if !slices.Contains(out, name) {
			return nil, fmt.Errorf("%w: %s has no %s root for %s", ErrVersionControlProvider, environment, capabilityprofile.RootVersionControlProvider, name)
		}
	}
	return out, nil
}

// reviewVersionControlProviders records, for each provider the run
// reaches, OK or why the deployment cannot run against it.
func (p *Platform) reviewVersionControlProviders(environment string, m *capabilityprofile.ManagedCloudPlatform, rv *Review) {
	targets, err := p.vcsTargets(environment, m)
	if err != nil {
		rv.Problems = append(rv.Problems, err.Error())
		return
	}
	if len(targets) == 0 {
		return
	}
	rv.VersionControlProviders = map[string]string{}
	for _, name := range targets {
		rv.VersionControlProviders[name] = OK
		if p.VersionControlProviders == nil {
			rv.VersionControlProviders[name] = "no version control provider is registered with the run"
			continue
		}
		if err := p.VersionControlProviders.Admit(name, environment, p.getenv()); err != nil {
			rv.VersionControlProviders[name] = err.Error()
		}
	}
}

// vcsStage is the root of the provider name as a stage of the run, applied
// and destroyed through the engine with the provider's environment beside
// what the engine gives every stage.
type vcsStage struct {
	e  *stages.Engine
	st stages.Stage
	// bound bounds the destroy.
	bound time.Duration
}

var _ hostedvcsproviders.Stage = vcsStage{}

// with is the engine with env added to the stage's environment.
func (s vcsStage) with(env map[string]string) *stages.Engine {
	e := *s.e
	base := s.e.Env
	e.Env = func(st stages.Stage) []string {
		var out []string
		if base != nil {
			out = base(st)
		}
		for _, k := range slices.Sorted(maps.Keys(env)) {
			out = append(out, k+"="+env[k])
		}
		return out
	}
	return &e
}

func (s vcsStage) Directory() string { return s.st.Directory(s.e.Directory) }

func (s vcsStage) Apply(ctx context.Context, env map[string]string, variables map[string]any) (map[string]json.RawMessage, error) {
	e := s.with(env)
	if _, err := e.Apply(ctx, s.st, variables); err != nil {
		return nil, err //nolint:wrapcheck // the engine names the stage
	}
	return e.Values(ctx, s.st) //nolint:wrapcheck // the engine names the stage
}

func (s vcsStage) StateList(ctx context.Context, env map[string]string) ([]string, error) {
	return s.with(env).StateList(ctx, s.st) //nolint:wrapcheck // the engine names the stage
}

func (s vcsStage) Destroy(ctx context.Context, env map[string]string) (terraform.Destroyed, error) {
	return s.with(env).Destroy(ctx, s.st, stages.Destroy{Bound: s.bound}) //nolint:wrapcheck // the engine names the stage
}

// vcsEnv is what the root of a version control provider's stage starts
// with on a teardown: the provider's environment.
func (p *Platform) vcsEnv(st stages.Stage) []string {
	if st.Role != capabilityprofile.RootVersionControlProvider || p.VersionControlProviders == nil {
		return nil
	}
	env, err := p.VersionControlProviders.Environment(st.Cloud, p.getenv())
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out
}

// vcsEngine is the engine the run's provider stages apply through while
// its capability profiles run: over the journal in the run directory, its
// copies kept in the run-state store.
func (w *wholeRun) vcsEngine(ctx context.Context) (*stages.Engine, error) {
	j, err := journal.Open(w.o.Directory)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVersionControlProvider, err)
	}
	store, err := w.p.openStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVersionControlProvider, err)
	}
	// Mirror sends under the journal's lock, which Owner takes too.
	key := runstate.JournalKey(j.Owner())
	if err := j.Mirror(func(data []byte) error {
		return store.Put(context.WithoutCancel(ctx), key, data) //nolint:wrapcheck // the journal names its mirror
	}); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVersionControlProvider, err)
	}
	redactor := j.Value().Redactor()
	w.p.redactAdminToken(redactor)
	var providers []provider.Provider
	for _, cloud := range w.env.ManagedCloudPlatform.WorkerPoolClouds {
		if pr, err := w.p.providers().Lookup(cloud); err == nil {
			providers = append(providers, pr)
		}
	}
	return &stages.Engine{
		Terraform: w.p.terraformPath(), Root: w.p.Root, Directory: w.o.Directory, Processes: command.NewProcesses(w.p.commands()),
		Journal: j, Providers: providers, Bounds: w.env.ManagedCloudPlatform.Bounds, Progress: w.l.Progress, Redactor: redactor,
		Store: store, Env: w.p.stageEnv,
	}, nil
}

// versionControlProviders runs VCSProfile: each provider the run reaches
// in turn, into its own directory below o.Directory, each a phase of res
// named for the provider. Every provider runs even after one fails, and
// the provider's own cleanup destroys its root before the next starts.
func (w *wholeRun) versionControlProviders(ctx context.Context, o acceptancerun.Options, res *journal.Result) error {
	targets, err := w.p.vcsTargets(w.env.Name, w.env.ManagedCloudPlatform)
	if err == nil && len(targets) == 0 {
		err = fmt.Errorf("%w: %s runs no version control provider", ErrVersionControlProvider, VCSProfile)
	}
	if err == nil && w.p.VersionControlProviders == nil {
		err = fmt.Errorf("%w: no version control provider is registered with the run", ErrVersionControlProvider)
	}
	if err != nil {
		return err
	}
	e, err := w.vcsEngine(ctx)
	if err != nil {
		return err
	}
	stopInterrupt := context.AfterFunc(ctx, func() { _ = e.Interrupt() })
	defer stopInterrupt()
	census := journal.Census{}
	var failed []string
	for _, name := range targets {
		for _, s := range w.p.VersionControlProviders.Secrets(name, w.p.getenv()) {
			e.Redactor.Secret(s, "["+name+" secret]")
		}
		phase := journal.Phase{Name: name, Directory: name}
		po := o
		po.Directory = filepath.Join(o.Directory, name)
		r, _ := w.env.ManagedCloudPlatform.Root(capabilityprofile.RootVersionControlProvider, name) // vcsTargets found it
		st := vcsStage{
			e: e, st: stages.Stage{Cloud: name, Role: r.Role, Root: r.Path},
			bound: time.Duration(w.env.ManagedCloudPlatform.Bounds.CleanupSeconds) * time.Second,
		}
		m := w.manifest
		var pr journal.Result
		err := os.Mkdir(po.Directory, 0o700)
		if err == nil {
			w.line(VCSProfile + ": " + name)
			pr, err = w.p.VersionControlProviders.Run(ctx, w.l, po, name, &m, st)
		}
		phase.Census = pr.Census
		phase.Passed = err == nil && pr.Passed
		switch {
		case err != nil:
			phase.Error = e.Redactor.Redact(err.Error())
		case pr.Skipped != "":
			phase.Skipped = pr.Skipped
		case !pr.Passed:
			phase.Error = pr.Error
		}
		if pr.Census != nil {
			census.GherkinFeatureScenarios += pr.GherkinFeatureScenarios
			census.Steps += pr.Steps
		}
		res.Phases = append(res.Phases, phase)
		if !phase.Passed {
			failed = append(failed, name)
		}
	}
	res.Census = &census
	if len(failed) > 0 {
		return fmt.Errorf("%w: %s failed: %s; each provider's records are in its directory", acceptancerun.ErrFailed, VCSProfile, strings.Join(failed, ", "))
	}
	return nil
}
