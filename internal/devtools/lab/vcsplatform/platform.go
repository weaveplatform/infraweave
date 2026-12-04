package vcsplatform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/gitlab"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

const (
	providerInputs = "vcs-provider.json"
	sourceCoverage = "vcs-source.out"
)

// Settings name the repository, tools, and local services VCS scenarios use.
type Settings struct {
	Repository, Terraform, Docker, Go string
	Provider                          string
	Local                             platform.Platform
	Runner                            command.Runner
	Env                               []string
}

// Platform provisions a VCS provider beside one run of Docker services.
type Platform struct {
	settings   Settings
	definition provider
	mu         sync.Mutex
	runs       map[string]*providerRun
}

// Provider starts a run's VCS fixture and opens its webhook delivery path.
// Construction is side-effect free so an interrupted run can resume Down.
type Provider interface {
	Up(context.Context) error
	RepositoryEnv() []string
	Delivery(context.Context) (publicURL, listen string, err error)
	Down(context.Context) error
}

type providerRun struct {
	service     Provider
	stage       *RepositoryStage
	manifest    *deployment.VCSLab
	environment []string
}

var _ platform.Platform = (*Platform)(nil)

// New binds the provider to the suite's runtime.
func New(settings Settings) (*Platform, error) {
	definition := providers[settings.Provider]
	if definition.newService == nil {
		return nil, fmt.Errorf("%w %q", ErrProvider, settings.Provider)
	}
	if settings.Local == nil {
		return nil, fmt.Errorf("%w: VCS requires a Docker services platform", ErrPrerequisite)
	}
	if settings.Go == "" {
		settings.Go = "go"
	}
	if settings.Runner == nil {
		settings.Runner = command.Exec{}
	}
	if settings.Env == nil {
		settings.Env = os.Environ()
	}
	return &Platform{settings: settings, definition: definition, runs: make(map[string]*providerRun)}, nil
}

func localRun(r platform.Run) platform.Run {
	r.Suite.Optional = nil
	return r
}

// Preflight verifies the configured provider's root and Docker services.
func (p *Platform) Preflight(ctx context.Context, r platform.Run) (platform.Prerequisites, error) {
	provider := p.definition
	if _, err := provider.environment(p.settings.Provider, p.settings.Env, r.Suite.Optional, &evidence.Redactor{}); err != nil {
		if errors.Is(err, ErrOptionalProvider) {
			return platform.Prerequisites{SkipReason: err.Error()}, nil
		}
		return platform.Prerequisites{}, err
	}
	root := filepath.Join(p.settings.Repository, "test", "terraform", "vcs", provider.root)
	if _, err := os.Stat(filepath.Join(root, "main.tf")); err != nil {
		return platform.Prerequisites{}, fmt.Errorf("%w: %s root: %w", ErrPrerequisite, p.settings.Provider, err)
	}
	service, err := provider.newService(r, p.settings)
	if err != nil {
		return platform.Prerequisites{}, fmt.Errorf("%w: %w", ErrPrerequisite, err)
	}
	if check, ok := service.(interface{ Check(context.Context) error }); ok {
		if err := check.Check(ctx); err != nil {
			return platform.Prerequisites{}, fmt.Errorf("%w: %w", ErrPrerequisite, err)
		}
	}
	pre, err := p.settings.Local.Preflight(ctx, localRun(r))
	if err != nil {
		return pre, fmt.Errorf("%w: %w", ErrPrerequisite, err)
	}
	return pre, nil
}

// Up applies Docker services, starts GitLab, and provisions and verifies
// the repositories before the feature harness attaches.
func (p *Platform) Up(ctx context.Context, r platform.Run) (journal.Deployment, error) {
	j, err := p.settings.Local.Up(ctx, localRun(r))
	if err != nil {
		return j, fmt.Errorf("VCS Docker services: %w", err)
	}
	j.Platform, j.Provider = string(suite.PlatformVCS), p.settings.Provider
	if err := journal.Write(r.Directory, &j); err != nil {
		return j, fmt.Errorf("write VCS deployment journal: %w", err)
	}
	return j, p.upProvider(ctx, r)
}

func gitLabService(r platform.Run, s Settings) (Provider, error) {
	fixture, err := gitlab.New(r, gitlab.Settings{Docker: s.Docker, Runner: s.Runner, Env: s.Env})
	if err != nil {
		return nil, fmt.Errorf("construct local provider fixture: %w", err)
	}
	return fixture, nil
}

func (p *Platform) upProvider(ctx context.Context, r platform.Run) error {
	service, err := p.definition.newService(r, p.settings)
	if err != nil {
		return fmt.Errorf("VCS provider: %w", err)
	}
	run := &providerRun{service: service}
	p.mu.Lock()
	p.runs[r.Owner] = run
	p.mu.Unlock()
	if err := service.Up(ctx); err != nil {
		return fmt.Errorf("VCS provider startup: %w", err)
	}
	public, listen, err := service.Delivery(ctx)
	if err != nil {
		return fmt.Errorf("VCS webhook path: %w", err)
	}
	inputs := service.RepositoryEnv()
	record := privateInputs{Owner: r.Owner, Provider: p.settings.Provider, Env: inputs}
	if err := journal.WriteJSON(filepath.Join(r.Directory, providerInputs), record); err != nil {
		return fmt.Errorf("write private VCS inputs: %w", err)
	}
	env := append(append([]string(nil), p.settings.Env...), inputs...)
	redactor := &evidence.Redactor{}
	redactInputs(redactor, inputs)
	run.stage, err = NewRepositoryStage(p.settings.Provider, r, RepositorySettings{
		Repository: p.settings.Repository, Terraform: p.settings.Terraform, Runner: p.settings.Runner, Env: env, Redactor: redactor,
	})
	if err != nil {
		return err
	}
	repos, err := run.stage.Up(ctx, time.Now())
	if err != nil {
		return err
	}
	provider := p.definition
	if provider.sourceHost != "" {
		repos.Host = providerValue(p.settings.Env, provider.sourceHost)
	}
	if provider.sourceUser != "" {
		repos.User = providerValue(p.settings.Env, provider.sourceUser)
	}
	if provider.sourceToken != "" {
		repos.Token = providerValue(p.settings.Env, provider.sourceToken)
	}
	if repos.Token == "" {
		return fmt.Errorf("%w: %s did not provide an integration credential", ErrRepositories, p.settings.Provider)
	}
	run.stage.stage.Redactor.Secret(repos.Token, "[redacted VCS credential]")
	run.environment = append(append([]string(nil), run.stage.stage.Env...),
		"GOWORK=off", "INFRAWEAVE_TEST_VCS_NAMESPACE="+repos.Namespace, "INFRAWEAVE_TEST_VCS_REPOSITORY="+repos.Repository,
		"INFRAWEAVE_TEST_VCS_OTHER="+repos.Other, "INFRAWEAVE_TEST_VCS_HOST="+repos.Host,
		"INFRAWEAVE_TEST_VCS_USER="+repos.User, "INFRAWEAVE_TEST_VCS_TOKEN="+repos.Token,
	)
	hooks := filepath.Join(r.Directory, "hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		return fmt.Errorf("VCS hook journals: %w", err)
	}
	run.manifest = &deployment.VCSLab{
		PublicURL: public, WebhookListen: listen, HookJournals: hooks,
		TerraformRoot: run.stage.stage.Root, TerraformDataDirectory: filepath.Join(run.stage.stage.Directory, terraform.DataDirectory),
		TerraformVariables: filepath.Join(run.stage.stage.Directory, terraform.VariablesFile), TerraformExecutable: run.stage.stage.Terraform,
	}
	if configure, ok := service.(interface{ Manifest(*deployment.VCSLab) }); ok {
		configure.Manifest(run.manifest)
	}
	return p.sourceContract(ctx, r, run)
}

func (p *Platform) sourceContract(ctx context.Context, r platform.Run, run *providerRun) error {
	log, err := os.CreateTemp(r.Directory, "vcs-source-log-")
	if err != nil {
		return fmt.Errorf("VCS source log: %w", err)
	}
	defer func() { _ = log.Close() }()
	defer func() { _ = os.Remove(log.Name()) }()
	provider := p.definition
	label := p.settings.Provider + " source contract"
	runErr := command.Run(ctx, p.settings.Runner, command.Spec{
		Path: p.settings.Go, Dir: p.settings.Repository, Env: run.environment,
		Args: []string{
			"test", "-count=1", "-v", "-run", "^" + provider.sourceTest + "$",
			"-covermode=atomic", "-coverpkg=" + scenario.Module + "/...",
			"-coverprofile=" + filepath.Join(r.Directory, sourceCoverage), "./internal/vcs/internal/adapters/" + provider.root,
		},
		Stdout: log, Stderr: log, Bound: 15 * time.Minute, Progress: r.Progress, Where: r.Suite.Name,
		Label: label,
	})
	if runErr != nil {
		runErr = fmt.Errorf("%s: %w", label, runErr)
	}
	closeErr := log.Close()
	raw, readErr := os.ReadFile(log.Name()) //nolint:gosec // the private log written above
	if closeErr != nil || readErr != nil {
		return errors.Join(runErr, fmt.Errorf("read private VCS source log: %w", errors.Join(closeErr, readErr)))
	}
	return errors.Join(runErr, evidence.Publish(r.Directory, "vcs-source.log", string(raw), run.stage.stage.Redactor))
}

func (p *Platform) deployment(owner string) *providerRun {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.runs[owner]
}

// ScenarioEnvironment provides the run's scoped provider outputs to the
// scenario process without placing them in the manifest.
func (p *Platform) ScenarioEnvironment(owner string) []string {
	if r := p.deployment(owner); r != nil {
		return r.environment
	}
	return nil
}

// ScenarioRedactor removes the run's private provider inputs from published logs.
func (p *Platform) ScenarioRedactor(owner string) *evidence.Redactor {
	if r := p.deployment(owner); r != nil && r.stage != nil {
		return r.stage.stage.Redactor
	}
	return nil
}

// Attach adds the VCS delivery configuration to the Docker service manifest.
func (p *Platform) Attach(ctx context.Context, j journal.Deployment) (deployment.Deployment, error) {
	d, err := p.settings.Local.Attach(ctx, j)
	if err != nil {
		return d, fmt.Errorf("attach VCS Docker services: %w", err)
	}
	run := p.deployment(j.Owner)
	if run == nil || run.manifest == nil {
		return deployment.Deployment{}, fmt.Errorf("%w: no VCS deployment for this owner", ErrRepositories)
	}
	d.DeployedOn, d.VCS = suite.PlatformVCS, run.manifest
	return d, nil
}

// Diagnostics retains the local platform's evidence.
func (p *Platform) Diagnostics(ctx context.Context, r platform.Run) error {
	if err := p.settings.Local.Diagnostics(ctx, r); err != nil {
		return fmt.Errorf("VCS Docker services diagnostics: %w", err)
	}
	return nil
}

// Down removes the repositories before their provider container. Docker
// services are removed even after a provider-stage failure.
func (p *Platform) Down(ctx context.Context, r platform.Run) (journal.Cleanup, error) {
	run := p.deployment(r.Owner)
	var providerErr error
	if run == nil {
		run, providerErr = p.resume(r)
	}
	if providerErr == nil {
		if hooks, ok := run.service.(interface{ RestoreHooks(context.Context) error }); ok {
			providerErr = hooks.RestoreHooks(ctx)
		}
		if run.stage != nil {
			stageErr := run.stage.Down(ctx)
			if verify, ok := run.service.(interface {
				VerifyRemoved(context.Context, [2]string) error
			}); ok && stageErr == nil {
				names, ok, err := run.stage.repositoryNames()
				stageErr = err
				if err == nil && ok {
					stageErr = verify.VerifyRemoved(ctx, names)
				}
			}
			providerErr = errors.Join(providerErr, stageErr)
		}
		if providerErr == nil || p.definition.hosted {
			providerErr = errors.Join(providerErr, run.service.Down(ctx))
		}
		if providerErr == nil {
			providerErr = p.removeProviderInputs(r)
		}
	}
	local, localErr := p.settings.Local.Down(ctx, r)
	if providerErr != nil && local.Owner != "" {
		local.Passed = false
		local.PrivateInputsRemoved = false
		local.Error = providerErr.Error()
		localErr = errors.Join(localErr, journal.WriteJSON(filepath.Join(r.Directory, journal.CleanupFile), local))
	}
	return local, errors.Join(providerErr, localErr, collectSourceCoverage(r.Directory))
}

type privateInputs struct {
	Owner    string   `json:"owner"`
	Provider string   `json:"provider"`
	Env      []string `json:"env"`
}

func redactInputs(redactor *evidence.Redactor, env []string) {
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		if key == "GITLAB_TOKEN" || key == "SEED_TOKEN" || key == "TF_VAR_admin_password" {
			redactor.Secret(value, "[redacted VCS credential]")
		}
	}
}

func (p *Platform) resume(r platform.Run) (*providerRun, error) {
	service, err := p.definition.newService(r, p.settings)
	if err != nil {
		return nil, fmt.Errorf("resume VCS provider: %w", err)
	}
	run := &providerRun{service: service}
	state := filepath.Join(r.Directory, "repositories", terraform.StateFile)
	if _, err := os.Stat(state); errors.Is(err, os.ErrNotExist) {
		return run, nil
	} else if err != nil {
		return nil, fmt.Errorf("inspect VCS state: %w", err)
	}
	var record privateInputs
	if err := journal.ReadJSON(filepath.Join(r.Directory, providerInputs), &record); err != nil {
		return nil, fmt.Errorf("resume private VCS inputs: %w", err)
	}
	if record.Owner != r.Owner || record.Provider != p.settings.Provider {
		return nil, fmt.Errorf("%w: the VCS inputs name another owner or provider", ErrRepositories)
	}
	env := append(append([]string(nil), p.settings.Env...), record.Env...)
	redactor := &evidence.Redactor{}
	redactInputs(redactor, record.Env)
	run.stage, err = NewRepositoryStage(p.settings.Provider, r, RepositorySettings{
		Repository: p.settings.Repository, Terraform: p.settings.Terraform, Runner: p.settings.Runner, Env: env, Redactor: redactor,
		resume: true,
	})
	return run, err
}

func (p *Platform) removeProviderInputs(r platform.Run) error {
	for _, file := range []string{
		filepath.Join("repositories", terraform.PlanFile), filepath.Join("repositories", terraform.StateFile+".backup"),
		filepath.Join("repositories", terraform.StateFile), providerInputs,
	} {
		if err := os.Remove(filepath.Join(r.Directory, file)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove VCS private input: %w", err)
		}
	}
	p.mu.Lock()
	delete(p.runs, r.Owner)
	p.mu.Unlock()
	return nil
}

func collectSourceCoverage(directory string) error {
	source := filepath.Join(directory, sourceCoverage)
	if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("VCS source coverage: %w", err)
	}
	coverage := filepath.Join(directory, scenario.CoverLab)
	if err := os.MkdirAll(coverage, 0o750); err != nil {
		return fmt.Errorf("VCS source coverage: %w", err)
	}
	if err := os.Rename(source, filepath.Join(coverage, sourceCoverage)); err != nil {
		return fmt.Errorf("VCS source coverage: %w", err)
	}
	return nil
}
