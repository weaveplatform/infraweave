package hostedvcsproviders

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

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Stage is the provider root's stage of the cloud run whose deployment a
// run is attached to: the cloud run journals it, keeps its state in its
// run-state store and, should the run end before its own cleanup, destroys
// it in its teardown before the deployment. env is the provider's
// environment, which every Terraform command of the stage starts with.
type Stage interface {
	// Directory is the stage's private directory, which holds its state,
	// its data directory and its variables file.
	Directory() string
	// Apply plans and applies the root with variables and returns its
	// outputs.
	Apply(ctx context.Context, env map[string]string, variables map[string]any) (map[string]json.RawMessage, error)
	// StateList lists the addresses in the stage's state, none for a stage
	// never applied.
	StateList(ctx context.Context, env map[string]string) ([]string, error)
	// Destroy destroys the stage and reads its state back.
	Destroy(ctx context.Context, env map[string]string) (terraform.Destroyed, error)
}

// root is the provider root as a run applies and destroys it: a Terraform
// stage of the run's own, or the cloud run's Stage.
type root interface {
	// init initializes the root before each attempt of an apply.
	init(ctx context.Context) error
	// managed lists the addresses in the root's state, nil when it has none.
	managed(ctx context.Context) ([]string, error)
	// apply plans and applies the root with vars.
	apply(ctx context.Context, vars map[string]any) error
	// outputs are the outputs of the last apply.
	outputs(ctx context.Context) (map[string]json.RawMessage, error)
	// destroy destroys the root of owner.
	destroy(ctx context.Context, owner string) (terraform.Destroyed, error)
	// directory is the root's stage directory.
	directory() string
	// where names the root in messages and progress.
	where() string
}

// local is the provider root as a stage of the run's own, its state in the
// run directory.
type local struct{ s *terraform.Stage }

func (l local) init(ctx context.Context) error {
	return l.s.Init(ctx) //nolint:wrapcheck // the stage names Terraform's failure
}

func (l local) managed(ctx context.Context) ([]string, error) {
	if _, err := os.Stat(filepath.Join(l.s.Directory, terraform.StateFile)); err != nil {
		return nil, nil //nolint:nilerr // a stage without state manages nothing
	}
	return l.s.StateList(ctx) //nolint:wrapcheck // the caller names the stage
}

func (l local) apply(ctx context.Context, vars map[string]any) error {
	if err := l.s.Plan(ctx, vars); err != nil {
		return err //nolint:wrapcheck // the stage names Terraform's failure
	}
	return l.s.Apply(ctx, applyBound) //nolint:wrapcheck // the stage names Terraform's failure
}

func (l local) outputs(ctx context.Context) (map[string]json.RawMessage, error) {
	return l.s.Outputs(ctx) //nolint:wrapcheck // the stage names Terraform's failure
}

func (l local) destroy(ctx context.Context, owner string) (terraform.Destroyed, error) {
	return l.s.Destroy(ctx, owner, applyBound) //nolint:wrapcheck // the stage names Terraform's failure
}

func (l local) directory() string { return l.s.Directory }
func (l local) where() string     { return l.s.Where }

// attached is the provider root as the cloud run's Stage, with the
// provider's environment; the cloud run's engine initializes it within
// each apply and destroy, and checks its owner.
type attached struct {
	s    Stage
	env  map[string]string
	name string
	last map[string]json.RawMessage
}

func (*attached) init(context.Context) error { return nil }

func (a *attached) managed(ctx context.Context) ([]string, error) {
	return a.s.StateList(ctx, a.env) //nolint:wrapcheck // the caller names the stage
}

func (a *attached) apply(ctx context.Context, vars map[string]any) error {
	out, err := a.s.Apply(ctx, a.env, vars)
	if err != nil {
		return err //nolint:wrapcheck // the cloud run's engine names the stage
	}
	a.last = out
	return nil
}

func (a *attached) outputs(context.Context) (map[string]json.RawMessage, error) {
	if a.last == nil {
		return nil, fmt.Errorf("%w: %s was never applied", ErrPlatform, a.name)
	}
	return a.last, nil
}

func (a *attached) destroy(ctx context.Context, _ string) (terraform.Destroyed, error) {
	return a.s.Destroy(ctx, a.env) //nolint:wrapcheck // the cloud run's engine names the stage
}

func (a *attached) directory() string { return a.s.Directory() }
func (a *attached) where() string     { return a.name }

// attachedRun reports whether the run is attached to a cloud deployment.
func (p *Provisioner) attachedRun() bool { return p.Deployment != nil }

// rootOf is the provider root the run applies with env: the cloud run's
// Stage for a run attached to a cloud deployment, else a stage of its own.
func (p *Provisioner) rootOf(r testinfrastructure.Run, pv Provider, env map[string]string) (root, error) {
	if !p.attachedRun() {
		return local{p.stage(r, pv, env)}, nil
	}
	if p.Stage == nil {
		return nil, fmt.Errorf("%w: a run attached to a cloud deployment applies %s's root as a stage of the cloud run, and was given none",
			ErrPlatform, pv.Spec().Name)
	}
	return &attached{s: p.Stage, env: env, name: pv.Spec().Name}, nil
}

// stageDirectory is the directory of the provider root's stage, which
// holds its Terraform log.
func (p *Provisioner) stageDirectory(r testinfrastructure.Run) string {
	if p.attachedRun() && p.Stage != nil {
		return p.Stage.Directory()
	}
	return filepath.Join(r.Directory, ProviderDirectory, StageDirectory)
}

// ErrUnreachable is returned for a provider that runs as a container on
// the runner, which the cloud deployment a run is attached to cannot reach.
var ErrUnreachable = errors.New("a provider the cloud deployment cannot reach")

// admitAttached refuses, for a run attached to the cloud deployment of
// hostingEnvironment, a provider that needs a container on the runner: its
// webhooks reach the runner over the Docker bridge, which the deployment
// cannot reach.
func admitAttached(pv Provider, hostingEnvironment string) error {
	if _, bridged := pv.(Bridged); bridged {
		return fmt.Errorf("%w: %s runs as a container on the runner, which the %s hosting environment's deployment cannot reach; "+
			"it runs on local-machine alone", ErrUnreachable, pv.Spec().Name, hostingEnvironment)
	}
	return nil
}

// Admit decides whether a run of provider name against the cloud
// deployment of hostingEnvironment can start, before anything of the
// cloud run is provisioned: the provider is registered, needs no container
// on the runner in its attached form and getenv sets every variable that
// form reads, which an error names, each by the variable the run reads.
func (r *Registry) Admit(name, hostingEnvironment string, getenv func(string) string) error {
	pv, err := r.Lookup(name)
	if err != nil {
		return err
	}
	pv = attachedForm(pv)
	if err := admitAttached(pv, hostingEnvironment); err != nil {
		return err
	}
	spec := pv.Spec()
	var missing []string
	for _, q := range spec.Prerequisites {
		if strings.TrimSpace(getenv(q.Env)) == "" {
			missing = append(missing, q.Env)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s needs %s, which %s not set", ErrPrerequisite, name, strings.Join(missing, ", "), plural(len(missing)))
	}
	return nil
}

// attachedManifest is the manifest each phase of a run attached to the
// cloud deployment reads: the deployment's own, under the capability
// profile of the run, with the vcs section of its provider. It keeps the
// deployment's services, workers, platform and sources and none of its
// credential federation sections, and it is written once, into the run
// directory, which validates it.
func (p *Provisioner) attachedManifest(r testinfrastructure.Run, section deployment.VCS) (string, error) {
	m := *p.Deployment
	m.CapabilityProfile = r.Suite.ID()
	m.Workers = slices.Clone(p.Deployment.Workers)
	for i := range m.Workers {
		m.Workers[i].CapabilityProfile = m.CapabilityProfile
	}
	m.RelyingParties, m.Federation = nil, nil
	m.VCS = &section
	file := filepath.Join(r.Directory, acceptancerun.ManifestFile)
	if err := deployment.Write(file, &m); err != nil {
		return "", fmt.Errorf("%w: the manifest of %s's phases: %w", ErrPlatform, p.Provider, err)
	}
	return file, nil
}

// attachedOptions are the options of the phase name of a run attached to
// the cloud deployment: the phase's feature file against the run's
// manifest, narrowed to the provider's @version-control-provider: tag by
// its dimension, beside the capability profile's tag expression and
// --tags.
func (p *Provisioner) attachedOptions(o acceptancerun.Options, name, manifest string) acceptancerun.Options {
	po := o
	po.Directory = filepath.Join(o.Directory, name)
	po.Features = []string{FeatureFile(name)}
	po.Manifest = manifest
	po.Dimensions = map[string][]string{capabilityprofile.DimensionVersionControlProvider: {p.Provider}}
	return po
}

// profile runs one phase's Go test against its manifest.
func (p *Provisioner) profile(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error) {
	var res journal.Result
	if p.Profile != nil {
		return p.Profile(ctx, l, o)
	}
	err := l.Profile(ctx, o, &res)
	res.Passed = err == nil
	return res, err //nolint:wrapcheck // the lab names the profile's failure
}

// environ is base with each variable env sets replaced by env's value, in
// env's sorted order after base's.
func environ(base []string, env map[string]string) []string {
	out := slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		_, set := env[k]
		return set
	})
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out
}

// Cloud runs version control providers attached to a cloud run's
// deployment, each a Provisioner of Settings for the provider, its
// repositories in Repository's roots.
type Cloud struct {
	Settings   Settings
	Repository string
	Registry   *Registry
	// Configure, when set, adjusts each provider's Provisioner before it
	// runs.
	Configure func(*Provisioner)
}

// Admit is the registry's Admit.
func (c Cloud) Admit(name, hostingEnvironment string, getenv func(string) string) error {
	return c.Registry.Admit(name, hostingEnvironment, getenv)
}

// Environment is the environment of the provider's attached form as getenv
// sets it.
func (c Cloud) Environment(name string, getenv func(string) string) (map[string]string, error) {
	pv, err := c.Registry.Lookup(name)
	if err != nil {
		return nil, err
	}
	return attachedForm(pv).Environment(Host{Getenv: getenv}) //nolint:wrapcheck // the provider names its environment
}

// Secrets are the values getenv sets of the secret prerequisites of the
// provider's attached form.
func (c Cloud) Secrets(name string, getenv func(string) string) []string {
	pv, err := c.Registry.Lookup(name)
	if err != nil {
		return nil
	}
	pv = attachedForm(pv)
	var out []string
	for _, q := range pv.Spec().Prerequisites {
		if v := getenv(q.Env); q.Secret && v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Run runs the provider name attached to the deployment m, its root
// applied and destroyed as st, with o, as RunSuite does.
func (c Cloud) Run(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options, name string, m *deployment.Manifest, st Stage) (journal.Result, error) {
	s := c.Settings
	s.Provider, s.Deployment = name, m
	p := New(s, c.Repository, c.Registry)
	p.Stage = st
	if c.Configure != nil {
		c.Configure(p)
	}
	return p.RunSuite(ctx, l, o)
}
