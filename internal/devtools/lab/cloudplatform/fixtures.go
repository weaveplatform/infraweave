package cloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// FixtureStages uses one remote Terraform root and recovery journal for
// an object-store or KEK run in a single cloud.
type FixtureStages struct {
	State                                           runstate.Run
	Unlock                                          runstate.LockRef
	Repository, Directory, Revision, Terraform, Git string
	Suite, Cloud                                    string
	Runner                                          command.Runner
	Progress                                        *evidence.Progress
	Providers                                       map[string]ReadbackProvider
	FailAfterApply                                  bool
}

// ErrFixtureFailure indicates an intentional, post-provisioning cleanup exercise.
var ErrFixtureFailure = errors.New("intentional cloud fixture failure after provisioning")

// Begin writes the local receipt before creating the remote journal. The
// same runner can use its receipt if the remote write is interrupted.
func (f FixtureStages) Begin(ctx context.Context, owner string, ids map[string]string, cleanup time.Duration) (journal.Deployment, error) {
	name, cloud := f.Suite, f.Cloud
	rel, err := fixtureRoot(name, cloud)
	if err != nil {
		return journal.Deployment{}, err
	}
	if !commit.MatchString(f.Revision) || cleanup < time.Minute || cleanup > 90*time.Minute {
		return journal.Deployment{}, fmt.Errorf("%w: a fixture needs an exact checkout and a bounded cleanup", ErrStage)
	}
	if err := checkCheckout(ctx, f.Runner, f.Git, f.Repository, f.Revision, rel); err != nil {
		return journal.Deployment{}, err
	}
	if err := f.checkIdentity(ctx, cloud, ids); err != nil {
		return journal.Deployment{}, err
	}
	if err := f.State.CheckUnused(ctx); err != nil {
		return journal.Deployment{}, fmt.Errorf("check fixture state: %w", err)
	}
	location := f.State.Location()
	j := journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindCloudFixture, Owner: owner, Suite: name,
		Platform: cloud, Revision: f.Revision, Terraform: f.Terraform,
		State:          &location,
		CleanupSeconds: int(cleanup / time.Second), ExpiresAt: time.Now().UTC().Truncate(time.Second).Add(time.Hour),
		Clouds: map[string]*journal.Cloud{
			cloud: {Root: rel, Stages: map[string]string{name: "pending"}, Identifiers: maps.Clone(ids)},
		},
	}
	receipt := filepath.Join(f.Directory, journal.File)
	if _, err := os.Lstat(receipt); !errors.Is(err, os.ErrNotExist) {
		return journal.Deployment{}, fmt.Errorf("%w: the fixture run directory already has a deployment receipt", ErrStage)
	}
	if err := journal.Write(f.Directory, &j); err != nil {
		return journal.Deployment{}, fmt.Errorf("write the local fixture receipt: %w", err)
	}
	if _, err := f.State.PutJournal(ctx, &j, ""); err != nil {
		if errors.Is(err, runstate.ErrChanged) {
			err = errors.Join(err, os.Remove(receipt))
		}
		return journal.Deployment{}, fmt.Errorf("create fixture journal: %w", err)
	}
	return j, nil
}

// Apply saves the exact Terraform inputs before apply and returns the
// resource names the E2E tests consume.
func (f FixtureStages) Apply(ctx context.Context, values Variables, bound time.Duration) (map[string]string, error) {
	j, root, stage, err := f.stage(ctx)
	if err != nil {
		return nil, err
	}
	in := maps.Clone(values)
	if in == nil {
		in = make(Variables)
	}
	in["ownership"], err = json.Marshal(j.Ownership())
	if err != nil {
		return nil, fmt.Errorf("encode fixture ownership: %w", err)
	}
	in["cloud"], err = json.Marshal(map[string]any{"identifiers": j.Clouds[j.Platform].Identifiers})
	if err != nil {
		return nil, fmt.Errorf("encode fixture provider identifiers: %w", err)
	}
	out, err := root.Up(ctx, stage, terraform.Up{Variables: in, Bound: bound, Output: "test_environment"})
	if err != nil {
		return nil, fmt.Errorf("apply fixture: %w", err)
	}
	var env map[string]string
	if json.Unmarshal(out, &env) != nil || len(env) == 0 {
		return nil, fmt.Errorf("%w: fixture output must name its test environment", ErrStage)
	}
	if f.FailAfterApply {
		return nil, ErrFixtureFailure
	}
	return env, nil
}

// Down resumes an interrupted run from its durable inputs and state. It
// records the billable resources from state before destroying them, then
// publishes provider readback before retiring the recovery records.
func (f FixtureStages) Down(ctx context.Context) error {
	j, root, stage, err := f.stage(ctx)
	if errors.Is(err, runstate.ErrMissing) {
		return f.State.Retire(ctx, nil) //nolint:wrapcheck // the state error identifies the failed retirement
	}
	if err != nil {
		return err
	}
	if !j.TeardownVerified {
		if err := checkCheckout(ctx, f.Runner, f.Git, f.Repository, f.Revision, j.Clouds[j.Platform].Root); err != nil {
			return err
		}
		if err := f.checkIdentity(ctx, j.Platform, j.Clouds[j.Platform].Identifiers); err != nil {
			return err
		}
		if err := f.State.ReleaseLock(ctx, f.Revision, f.Unlock); err != nil {
			return fmt.Errorf("recover the fixture state lock: %w", err)
		}
		stage.BeforeDestroy = func(ctx context.Context, resources []terraform.Resource) error {
			return f.State.UpdateCloud(ctx, j.Platform, func(entry *journal.Cloud) error {
				return checkpointReadbackResources(j, entry, resources)
			})
		}
		if _, err := root.Destroy(ctx, stage, time.Duration(j.CleanupSeconds)*time.Second); err != nil {
			return fmt.Errorf("destroy fixture: %w", err)
		}
	}
	if err := f.State.Retire(ctx, func(ctx context.Context, current *journal.Deployment) error {
		report, err := readClouds(ctx, current, f.Providers)
		return errors.Join(err, evidence.Publish(f.Directory, "cloud-readback.json", report, current.Redactor()))
	}); err != nil {
		return fmt.Errorf("retire fixture: %w", err)
	}
	return nil
}

func (f FixtureStages) stage(ctx context.Context) (*journal.Deployment, runstate.Root, *terraform.Stage, error) {
	j, _, err := f.State.LoadJournal(ctx)
	if err != nil {
		return nil, runstate.Root{}, nil, fmt.Errorf("read fixture journal: %w", err)
	}
	rel, err := fixtureRoot(j.Suite, j.Platform)
	entry := j.Clouds[j.Platform]
	if err != nil || j.Kind != journal.KindCloudFixture || j.Revision != f.Revision || j.Suite != f.Suite || j.Platform != f.Cloud ||
		j.State != nil && *j.State != f.State.Location() ||
		len(j.Clouds) != 1 || entry == nil || len(entry.Stages) != 1 || entry.Stages[j.Suite] == "" ||
		entry.Root != rel || j.CleanupSeconds < 60 || j.CleanupSeconds > 5400 {
		return nil, runstate.Root{}, nil, fmt.Errorf("%w: the fixture journal does not match the checkout, root and state backend", ErrStage)
	}
	root, err := f.State.Root(j.Platform, j.Suite)
	if err != nil {
		return nil, runstate.Root{}, nil, fmt.Errorf("select fixture state root: %w", err)
	}
	dir := filepath.Join(f.Directory, "clouds", j.Platform, j.Suite)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, runstate.Root{}, nil, fmt.Errorf("prepare fixture Terraform directory: %w", err)
	}
	stage := &terraform.Stage{
		Root: filepath.Join(f.Repository, rel), Directory: dir, Terraform: f.Terraform,
		Runner: f.Runner, Where: j.Platform, Name: j.Suite, Progress: f.Progress, Redactor: j.Redactor(),
	}
	return j, root, stage, nil
}

func (f FixtureStages) checkIdentity(ctx context.Context, cloud string, ids map[string]string) error {
	provider := f.Providers[cloud]
	if provider == nil {
		return fmt.Errorf("%w: %s fixture provider is unavailable", ErrPreflight, cloud)
	}
	if err := provider.CheckIdentity(ctx, ids); err != nil {
		return fmt.Errorf("check fixture provider identity: %w", err)
	}
	return nil
}

func fixtureRoot(name, cloud string) (string, error) {
	if (name != "objectstore-cloud" && name != "kek-cloud") || !slices.Contains(suite.Clouds, cloud) {
		return "", fmt.Errorf("%w: a fixture needs the object-store or KEK suite and a known cloud", ErrStage)
	}
	root := "objectstore"
	if name == "kek-cloud" {
		root = "kek"
	}
	return filepath.Join(suite.TerraformRoots, "cloud", root, cloud, "run"), nil
}
