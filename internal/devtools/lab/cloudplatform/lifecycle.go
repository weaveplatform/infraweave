package cloudplatform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// Diagnostics publishes bounded, scrubbed excerpts of this run's Terraform logs.
func (p *Platform) Diagnostics(_ context.Context, r platform.Run) error {
	current := p.current
	if current == nil || current.owner != r.Owner {
		return nil
	}
	return publishWorkerDiagnostics(r, current.stages.Redactor)
}

func publishWorkerDiagnostics(r platform.Run, redactor *evidence.Redactor) error {
	var failure error
	for _, cloud := range r.Suite.Clouds {
		names := []Stage{Cluster, Deployment}
		if cloud == r.Suite.PlatformCloud() {
			names = append(names, Host)
		}
		for _, stage := range names {
			path := filepath.Join(r.Directory, "clouds", cloud, string(stage), terraform.LogFile)
			name := cloud + "-" + string(stage) + "-" + terraform.LogFile
			failure = errors.Join(failure, publishStageLog(r.Directory, path, name, redactor))
		}
	}
	return failure
}

func publishStageLog(directory, path, name string, redactor *evidence.Redactor) error {
	log, err := os.Open(path) //nolint:gosec // the named stage's own private log file
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the %s diagnostics: %w", name, err)
	}
	defer func() { _ = log.Close() }()
	const limit = 1 << 20
	info, err := log.Stat()
	if err != nil {
		return fmt.Errorf("read the %s diagnostics: %w", name, err)
	}
	if info.Size() > limit {
		return fmt.Errorf("%w: the %s diagnostics exceed one MiB", ErrStage, name)
	}
	raw, err := io.ReadAll(io.LimitReader(log, limit+1))
	if err != nil {
		return fmt.Errorf("read the %s diagnostics: %w", name, err)
	}
	if len(raw) > limit {
		return fmt.Errorf("%w: the %s diagnostics exceed one MiB", ErrStage, name)
	}
	return evidence.Publish(directory, name, redactor.Scrub(string(raw)), nil) //nolint:wrapcheck // Publish names the file
}

// Down removes this run through its private journal, including when invoked
// on a replacement runner with the recorded checkout.
func (p *Platform) Down(ctx context.Context, r platform.Run) (journal.Cleanup, error) {
	return p.DownWithLock(ctx, r, runstate.LockRef{})
}

// DownWithLock recovers and removes the worker run after releasing the
// specified Terraform lock from a stopped process.
func (p *Platform) DownWithLock(ctx context.Context, r platform.Run, lock runstate.LockRef) (journal.Cleanup, error) {
	receipt, err := journal.Read(r.Directory)
	if err != nil {
		return journal.Cleanup{}, fmt.Errorf("read the worker run receipt: %w", err)
	}
	if err := p.checkReceipt(r, receipt); err != nil {
		return journal.Cleanup{}, err
	}
	r.Revision, r.Owner = receipt.Revision, receipt.Owner
	if err := p.checkCheckout(ctx, r.Revision, r.Suite); err != nil {
		return journal.Cleanup{}, err
	}
	stages, host, err := p.resume(ctx, r, receipt.Terraform)
	if err != nil {
		return journal.Cleanup{}, err
	}
	if err := stages.State.ReleaseLock(ctx, r.Revision, lock); err != nil {
		return journal.Cleanup{}, fmt.Errorf("recover the worker state lock: %w", err)
	}
	cleanup := WorkerCleanup{Providers: make(map[string]ReadbackProvider, len(p.settings.Providers))}
	for name, provider := range p.settings.Providers {
		cleanup.Providers[name] = provider
	}
	cleanup.CollectCoverage = func(ctx context.Context, current *journal.Deployment) error {
		return stages.collectRuntimeCoverage(ctx, current, p.settings.Providers)
	}
	if host != nil {
		if _, err := tunnel.ReadURL(host.tunnel); err == nil {
			cleanup.Offboard = host.Offboard
		}
	}
	result, cloudErr := stages.Down(ctx, cleanup)
	localErr := p.closeLocal(ctx, r, host)
	var coverageErr error
	if result.Passed {
		// Down reports collection errors even after it has verified teardown.
		coverageErr, cloudErr = cloudErr, nil
	} else if cloudErr == nil {
		cloudErr = fmt.Errorf("%w: cloud readback did not verify cleanup", ErrStage)
	}
	joined := errors.Join(cloudErr, localErr)
	var diagnosticErr error
	if joined != nil || coverageErr != nil {
		diagnosticErr = publishWorkerDiagnostics(r, stages.Redactor)
	}
	if joined == nil {
		joined = clearLocalInputs(r.Directory)
	}
	result.Owner = r.Owner
	result.Passed = joined == nil
	result.PrivateInputsRemoved = joined == nil
	if joined != nil {
		result.Error = stages.Redactor.Scrub(joined.Error())
	}
	record := filepath.Join(r.Directory, journal.CleanupFile)
	if result.Passed && coverageErr == nil && len(result.Clouds) == 0 {
		// State has already been retired. Preserve the stage results recorded
		// before the workflow's final cleanup check.
		var previous journal.Cleanup
		if err := journal.ReadJSON(record, &previous); err == nil && previous.Owner == result.Owner && previous.Passed && previous.PrivateInputsRemoved {
			return previous, nil
		}
	}
	recordErr := journal.WriteJSON(record, result)
	if err := stages.Redactor.ScrubError(errors.Join(coverageErr, joined, diagnosticErr, recordErr)); err != nil {
		return result, fmt.Errorf("finish cloud cleanup: %w", err)
	}
	return result, nil
}

func (p *Platform) checkReceipt(r platform.Run, receipt *journal.Deployment) error {
	state := p.settings.State
	if receipt.Kind != journal.KindManagedCloudWorkers || receipt.Suite != r.Suite.Name ||
		receipt.Platform != string(r.Suite.Platform) || r.Owner != "" && receipt.Owner != r.Owner ||
		receipt.State == nil || receipt.State.Bucket != state.Bucket || receipt.State.Region != state.Region {
		return fmt.Errorf("%w: the worker receipt must match the suite, owner and state backend", ErrStage)
	}
	return nil
}

func (p *Platform) resume(ctx context.Context, r platform.Run, executable string) (WorkerStages, *WorkerHost, error) {
	if run := p.current; run != nil && run.owner == r.Owner {
		return run.stages, run.host, nil
	}
	stages, err := p.stages(ctx, r, executable)
	if err != nil {
		return stages, nil, err
	}
	j, _, err := stages.State.LoadJournal(ctx)
	if err != nil && !errors.Is(err, runstate.ErrMissing) {
		return stages, nil, fmt.Errorf("read the remote worker journal: %w", err)
	}
	if j != nil {
		if j.Revision != r.Revision {
			return stages, nil, fmt.Errorf("%w: the worker receipt and remote journal name different revisions", ErrStage)
		}
		if err := checkWorkerJournal(j, r.Suite, stages.State.Location()); err != nil {
			return stages, nil, err
		}
		stages.Redactor = j.Redactor()
	}
	return stages, nil, nil
}

func (p *Platform) closeLocal(ctx context.Context, r platform.Run, host *WorkerHost) error {
	if host != nil {
		return host.Close(ctx)
	}
	r.Directory = filepath.Join(r.Directory, "runner-services")
	if _, err := os.Lstat(filepath.Join(r.Directory, journal.File)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read the runner services receipt: %w", err)
	}
	// The in-process tunnel supervisor is gone. Its runner local services
	// still have a Terraform receipt when the job's disk is available.
	if _, err := p.settings.Local.Down(ctx, r); err != nil {
		return fmt.Errorf("remove runner services: %w", err)
	}
	return nil
}

func clearLocalInputs(directory string) error {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return fmt.Errorf("open the recorded worker run directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	var failures []error
	for _, name := range []string{"keys", "clouds", "runner-services"} {
		if err := root.RemoveAll(name); err != nil {
			failures = append(failures, fmt.Errorf("remove the run's private %s directory: %w", name, err))
		}
	}
	if err := root.Remove("cloudflared"); err != nil && !errors.Is(err, os.ErrNotExist) {
		failures = append(failures, fmt.Errorf("remove the run's tunnel executable: %w", err))
	}
	return errors.Join(failures...)
}

// RecoverReceipt restores the local receipt from an active remote journal on
// a replacement runner. The directory may already carry this run's receipt.
func (p *Platform) RecoverReceipt(ctx context.Context, owner, directory string) error {
	if existing, err := journal.Read(directory); err == nil {
		if existing.Owner == owner && existing.Kind == journal.KindManagedCloudWorkers {
			return nil
		}
		return fmt.Errorf("%w: the directory belongs to another run", ErrStage)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the existing recovery receipt: %w", err)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create the recovery directory: %w", err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read the recovery directory: %w", err)
	}
	if len(entries) != 0 {
		return fmt.Errorf("%w: recovery needs a new or empty directory", ErrStage)
	}
	stages, err := p.stages(ctx, platform.Run{Owner: owner, Directory: directory}, "")
	if err != nil {
		return err
	}
	remote, _, err := stages.State.LoadJournal(ctx)
	if err != nil {
		return fmt.Errorf("find the remote worker journal: %w", err)
	}
	catalog, err := suite.Load()
	if err != nil {
		return fmt.Errorf("load the worker suites: %w", err)
	}
	selected, err := catalog.Suite(remote.Suite)
	if err != nil {
		return fmt.Errorf("%w: the checkout must contain the recorded worker suite", ErrStage)
	}
	location := stages.State.Location()
	if err := checkWorkerJournal(remote, selected, location); err != nil {
		return err
	}
	receipt := &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: owner,
		Suite: remote.Suite, Revision: remote.Revision, Terraform: remote.Terraform,
		Platform: string(selected.Platform), State: &location,
	}
	if err := journal.Claim(directory, *receipt); err != nil {
		return fmt.Errorf("write the recovered worker run receipt: %w", err)
	}
	return nil
}

func checkWorkerJournal(j *journal.Deployment, selected suite.Suite, location journal.StateLocation) error {
	if j.State != nil && *j.State != location {
		return fmt.Errorf("%w: the state backend differs from the worker journal", ErrStage)
	}
	if j.Kind != journal.KindManagedCloudWorkers || j.Suite != selected.Name || selected.Bounds == nil ||
		j.Platform != selected.PlatformCloud() || j.DefinitionSHA256 != selected.Digest || len(j.Clouds) != len(selected.Clouds) {
		return fmt.Errorf("%w: the remote journal must match the recorded worker suite and its clouds", ErrStage)
	}
	for _, cloud := range selected.Clouds {
		if j.Clouds[cloud] == nil {
			return fmt.Errorf("%w: the remote worker journal is missing %s", ErrStage, cloud)
		}
	}
	return nil
}
