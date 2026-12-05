package cloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"golang.org/x/sync/errgroup"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// WorkerCleanup supplies cloud access, coverage retention and offboarding
// for Terraform and Kubernetes teardown.
type WorkerCleanup struct {
	Providers       map[string]ReadbackProvider
	CollectCoverage func(context.Context, *journal.Deployment) error
	Offboard        func(context.Context, string, *journal.Cloud) error
}

type cloudTeardown struct {
	Stages map[Stage]terraform.Destroyed `json:"stages"`
}

// Down destroys worker roots before their dependencies, then verifies provider
// readback and retires the run state. Provisioning processes must have exited
// before Down is called. A coverage collection failure still runs cleanup.
func (w WorkerStages) Down(ctx context.Context, cleanup WorkerCleanup) (journal.Cleanup, error) {
	j, _, err := w.State.LoadJournal(ctx)
	if err != nil && !errors.Is(err, runstate.ErrMissing) {
		return journal.Cleanup{}, fmt.Errorf("read the worker journal: %w", err)
	}
	if j == nil || j.TeardownVerified {
		result := journal.Cleanup{}
		if j != nil {
			result.Owner = j.Owner
		}
		err := w.Retire(ctx, cleanup.Providers)
		result.Passed = err == nil
		return result, err
	}
	return w.downWorkers(ctx, j, cleanup)
}

func (w WorkerStages) downWorkers(ctx context.Context, j *journal.Deployment, cleanup WorkerCleanup) (journal.Cleanup, error) {
	result := journal.Cleanup{Owner: j.Owner, Clouds: make(map[string]json.RawMessage, len(j.Clouds))}
	if j.Revision == "" || w.Revision != j.Revision || j.Parallelism < 1 || j.Clouds[j.Platform] == nil {
		return result, fmt.Errorf("%w: teardown requires the recorded checkout, hosting cloud and parallelism", ErrStage)
	}
	var coverageErr error
	host := j.Clouds[j.Platform]
	if cleanup.CollectCoverage != nil && host.Stages[string(Host)] == "applied" && !host.Offboarded {
		if err := cleanup.CollectCoverage(ctx, j); err != nil {
			coverageErr = fmt.Errorf("collect cloud coverage: %w", err)
		}
	}
	clouds, err := w.downClouds(ctx, j, cleanup)
	if err == nil {
		err = w.downHost(ctx, j, cleanup, clouds[j.Platform])
	}
	for name, report := range clouds {
		raw, encodeErr := json.Marshal(report)
		if encodeErr != nil {
			err = errors.Join(err, fmt.Errorf("encode %s teardown: %w", name, encodeErr))
			continue
		}
		result.Clouds[name] = raw
	}
	if err == nil {
		err = w.Retire(ctx, cleanup.Providers)
	}
	result.Passed = err == nil
	redactor := w.Redactor
	if redactor == nil {
		redactor = j.Redactor()
	}
	if err != nil {
		result.Error = redactor.Scrub(err.Error())
	}
	if failure := redactor.ScrubError(errors.Join(coverageErr, err)); failure != nil {
		return result, fmt.Errorf("worker cleanup: %w", failure)
	}
	return result, nil
}

func (w WorkerStages) downClouds(ctx context.Context, j *journal.Deployment, cleanup WorkerCleanup) (map[string]cloudTeardown, error) {
	names := slices.Sorted(maps.Keys(j.Clouds))
	out := make([]cloudTeardown, len(names))
	failures := make([]error, len(names))
	var group errgroup.Group
	group.SetLimit(j.Parallelism)
	removeSetup := func(ctx context.Context, cloud string, _ *journal.Cloud) error {
		provider, ok := cleanup.Providers[cloud].(ClusterAccess)
		if !ok {
			return fmt.Errorf("%w: %s does not provide Kubernetes access", ErrStage, cloud)
		}
		return w.RemoveSetup(ctx, cloud, provider)
	}
	for i, name := range names {
		group.Go(func() error {
			if err := teardownIdentity(ctx, j, cleanup, name); err != nil {
				failures[i] = err
				return nil
			}
			out[i], failures[i] = downCloud(ctx, name, j.Clouds[name], w.Destroy, removeSetup)
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, fmt.Errorf("worker teardown: %w", err)
	}
	clouds := make(map[string]cloudTeardown, len(names))
	for i, name := range names {
		clouds[name] = out[i]
	}
	return clouds, errors.Join(failures...)
}

func teardownIdentity(ctx context.Context, j *journal.Deployment, cleanup WorkerCleanup, name string) error {
	provider := cleanup.Providers[name]
	if provider == nil || j.Clouds[name] == nil {
		return fmt.Errorf("%w: teardown needs a provider for %s", ErrStage, name)
	}
	if err := provider.CheckIdentity(ctx, j.Clouds[name].Identifiers); err != nil {
		return fmt.Errorf("%s teardown credentials: %w", name, err)
	}
	return nil
}

func downCloud(ctx context.Context, name string, cloud *journal.Cloud,
	destroy func(context.Context, string, Stage) (terraform.Destroyed, error),
	removeSetup func(context.Context, string, *journal.Cloud) error,
) (cloudTeardown, error) {
	result := cloudTeardown{Stages: make(map[Stage]terraform.Destroyed, 3)}
	pool, err := destroy(ctx, name, Deployment)
	result.Stages[Deployment] = pool
	if err != nil {
		return result, fmt.Errorf("%s deployment teardown: %w", name, err)
	}
	if len(cloud.Setup) != 0 && cloud.Stages[string(Cluster)] != "destroyed" {
		if removeSetup == nil {
			return result, fmt.Errorf("%w: %s has Kubernetes setup to remove", ErrStage, name)
		}
		if err := removeSetup(ctx, name, cloud); err != nil {
			return result, fmt.Errorf("%s setup teardown: %w", name, err)
		}
	}
	cluster, err := destroy(ctx, name, Cluster)
	result.Stages[Cluster] = cluster
	if err != nil {
		return result, fmt.Errorf("%s cluster teardown: %w", name, err)
	}
	return result, nil
}

func (w WorkerStages) downHost(ctx context.Context, j *journal.Deployment, cleanup WorkerCleanup, result cloudTeardown) error {
	host := j.Clouds[j.Platform]
	if len(host.Onboarding) != 0 && host.Stages[string(Host)] != "destroyed" && !host.Offboarded {
		var err error
		if cleanup.Offboard != nil {
			err = cleanup.Offboard(ctx, j.Platform, host)
		} else {
			err = w.recoverOffboard(ctx, j, host)
		}
		if err != nil {
			return fmt.Errorf("%s offboarding: %w", j.Platform, err)
		}
		// A partial Terraform destroy can remove the public API. Record tenant
		// readback while the endpoint is still available.
		if err := w.State.UpdateCloud(ctx, j.Platform, func(entry *journal.Cloud) error {
			if entry.Stages[string(Host)] != host.Stages[string(Host)] || !bytes.Equal(entry.Onboarding, host.Onboarding) {
				return fmt.Errorf("%w: host changed during offboarding", runstate.ErrChanged)
			}
			entry.Offboarded = true
			return nil
		}); err != nil {
			return fmt.Errorf("%s checkpoint offboarding: %w", j.Platform, err)
		}
	}
	stage, err := w.Destroy(ctx, j.Platform, Host)
	result.Stages[Host] = stage
	if err != nil {
		return fmt.Errorf("%s host teardown: %w", j.Platform, err)
	}
	return nil
}
