package cloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// Stage names one Terraform root in the worker lifecycle.
type Stage string

const (
	// Host serves the deployed platform for all worker pools in the run.
	Host Stage = "platform"
	// Cluster provisions or reads the worker cluster in one cloud.
	Cluster Stage = "cluster"
	// Deployment installs the worker pools against that cluster.
	Deployment Stage = "deployment"
)

// ErrStage is returned for an invalid worker stage or checkout.
var ErrStage = errors.New("invalid managed-worker stage")

var commit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// WorkerStages applies and destroys the Terraform stages in a worker run.
// Repository and Revision identify the checked-out roots for this attempt.
type WorkerStages struct {
	State                           runstate.Run
	Repository, Directory, Revision string
	Terraform                       string
	Runner                          command.Runner
	Progress                        *evidence.Progress
	Redactor                        *evidence.Redactor
	RuntimeCoverage                 bool
}

// Begin checkpoints all selected roots and their expected cluster identities
// before provisioning. Inputs come from successful cloud preflight.
func (w WorkerStages) Begin(ctx context.Context, owner string, s suite.Suite, inputs map[string]Inputs) error {
	value, err := w.newJournal(owner, s, inputs)
	if err != nil {
		return err
	}
	location := w.State.Location()
	value.State = &location
	if _, err := w.State.PutJournal(ctx, value, ""); err != nil {
		return fmt.Errorf("create the worker journal: %w", err)
	}
	return nil
}

func (w WorkerStages) newJournal(owner string, s suite.Suite, inputs map[string]Inputs) (*journal.Deployment, error) {
	host := s.PlatformCloud()
	if !commit.MatchString(w.Revision) || s.Bounds == nil || !slices.Contains(s.Clouds, host) || len(inputs) != len(s.Clouds) {
		return nil, fmt.Errorf("%w: a run needs a checkout and preflight inputs for every selected cloud", ErrStage)
	}
	value := &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: owner, Suite: s.Name, Platform: host,
		Revision: w.Revision, Terraform: w.Terraform, DefinitionSHA256: s.Digest,
		Parallelism: s.Bounds.Parallelism, CleanupSeconds: s.Bounds.CleanupSeconds,
		RuntimeCoverage: w.RuntimeCoverage,
		ExpiresAt:       time.Now().UTC().Truncate(time.Second).Add(time.Duration(s.Bounds.TTLMinutes) * time.Minute),
		Clouds:          make(map[string]*journal.Cloud, len(s.Clouds)),
	}
	for _, cloud := range s.Clouds {
		in, ok := inputs[cloud]
		if !ok {
			return nil, fmt.Errorf("%w: missing preflight inputs for %s", ErrStage, cloud)
		}
		entry, err := cloudJournal(cloud, host, in)
		if err != nil {
			return nil, err
		}
		value.Clouds[cloud] = entry
	}
	return value, nil
}

func cloudJournal(cloud, host string, in Inputs) (*journal.Cloud, error) {
	cluster := clusterRecord{Name: in.ClusterRequest.Name, Owned: in.ClusterRequest.Mode == "create"}
	if in.ClusterRequest.ExistingID != nil {
		cluster.ID = *in.ClusterRequest.ExistingID
	}
	raw, err := json.Marshal(cluster)
	if err != nil {
		return nil, fmt.Errorf("encode %s cluster identity: %w", cloud, err)
	}
	entry := &journal.Cloud{
		Root:        filepath.ToSlash(filepath.Join(suite.TerraformRoots, "cloud", "workers", cloud)),
		Stages:      map[string]string{string(Cluster): "pending", string(Deployment): "pending"},
		Identifiers: maps.Clone(in.Identifiers), Cluster: raw,
	}
	if cloud == host {
		entry.Stages[string(Host)] = "pending"
	}
	return entry, nil
}

// Apply runs the root using the durable journal's ownership and cloud
// identifiers and records validated output for later cleanup.
func (w WorkerStages) Apply(ctx context.Context, cloud string, name Stage, inputs Variables, bound time.Duration) (json.RawMessage, error) {
	j, root, stage, err := w.stage(ctx, cloud, name)
	if err != nil {
		return nil, err
	}
	values, err := stageVariables(j, cloud, name, inputs)
	if err != nil {
		return nil, err
	}
	output := stageOutput(name)
	raw, err := root.Up(ctx, stage, terraform.Up{Variables: values, Bound: bound, Output: output})
	if err != nil {
		return nil, fmt.Errorf("apply worker stage: %w", err)
	}
	if err := w.recordOutput(ctx, stage, j, cloud, name, raw, inputs["oidc_issuer"]); err != nil {
		return nil, err
	}
	return raw, nil
}

// ProvisionWorker creates a cluster, prepares its Kubernetes resources, and
// installs its worker pools with the run's onboarded host and release.
func (w WorkerStages) ProvisionWorker(
	ctx context.Context, cloud string, provider ClusterAccess, in Inputs, host *WorkerHost, release Release, bounds suite.Bounds,
) (deployment.WorkerHosting, error) {
	j, _, err := w.State.LoadJournal(ctx)
	if err != nil {
		return deployment.WorkerHosting{}, fmt.Errorf("read the worker stage's journal: %w", err)
	}
	if host == nil || host.Manifest.Platform == nil || host.owner != j.Owner || host.cloud != j.Platform ||
		release.moduleRevision != w.Revision {
		return deployment.WorkerHosting{}, fmt.Errorf("%w: worker deployment requires the run's onboarded host and release", ErrStage)
	}
	values, err := release.workerInputs(in.Deployment, host.config.Platform.PublicURL, host.tenant.AccountID, host.tenant.RunSpaceID)
	if err != nil {
		return deployment.WorkerHosting{}, err
	}
	provision := time.Duration(bounds.ProvisionSeconds) * time.Second
	cluster, err := w.Apply(ctx, cloud, Cluster, in.Cluster, provision)
	if err != nil {
		return deployment.WorkerHosting{}, err
	}
	controllerFile := host.Manifest.Platform.KeyFiles[onboard.WorkerPoolController]
	kubeconfig, err := w.Setup(ctx, cloud, provider, in, controllerFile, time.Duration(bounds.ReadinessSeconds)*time.Second)
	if err != nil {
		return deployment.WorkerHosting{}, err
	}
	values["cluster_stage"] = cluster
	raw, err := w.Apply(ctx, cloud, Deployment, values, provision)
	if err != nil {
		return deployment.WorkerHosting{}, err
	}
	return release.attachWorker(raw, values, kubeconfig)
}

// Destroy resumes teardown for one of the journaled Terraform stages.
func (w WorkerStages) Destroy(ctx context.Context, cloud string, name Stage) (terraform.Destroyed, error) {
	j, root, stage, err := w.stage(ctx, cloud, name)
	if err != nil {
		return terraform.Destroyed{}, err
	}
	if name == Host {
		stage.BeforeDestroy = func(ctx context.Context, resources []terraform.Resource) error {
			return w.State.UpdateCloud(ctx, cloud, func(entry *journal.Cloud) error {
				return checkpointReadbackResources(j, entry, resources)
			})
		}
	}
	result, err := root.Destroy(ctx, stage, time.Duration(j.CleanupSeconds)*time.Second)
	if err != nil {
		return result, fmt.Errorf("destroy worker stage: %w", err)
	}
	return result, nil
}

func (w WorkerStages) stage(ctx context.Context, cloud string, name Stage) (*journal.Deployment, runstate.Root, *terraform.Stage, error) {
	j, _, err := w.State.LoadJournal(ctx)
	if err != nil {
		return nil, runstate.Root{}, nil, fmt.Errorf("read the worker journal: %w", err)
	}
	if w.Revision == "" || w.Revision != j.Revision {
		return nil, runstate.Root{}, nil, fmt.Errorf("%w: checkout differs from the worker journal", ErrStage)
	}
	if entry := j.Clouds[cloud]; entry == nil || entry.Stages[string(name)] == "" || stageOutput(name) == "" {
		return nil, runstate.Root{}, nil, fmt.Errorf("%w: stage %s is missing from %s", ErrStage, name, cloud)
	}
	root, err := w.State.Root(cloud, string(name))
	if err != nil {
		return nil, runstate.Root{}, nil, fmt.Errorf("select the run state root: %w", err)
	}
	dir := filepath.Join(w.Directory, "clouds", cloud, string(name))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, runstate.Root{}, nil, fmt.Errorf("prepare private Terraform directory: %w", err)
	}
	redactor := w.Redactor
	if redactor == nil {
		redactor = j.Redactor()
	}
	return j, root, &terraform.Stage{
		Root: rootPath(w.Repository, cloud, name), Directory: dir,
		Terraform: w.Terraform, Runner: w.Runner, Where: cloud, Name: string(name), Progress: w.Progress, Redactor: redactor,
	}, nil
}

func rootPath(repo, cloud string, name Stage) string {
	root := filepath.Join(repo, suite.TerraformRoots, "cloud")
	if name == Host {
		return filepath.Join(root, cloud)
	}
	return filepath.Join(root, "workers", cloud, string(name))
}

func stageOutput(name Stage) string {
	switch name {
	case Host, Cluster:
		return string(name)
	case Deployment:
		return "hosting"
	default:
		return ""
	}
}

type cloudIdentity struct {
	Provider string            `json:"provider"`
	IDs      map[string]string `json:"identifiers"`
}

func stageVariables(j *journal.Deployment, cloud string, name Stage, inputs Variables) (map[string]any, error) {
	value := make(map[string]any, len(inputs)+2)
	for key, item := range inputs {
		if key == "ownership" || key == "cloud" {
			return nil, fmt.Errorf("%w: Terraform inputs contain a coordinator-owned key", ErrStage)
		}
		value[key] = item
	}
	value["ownership"] = j.Ownership()
	if name != Host {
		value["cloud"] = cloudIdentity{Provider: cloud, IDs: j.Clouds[cloud].Identifiers}
	}
	return value, nil
}
