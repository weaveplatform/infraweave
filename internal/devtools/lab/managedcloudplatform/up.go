package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

var (
	// ErrUp is returned when a run's deployment cannot be brought up.
	ErrUp = errors.New("the managed cloud platform could not be brought up")

	errOutsideCloud = errors.New("inputs name a cloud the hosting environment does not use")
	errNoInputs     = errors.New("no private inputs file was supplied")
)

// New returns the managed cloud platform of the repository at root, which
// runs with settings and reaches each cloud through providers. Its
// run-state store is opened from settings when a run first needs it.
func New(settings Settings, providers *provider.Registry, root string) *Platform {
	p := &Platform{
		Root: root, Terraform: settings.Terraform, Docker: settings.Docker, Providers: providers,
		Settings: settings, RunStateRole: settings.RunStateRole,
	}
	if settings.RunState != "" {
		p.Store = func(ctx context.Context) (StateProbe, error) { return p.openStore(ctx) }
	}
	return p
}

// openStore is RunState, opened from Settings when unset and kept for
// every later stage and teardown. A platform with neither has no store.
// The store signs in as every provider's tools do: with the process's
// environment passed through each provider's Environment, after each
// renewed its credentials. In a job that environment names the aws role
// and no credential until the aws provider adds the web identity token
// file its Refresh writes, without which the S3 store falls back to the
// instance metadata service, which a hosted runner does not have.
func (p *Platform) openStore(ctx context.Context) (runstate.Store, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.RunState != nil {
		return p.RunState, nil
	}
	if p.Settings.RunState == "" {
		return nil, ErrNoRunState
	}
	environ := p.environ()
	for _, id := range p.providers().IDs() {
		pr, err := p.providers().Lookup(id)
		if err != nil {
			continue
		}
		if err := pr.Refresh(ctx); err != nil {
			return nil, fmt.Errorf("open the run-state store: refresh %s credentials: %w", id, err)
		}
		environ = pr.Environment(environ)
	}
	open := p.runStateOpener
	if open == nil {
		open = runstate.Open
	}
	s, err := open(ctx, p.Settings.RunState, p.Settings.RunStateRole, p.Settings.RunStateRegion, environ)
	if err != nil {
		return nil, fmt.Errorf("open the run-state store: %w", err)
	}
	p.RunState = s
	return s, nil
}

// Up brings up the run r's deployment, after a Preflight of the same run
// passed: it reads every worker pool cloud's inputs and the release pins;
// writes the journal, every stage pending and mirrored to the run-state
// store, before anything is applied; keeps review.json beside it in the
// store; renews every provider's credentials for as long as it runs;
// hosts and onboards the deployment; creates the run's sources repository
// in the test GitHub organization; attaches every worker pool cloud's
// pools; and holds the vCPUs the run's instances use to the bound.
// Cancelling ctx interrupts every Terraform command it started.
//
// It returns the journal on every path on which it wrote one, so the
// caller tears down whatever was started; before that it returns a zero
// Deployment, and nothing exists.
func (p *Platform) Up(ctx context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	env, err := p.environment(r.Suite.HostingEnvironment)
	if err != nil {
		return journal.Deployment{}, fmt.Errorf("%w: %w", ErrUp, err)
	}
	m := env.ManagedCloudPlatform
	if m == nil {
		return journal.Deployment{}, fmt.Errorf("%w: %s describes no managed cloud platform", ErrUp, env.Name)
	}
	review, err := os.ReadFile(filepath.Join(r.Directory, ReviewFile)) //nolint:gosec // the run directory's own review
	if err != nil {
		return journal.Deployment{}, fmt.Errorf("%w: preflight wrote no %s: %w", ErrUp, ReviewFile, err)
	}
	clouds, err := p.readClouds(env.Name, m)
	if err != nil {
		return journal.Deployment{}, err
	}
	rel, err := p.readRelease(ctx)
	if err != nil {
		return journal.Deployment{}, fmt.Errorf("%w: %w", ErrUp, err)
	}
	store, err := p.openStore(ctx)
	if err != nil {
		return journal.Deployment{}, fmt.Errorf("%w: %w", ErrUp, err)
	}

	expires, _ := Deadline(p.now(), m.Bounds)
	d := &journal.Deployment{
		Owner: r.Owner, HostingEnvironment: env.Name, CapabilityProfile: r.Suite.ID(),
		WorkflowRun: journal.WorkflowRun(p.getenv()), Terraform: p.terraformPath(), DefinitionSHA256: env.Digest,
		Parallelism: m.Bounds.Parallelism, CleanupSeconds: m.Bounds.CleanupSeconds,
		ExpiresAt:                     expires.UTC().Truncate(time.Second),
		ProvisionedTestInfrastructure: string(capabilityprofile.InfrastructureManagedCloudPlatform),
		Clouds:                        map[string]*journal.Cloud{},
	}
	identifiers := map[string]provider.Identifiers{}
	var providers []provider.Provider
	for _, cloud := range m.WorkerPoolClouds {
		d.Clouds[cloud] = &journal.Cloud{Identifiers: clouds[cloud].Identifiers}
		identifiers[cloud] = provider.Identifiers(clouds[cloud].Identifiers)
		pr, _ := p.providers().Lookup(cloud) // readClouds found every one
		providers = append(providers, pr)
	}
	var all []stages.Stage
	for _, root := range m.Roots {
		all = append(all, stages.Stage{Cloud: root.Cloud(), Role: root.Role, Root: root.Path})
	}
	j, err := stages.Create(ctx, r.Directory, d, all, store)
	if err != nil {
		return journal.Deployment{}, fmt.Errorf("%w: %w", ErrUp, err)
	}
	if err := store.Put(ctx, path.Join(runstate.OwnerKey(r.Owner), ReviewFile), review); err != nil {
		return *j.Value(), fmt.Errorf("%w: keep %s: %w", ErrUp, ReviewFile, err)
	}

	redactor := j.Value().Redactor()
	p.redactAdminToken(redactor)
	e := &stages.Engine{
		Terraform: p.terraformPath(), Root: p.Root, Directory: r.Directory, Processes: command.NewProcesses(p.commands()),
		Journal: j, Providers: providers, Bounds: m.Bounds, Progress: r.Progress, Redactor: redactor, Store: store, Env: p.stageEnv,
	}
	stopInterrupt := context.AfterFunc(ctx, func() { _ = e.Interrupt() })
	defer stopInterrupt()
	stopRefresh := e.KeepFresh(ctx)
	defer stopRefresh()

	h, err := p.host(ctx, r, e, clouds, rel)
	if err != nil {
		return *j.Value(), fmt.Errorf("%w: %w", ErrUp, err)
	}
	p.hosted.Store(r.Owner, h.Config)
	if err := p.sources(ctx, e, m); err != nil {
		return *j.Value(), fmt.Errorf("%w: %w", ErrUp, err)
	}
	if err := p.attachPools(ctx, e, clouds, h, rel); err != nil {
		return *j.Value(), fmt.Errorf("%w: %w", ErrUp, err)
	}
	if err := CheckRunning(ctx, p.providers(), identifiers, r.Owner, m.Bounds); err != nil {
		return *j.Value(), fmt.Errorf("%w: %w", ErrUp, err)
	}
	if err := p.federate(ctx, e, m, clouds, h); err != nil {
		return *j.Value(), fmt.Errorf("%w: %w", ErrUp, err)
	}
	return *j.Value(), nil
}

// readClouds reads the inputs of every worker pool cloud of m, the hosting
// environment's own with its hosting section, each through its provider's
// identifier keys, and reports every cloud that has no provider or whose
// inputs cannot be read.
func (p *Platform) readClouds(hosting string, m *capabilityprofile.ManagedCloudPlatform) (map[string]inputs.Cloud, error) {
	files, outside, err := cloudFiles(p.Settings.CloudInputs, m.WorkerPoolClouds)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUp, err)
	}
	var errs []error
	for _, cloud := range outside {
		errs = append(errs, fmt.Errorf("%s: %w", cloud, errOutsideCloud))
	}
	read := map[string]inputs.Cloud{}
	for _, cloud := range m.WorkerPoolClouds {
		pr, err := p.providers().Lookup(cloud)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cloud, err))
			continue
		}
		if files[cloud] == "" {
			errs = append(errs, fmt.Errorf("%s: %w", cloud, errNoInputs))
			continue
		}
		in, err := p.readInputs(files[cloud], cloud, cloud == hosting, pr.IdentifierKeys())
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cloud, err))
			continue
		}
		read[cloud] = in
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%w: %w", ErrUp, errors.Join(errs...))
	}
	return read, nil
}

// git is the git executable that reads the module revision.
func (p *Platform) git() string {
	if p.Git != "" {
		return p.Git
	}
	return "git"
}

// OpenRunState opens the run-state store Settings name, as a run's stages
// and teardown do, and keeps it as RunState: the command that tears down
// a run another process started opens it through here.
func (p *Platform) OpenRunState(ctx context.Context) (runstate.Store, error) {
	return p.openStore(ctx)
}
