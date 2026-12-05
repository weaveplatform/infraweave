package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/google"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

type fixtureProvider interface {
	cloudplatform.ReadbackProvider
	cloudplatform.Provider
	ValidFixtureCredential(ref string) bool
}

func (t tools) fixtureProviders() map[string]fixtureProvider {
	return map[string]fixtureProvider{
		"aws":    aws.Provider{Runner: t.commands},
		"azure":  azure.Provider{Runner: t.commands, FixtureResourceGroup: true},
		"google": google.Provider{Runner: t.commands},
	}
}

func fixtureBackend(c *Config) runstate.Settings {
	return runstate.Settings{Bucket: c.Run.StateBucket, Region: c.Run.StateRegion, Profile: c.Run.StateProfile}
}

func (t tools) fixtureStages(c *Config, state runstate.Run, root, dir, revision string, progress *evidence.Progress) cloudplatform.FixtureStages {
	executable := c.Run.Terraform
	if executable == "" {
		executable = "terraform"
	}
	providers := make(map[string]cloudplatform.ReadbackProvider)
	for name, provider := range t.fixtureProviders() {
		providers[name] = provider
	}
	return cloudplatform.FixtureStages{
		State: state, Repository: root, Directory: dir, Revision: revision, Terraform: executable, Git: t.git,
		Runner: t.commands, Progress: progress, Providers: providers,
	}
}

func (t tools) runFixture(cmd *cobra.Command, c *Config, selected suite.Suite) error {
	name := selected.Name
	cloud, input, err := fixtureSelection(c)
	if err != nil {
		return err
	}
	checks, ok := selected.Checks[cloud]
	if !ok {
		return fmt.Errorf("%w: %s has no checks for %s", ErrRun, name, cloud)
	}
	provider := t.fixtureProviders()[cloud]
	if provider == nil {
		return fmt.Errorf("%w: no fixture provider registered for %s", ErrRun, cloud)
	}
	in, err := cloudplatform.ReadFixtureInputs(input, cloud, provider.Identifiers(), checks.Identities, provider.ValidFixtureCredential)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), time.Hour)
	defer cancel()
	revision, err := t.fixtureRevision(ctx, root)
	if err != nil {
		return err
	}
	owner := c.Run.Owner
	if owner == "" {
		owner = journal.NewOwner()
	}
	settings := fixtureBackend(c)
	store, err := runstate.Open(ctx, settings)
	if err != nil {
		return fmt.Errorf("open fixture state: %w", err)
	}
	state, err := store.Run(owner)
	if err != nil {
		return fmt.Errorf("select fixture state: %w", err)
	}
	dir, err := cloudRunDirectory(root, c.Run.Directory, name, owner)
	if err != nil {
		return err
	}
	progress := evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{})
	stages := t.fixtureStages(c, state, root, dir, revision, progress)
	stages.FailAfterApply = slices.Contains(t.environ(), "INFRAWEAVE_LAB_FAIL_FIXTURE_AFTER_APPLY=true")
	version, err := terraform.Version(ctx, t.commands, stages.Terraform)
	if err != nil {
		return fmt.Errorf("check Terraform: %w", err)
	}
	if version != deps.Terraform.Version {
		return fmt.Errorf("%w: want Terraform %s, found %s", ErrRun, deps.Terraform.Version, version)
	}
	j, err := stages.Begin(ctx, owner, name, cloud, in.Identifiers, 10*time.Minute)
	if err != nil {
		return fmt.Errorf("begin cloud fixture: %w", err)
	}
	j.State = &journal.StateLocation{Bucket: settings.Bucket, Region: settings.Region}
	result := journal.Result{Suite: name, Revision: revision, Cloud: cloud, TerraformVersion: version}
	err = journal.Write(dir, &j)
	if err == nil {
		err = t.runFixtureChecks(ctx, c, stages, j, checks, in)
	}
	cleanup, downErr := finishFixture(context.WithoutCancel(ctx), stages, &j)
	result.Passed = err == nil && downErr == nil
	if err != nil {
		result.Error = j.Redactor().Scrub(err.Error())
	}
	if downErr != nil {
		result.CleanupError = cleanup.Error
	}
	return errors.Join(j.Redactor().ScrubError(errors.Join(err, downErr)),
		evidence.Publish(dir, journal.ResultFile, result, j.Redactor()), printJSON(cmd, result))
}

func (t tools) runFixtureChecks(ctx context.Context, c *Config, stages cloudplatform.FixtureStages, j journal.Deployment,
	checks suite.CloudChecks, in cloudplatform.FixtureInputs,
) error {
	fixture, err := stages.Apply(ctx, in.Variables, 15*time.Minute)
	if err != nil {
		return fmt.Errorf("apply cloud fixture: %w", err)
	}
	r := j.Redactor()
	for _, value := range fixture {
		r.Secret(value, "[fixture output]")
	}
	l := scenario.Lab{Commands: t.commands, Go: t.goTool, Progress: stages.Progress}
	o := scenario.Options{Root: stages.Repository, Directory: stages.Directory, FIPS: c.FIPS, Environ: t.environ(), Redactor: r}
	return l.RunCloudChecks(ctx, o, j.Platform, checks, in.Identities, fixture) //nolint:wrapcheck // the scenario runner identifies the test and identity
}

func fixtureSelection(c *Config) (string, string, error) {
	if len(c.Run.CloudInputs) != 1 {
		return "", "", fmt.Errorf("%w: supply one --cloud-inputs cloud=/absolute/path.json for this run", ErrRun)
	}
	cloud, input, ok := strings.Cut(c.Run.CloudInputs[0], "=")
	if !ok || input == "" || c.Run.Cloud != "" && c.Run.Cloud != cloud {
		return "", "", fmt.Errorf("%w: --cloud must match the cloud input file's selector", ErrRun)
	}
	if c.Run.Platform != "" || c.Run.Provider != "" || c.Run.Plan != "" || len(c.Run.Packages) > 0 ||
		c.Run.Tags != "" || len(c.Run.Features) > 0 || c.Run.RecordFeatures {
		return "", "", fmt.Errorf("%w: the cloud fixture suite runs its own package checks", ErrRun)
	}
	return cloud, input, nil
}

func (t tools) fixtureRevision(ctx context.Context, root string) (string, error) {
	var out bytes.Buffer
	if err := command.Run(ctx, t.commands, command.Spec{
		Path: t.git, Dir: root, Args: []string{"rev-parse", "HEAD"}, Stdout: &out, Bound: time.Minute,
	}); err != nil {
		return "", fmt.Errorf("read fixture checkout revision: %w", err)
	}
	return strings.TrimSpace(out.String()), nil
}

func finishFixture(ctx context.Context, stages cloudplatform.FixtureStages, j *journal.Deployment) (journal.Cleanup, error) {
	err := stages.Down(ctx)
	if err == nil {
		err = removeFixtureFiles(stages.Directory, j)
	}
	result := journal.Cleanup{Owner: j.Owner, Passed: err == nil, PrivateInputsRemoved: err == nil}
	if err != nil {
		result.Error = j.Redactor().Scrub(err.Error())
	}
	if publishErr := evidence.Publish(stages.Directory, journal.CleanupFile, result, j.Redactor()); publishErr != nil {
		return result, errors.Join(err, publishErr)
	}
	return result, err
}

func removeFixtureFiles(directory string, j *journal.Deployment) error {
	catalog, err := suite.Load()
	if err != nil {
		return fmt.Errorf("load cloud fixture suites: %w", err)
	}
	s, err := catalog.Suite(j.Suite)
	if _, ok := s.Checks[j.Platform]; err != nil || s.Kind != suite.KindCloudChecks || !ok {
		return fmt.Errorf("%w: the recovery receipt must name a cloud fixture suite and one of its clouds", ErrDeployment)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return fmt.Errorf("open the fixture directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.RemoveAll(filepath.Join("clouds", j.Platform, j.Suite)); err != nil {
		return fmt.Errorf("remove private fixture files: %w", err)
	}
	return nil
}

// downFixture dispatches a fixture receipt locally, or uses the owner's remote
// journal to recover it on a replacement runner.
func (t tools) downFixture(cmd *cobra.Command, unlock runstate.LockRef) (bool, error) {
	c, err := load(cmd)
	if err != nil {
		return false, err
	}
	if c.Run.Directory == "" {
		return false, nil
	}
	dir, err := filepath.Abs(c.Run.Directory)
	if err != nil {
		return false, fmt.Errorf("resolve the recovery directory: %w", err)
	}
	j, readErr := journal.Read(dir)
	recovering := errors.Is(readErr, os.ErrNotExist) && c.Run.Owner != ""
	if !recovering && (readErr != nil || j.Kind != journal.KindCloudFixture) {
		return false, nil
	}
	settings := fixtureBackend(c)
	ctx := cmd.Context()
	store, err := runstate.Open(ctx, settings)
	if err != nil {
		return true, fmt.Errorf("open remote recovery state: %w", err)
	}
	owner := c.Run.Owner
	if !recovering {
		if owner != "" && owner != j.Owner {
			return true, fmt.Errorf("%w: the directory belongs to another run", ErrDeployment)
		}
		owner = j.Owner
	}
	state, err := store.Run(owner)
	if err != nil {
		return true, fmt.Errorf("select remote recovery state: %w", err)
	}
	if recovering {
		j, _, err = state.LoadJournal(ctx)
		if err != nil {
			return true, fmt.Errorf("load the remote recovery journal: %w", err)
		}
		if j.Kind != journal.KindCloudFixture {
			return false, nil
		}
		j.State = &journal.StateLocation{Bucket: settings.Bucket, Region: settings.Region}
		if _, err := runDirectory("", dir, j.Suite); err != nil {
			return true, err
		}
		if err := journal.Write(dir, j); err != nil {
			return true, fmt.Errorf("write the recovered fixture receipt: %w", err)
		}
	}
	if j.State == nil || j.State.Bucket != settings.Bucket || j.State.Region != settings.Region {
		return true, fmt.Errorf("%w: the state backend differs from the fixture receipt", ErrDeployment)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return true, err
	}
	progress := evidence.NewProgress(cmd.ErrOrStderr(), j.Redactor())
	stages := t.fixtureStages(c, state, root, dir, j.Revision, progress)
	stages.Unlock = unlock
	result, err := finishFixture(ctx, stages, j)
	return true, errors.Join(j.Redactor().ScrubError(err), printJSON(cmd, result))
}
