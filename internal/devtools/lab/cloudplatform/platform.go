package cloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// WorkerProvider supplies the cloud-specific checks and Kubernetes access
// needed to provision, attach and remove worker hosting.
type WorkerProvider interface {
	Provider
	ReadbackProvider
	ClusterAccess
}

// Settings are the inputs to one managed worker suite invocation.
type Settings struct {
	Repository, Git, WorkerArtifacts, ServerImage string
	State                                         runstate.Settings
	Inputs                                        map[string]string
	Providers                                     map[string]WorkerProvider
	Local                                         *dockerservices.Platform
	Runner                                        command.Runner
}

// Platform runs the host and worker stages through the normal lab lifecycle.
// Each instance is scoped to one CLI invocation.
type Platform struct {
	settings      Settings
	current       *workerRun
	installTunnel func(context.Context, string) error
}

type workerRun struct {
	owner    string
	suite    suite.Suite
	stages   WorkerStages
	release  Release
	inputs   map[string]Inputs
	host     *WorkerHost
	manifest *deployment.Deployment
}

var _ platform.Platform = (*Platform)(nil)

// New prepares the platform without contacting any provider.
func New(settings Settings) *Platform {
	if settings.Runner == nil {
		settings.Runner = command.Exec{}
	}
	if settings.Git == "" {
		settings.Git = "git"
	}
	return &Platform{
		settings: settings,
		installTunnel: func(ctx context.Context, destination string) error {
			return tunnel.Install(ctx, tunnel.Pinned, runtime.GOOS, runtime.GOARCH, destination)
		},
	}
}

// Preflight checks all required tools, credentials, roots and release inputs
// before writing the remote journal or starting a fixture.
func (p *Platform) Preflight(ctx context.Context, r platform.Run) (platform.Prerequisites, error) {
	return p.preflight(ctx, r, runtime.GOOS, runtime.GOARCH)
}

func (p *Platform) preflight(ctx context.Context, r platform.Run, goos, goarch string) (platform.Prerequisites, error) {
	s := p.settings
	if p.current != nil || s.Local == nil || r.Suite.Bounds == nil || r.Suite.Platform != r.Platform || r.Suite.Target != suite.TargetDeployed {
		return platform.Prerequisites{}, fmt.Errorf("%w: the suite needs its deployed cloud platform and bounds", ErrPreflight)
	}
	if goos != "linux" || (goarch != "amd64" && goarch != "arm64") {
		return platform.Prerequisites{}, fmt.Errorf("%w: the pinned Dex tunnel requires a Linux amd64 or arm64 runner", ErrPreflight)
	}
	pre, err := s.Local.Preflight(ctx, r)
	if err != nil {
		return pre, fmt.Errorf("runner services: %w", err)
	}
	if err := p.checkCheckout(ctx, r.Revision, r.Suite); err != nil {
		return pre, err
	}
	release, err := ReadRelease(r.Revision, s.WorkerArtifacts, s.ServerImage)
	if err != nil {
		return pre, err
	}
	if !release.coverage {
		return pre, fmt.Errorf("%w: use instrumented preview manifests for both the worker and server", ErrPreflight)
	}
	if release.worker.RunnerImages["terraform"] == "" {
		return pre, fmt.Errorf("%w: the worker artifacts must include a pinned Terraform runner image", ErrPreflight)
	}
	providers := make(map[string]Provider, len(s.Providers))
	for cloud, provider := range s.Providers {
		providers[cloud] = provider
	}
	inputs, err := Preflight(ctx, s.Repository, r.Suite, s.Inputs, providers)
	if err != nil {
		return pre, err
	}
	if _, err := exec.LookPath("kubectl"); err != nil {
		return pre, fmt.Errorf("%w: kubectl is required for worker setup and cleanup", ErrPreflight)
	}
	for _, cloud := range r.Suite.Clouds {
		input := inputs[cloud]
		var pools []poolInput
		if err := json.Unmarshal(input.Deployment["pools"], &pools); err != nil || !slices.ContainsFunc(pools, func(p poolInput) bool {
			return p.Mode == "Managed" && p.Capacity != nil && *p.Capacity > 0
		}) {
			return pre, fmt.Errorf("%w: %s needs a Managed worker pool with at least one slot", ErrPreflight, cloud)
		}
		tool := s.Providers[cloud].ClusterCredential(input.Identifiers, input.ClusterRequest.Name).Command
		if _, err := exec.LookPath(tool); err != nil {
			return pre, fmt.Errorf("%w: %s needs the Kubernetes credential tool %s", ErrPreflight, cloud, tool)
		}
	}
	stages, err := p.stages(ctx, r, s.Local.Terraform)
	if err != nil {
		return pre, err
	}
	if err := stages.State.CheckUnused(ctx); err != nil {
		return pre, fmt.Errorf("%w: %w", ErrPreflight, err)
	}
	stages.RuntimeCoverage = release.coverage
	for _, input := range inputs {
		stages.Redactor.Identifiers(input.Identifiers)
	}
	selected, bounds := r.Suite, *r.Suite.Bounds
	selected.Bounds = &bounds
	selected.Clouds = slices.Clone(selected.Clouds)
	p.current = &workerRun{owner: r.Owner, suite: selected, stages: stages, release: release, inputs: inputs}
	return pre, nil
}

func (p *Platform) stages(ctx context.Context, r platform.Run, executable string) (WorkerStages, error) {
	s := p.settings
	store, err := runstate.Open(ctx, s.State)
	if err != nil {
		return WorkerStages{}, fmt.Errorf("open private cloud run state: %w", err)
	}
	state, err := store.Run(r.Owner)
	if err != nil {
		return WorkerStages{}, fmt.Errorf("select the cloud run state: %w", err)
	}
	return WorkerStages{
		State: state, Repository: s.Repository, Directory: r.Directory, Revision: r.Revision,
		Terraform: executable, Runner: s.Runner, Progress: r.Progress, Redactor: &evidence.Redactor{},
	}, nil
}

func (p *Platform) checkCheckout(ctx context.Context, revision string, selected suite.Suite) error {
	s := p.settings
	roots := make([]string, 0, 3+2*len(selected.Clouds))
	roots = append(roots, "deploy/terraform/modules/workers", s.Local.Root, rootPath(s.Repository, selected.PlatformCloud(), Host))
	for _, cloud := range selected.Clouds {
		roots = append(roots, rootPath(s.Repository, cloud, Cluster), rootPath(s.Repository, cloud, Deployment))
	}
	return checkCheckout(ctx, s.Runner, s.Git, s.Repository, revision, roots...)
}

func checkCheckout(ctx context.Context, runner command.Runner, git, repository, revision string, roots ...string) error {
	if !commit.MatchString(revision) {
		return fmt.Errorf("%w: the cloud run requires a full checkout revision", ErrStage)
	}
	spec := command.Spec{Path: git, Dir: repository, Bound: time.Minute}
	var result bytes.Buffer
	spec.Stdout = &result
	spec.Args = []string{"rev-parse", "HEAD"}
	if err := command.Run(ctx, runner, spec); err != nil {
		return fmt.Errorf("read the cloud run checkout: %w", err)
	}
	if strings.TrimSpace(result.String()) != revision {
		return fmt.Errorf("%w: the checkout must match the recorded revision %s", ErrStage, revision)
	}
	result.Reset()
	spec.Args = append([]string{"status", "--porcelain", "-z", "--untracked-files=all", "--ignored=matching", "--"}, roots...)
	if err := command.Run(ctx, runner, spec); err != nil {
		return fmt.Errorf("check the cloud run's Terraform roots: %w", err)
	}
	for row := range strings.SplitSeq(result.String(), "\x00") {
		if row == "" {
			continue
		}
		path, ignored := strings.CutPrefix(row, "!! ")
		if !ignored {
			return fmt.Errorf("%w: commit the changes in the cloud run's Terraform roots before using them", ErrStage)
		}
		if loadsTerraformInput(path) {
			return fmt.Errorf("%w: remove ignored Terraform inputs from the cloud run's roots before using them", ErrStage)
		}
	}
	return nil
}

// Terraform loads these inputs automatically, including files ignored by Git.
func loadsTerraformInput(path string) bool {
	if strings.HasSuffix(path, "/") {
		return false
	}
	name := filepath.Base(path)
	return name == ".terraform.lock.hcl" || name == "terraform.tfvars" || name == "terraform.tfvars.json" ||
		strings.HasSuffix(name, ".auto.tfvars") || strings.HasSuffix(name, ".auto.tfvars.json") ||
		strings.HasSuffix(name, ".tf") || strings.HasSuffix(name, ".tf.json")
}

// Up records the run before starting its runner-hosted Dex, the cloud host,
// and its worker deployments. A partial run always returns its receipt.
func (p *Platform) Up(ctx context.Context, r platform.Run) (journal.Deployment, error) {
	current := p.current
	if current == nil || current.owner != r.Owner || current.stages.Revision != r.Revision || current.stages.Directory != r.Directory ||
		current.suite.Name != r.Suite.Name || current.suite.Digest != r.Suite.Digest || current.suite.Platform != r.Platform ||
		r.Suite.Platform != r.Platform || current.suite.PlatformCloud() != r.Suite.PlatformCloud() ||
		!slices.Equal(current.suite.Clouds, r.Suite.Clouds) || r.Suite.Bounds == nil || *current.suite.Bounds != *r.Suite.Bounds {
		return journal.Deployment{}, fmt.Errorf("%w: apply requires this run's successful preflight", ErrStage)
	}
	location := current.stages.State.Location()
	j := journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers,
		Owner: r.Owner, Suite: r.Suite.Name, Revision: r.Revision,
		Platform: string(r.Platform), Terraform: current.stages.Terraform,
		State: &location,
	}
	if err := journal.Claim(r.Directory, j); err != nil {
		if errors.Is(err, os.ErrExist) {
			return journal.Deployment{}, fmt.Errorf("%w: the run directory already has a deployment receipt", ErrStage)
		}
		return journal.Deployment{}, fmt.Errorf("write the local cloud run receipt: %w", err)
	}
	if err := current.stages.Begin(ctx, r.Owner, r.Suite, current.inputs); err != nil {
		if errors.Is(err, runstate.ErrChanged) {
			return journal.Deployment{}, errors.Join(err, os.Remove(filepath.Join(r.Directory, journal.File)))
		}
		return j, err
	}
	if err := current.stages.Redactor.ScrubError(p.provision(ctx, r, current)); err != nil {
		return j, fmt.Errorf("provision worker suite: %w", err)
	}
	return j, nil
}

func (p *Platform) provision(ctx context.Context, r platform.Run, current *workerRun) error {
	s := p.settings
	binary := filepath.Join(r.Directory, "cloudflared")
	install, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err := p.installTunnel(install, binary)
	cancel()
	if err != nil {
		return fmt.Errorf("install the run's Dex tunnel executable: %w", err)
	}
	hostCloud := r.Suite.PlatformCloud()
	host, err := current.stages.StartHost(ctx, r, s.Local, binary, current.release, current.inputs[hostCloud])
	current.host = host
	if err != nil {
		return err
	}
	if err := evidence.Publish(r.Directory, "onboarding.json", host.tenant, current.stages.Redactor); err != nil {
		return fmt.Errorf("publish onboarding evidence: %w", err)
	}
	workers, err := p.provisionWorkers(ctx, r, current)
	if err != nil {
		return err
	}
	manifest := host.Manifest
	manifest.Workers = workers
	current.manifest = &manifest
	return nil
}

func (p *Platform) provisionWorkers(ctx context.Context, r platform.Run, current *workerRun) ([]deployment.WorkerHosting, error) {
	workers := make([]deployment.WorkerHosting, len(r.Suite.Clouds))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(r.Suite.Bounds.Parallelism)
	for i, cloud := range r.Suite.Clouds {
		group.Go(func() error {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("%s worker deploy: %w", cloud, err)
			}
			worker, err := current.stages.ProvisionWorker(ctx, cloud, p.settings.Providers[cloud],
				current.inputs[cloud], current.host, current.release, *r.Suite.Bounds)
			if err != nil {
				return fmt.Errorf("%s worker deploy: %w", cloud, err)
			}
			workers[i] = worker
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, fmt.Errorf("provision worker clouds: %w", err)
	}
	return workers, nil
}

// Attach hands the acceptance harness the deployed host and all worker pools.
func (p *Platform) Attach(_ context.Context, j journal.Deployment) (deployment.Deployment, error) {
	if p.current == nil || p.current.manifest == nil || p.current.owner != j.Owner || j.Kind != journal.KindManagedCloudWorkers {
		return deployment.Deployment{}, fmt.Errorf("%w: the worker manifest is not ready for this run", ErrStage)
	}
	return *p.current.manifest, nil
}

// ScenarioRedactor scrubs the identifiers and credentials held by this run.
func (p *Platform) ScenarioRedactor(owner string) *evidence.Redactor {
	if p.current == nil || p.current.owner != owner {
		return nil
	}
	return p.current.stages.Redactor
}
