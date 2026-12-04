package vcsplatform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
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
	settings Settings
	mu       sync.Mutex
	runs     map[string]*gitLabRun
}

type gitLabRun struct {
	service     *gitlab.Service
	stage       *RepositoryStage
	manifest    *deployment.VCSLab
	environment []string
}

var _ platform.Platform = (*Platform)(nil)

// New binds the provider to the suite's runtime. The Go GitLab service is
// the first provider that uses these hooks.
func New(settings Settings) (*Platform, error) {
	if settings.Provider != "gitlab" {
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
	return &Platform{settings: settings, runs: make(map[string]*gitLabRun)}, nil
}

func localRun(r platform.Run) platform.Run {
	r.Suite.Optional = nil
	return r
}

// Preflight verifies the configured provider's root and Docker services.
func (p *Platform) Preflight(ctx context.Context, r platform.Run) (platform.Prerequisites, error) {
	root := filepath.Join(p.settings.Repository, "test", "terraform", "vcs", providers[p.settings.Provider].root)
	if _, err := os.Stat(filepath.Join(root, "main.tf")); err != nil {
		return platform.Prerequisites{}, fmt.Errorf("%w: %s root: %w", ErrPrerequisite, p.settings.Provider, err)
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
	return j, p.upGitLab(ctx, r)
}

func (p *Platform) upGitLab(ctx context.Context, r platform.Run) error {
	local, err := gitlab.New(r, gitlab.Settings{Docker: p.settings.Docker, Runner: p.settings.Runner, Env: p.settings.Env})
	if err != nil {
		return fmt.Errorf("VCS provider: %w", err)
	}
	run := &gitLabRun{service: local}
	p.mu.Lock()
	p.runs[r.Owner] = run
	p.mu.Unlock()
	if err := local.Up(ctx); err != nil {
		return fmt.Errorf("VCS provider startup: %w", err)
	}
	gateway, err := local.Gateway(ctx)
	if err != nil {
		return fmt.Errorf("VCS webhook path: %w", err)
	}
	env := append(append([]string(nil), p.settings.Env...), local.RepositoryEnv()...)
	run.stage, err = NewRepositoryStage(p.settings.Provider, r, RepositorySettings{
		Repository: p.settings.Repository, Terraform: p.settings.Terraform, Runner: p.settings.Runner, Env: env,
	})
	if err != nil {
		return err
	}
	repos, err := run.stage.Up(ctx, time.Now())
	if err != nil {
		return err
	}
	run.environment = append(run.stage.stage.Env,
		"GOWORK=off", "INFRAWEAVE_TEST_VCS_NAMESPACE="+repos.Namespace, "INFRAWEAVE_TEST_VCS_REPOSITORY="+repos.Repository,
		"INFRAWEAVE_TEST_VCS_OTHER="+repos.Other, "INFRAWEAVE_TEST_VCS_HOST="+repos.Host, "INFRAWEAVE_TEST_VCS_TOKEN="+repos.Token,
	)
	hooks := filepath.Join(r.Directory, "hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		return fmt.Errorf("VCS hook journals: %w", err)
	}
	run.manifest = &deployment.VCSLab{
		PublicURL: "http://" + net.JoinHostPort(gateway, "8765"), WebhookListen: "0.0.0.0:8765", HookJournals: hooks,
		TerraformRoot: run.stage.stage.Root, TerraformDataDirectory: filepath.Join(run.stage.stage.Directory, terraform.DataDirectory),
		TerraformVariables: filepath.Join(run.stage.stage.Directory, terraform.VariablesFile),
	}
	return p.sourceContract(ctx, r, run)
}

func (p *Platform) sourceContract(ctx context.Context, r platform.Run, run *gitLabRun) error {
	dir := filepath.Join(r.Directory, evidence.Directory)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("VCS evidence directory: %w", err)
	}
	log, err := os.OpenFile(filepath.Join(dir, "vcs-source.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // the run owns the directory
	if err != nil {
		return fmt.Errorf("VCS source log: %w", err)
	}
	defer func() { _ = log.Close() }()
	if err := command.Run(ctx, p.settings.Runner, command.Spec{
		Path: p.settings.Go, Dir: p.settings.Repository, Env: run.environment,
		Args: []string{
			"test", "-count=1", "-v", "-run", "^TestE2EGitLabLab$",
			"-covermode=atomic", "-coverpkg=" + scenario.Module + "/...",
			"-coverprofile=" + filepath.Join(r.Directory, "vcs-source.out"), "./internal/vcs/internal/adapters/gitlab",
		},
		Stdout: log, Stderr: log, Bound: 15 * time.Minute, Progress: r.Progress, Where: r.Suite.Name,
		Label: "GitLab source contract",
	}); err != nil {
		return fmt.Errorf("GitLab source contract: %w", err)
	}
	return nil
}

func (p *Platform) deployment(owner string) *gitLabRun {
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
	d.DeployedOn, d.VCS = "vcs", run.manifest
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
	var err error
	if run := p.deployment(r.Owner); run != nil {
		if run.stage != nil {
			err = run.stage.Down(ctx)
		}
		if err == nil {
			err = run.service.Down(ctx)
		}
	}
	local, localErr := p.settings.Local.Down(ctx, r)
	return local, errors.Join(err, localErr)
}
