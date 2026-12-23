package policyinput

import (
	"context"
	"errors"
	"slices"

	"github.com/weaveplatform/infraweave/internal/iac"
	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Target is what the policies that judge run attach to: the module or the
// stack it belongs to. It is false for a PARSE run, which reads a module
// version's metadata, runs none of its configuration and is no test of it,
// so no policy judges it.
//
// ref: decision 0009 § "Evaluation points"
func Target(run lifecycle.Run) (policyapi.Target, bool) {
	if run.Type == kernel.RunTypeParse {
		return policyapi.Target{}, false
	}
	if run.Module != nil {
		return policyapi.Target{Kind: policyapi.ModuleTarget, ID: run.Module.ID}, true
	}
	return policyapi.Target{Kind: policyapi.StackTarget, ID: run.Stack}, true
}

// Owner sets what run belongs to on facts, its stack as snapshots holds it
// or its module as the run carries it, and answers its vendor.
func (m Metadata) Owner(ctx context.Context, run lifecycle.Run, snapshots stacksapi.PolicySnapshots, facts *policyapi.RunInputFacts) (string, error) {
	if run.Module != nil {
		return string(iac.Terraform), m.module(ctx, run, facts)
	}
	snapshot, err := snapshots.PolicySnapshot(ctx, run.Account, run.Stack)
	if err != nil {
		return "", err //nolint:wrapcheck // the owner names the snapshot
	}
	facts.Stack, err = m.Stack(ctx, run, snapshot)
	return snapshot.Settings.Vendor, err
}

// module sets run's module on facts. The tracked commit is null when the
// module's repository did not answer it.
func (m Metadata) module(ctx context.Context, run lifecycle.Run, facts *policyapi.RunInputFacts) error {
	mod := run.Module
	space, err := m.SpaceFacts.PolicySpace(ctx, run.Account, mod.Space)
	if err != nil {
		return err //nolint:wrapcheck // the owner names the failing operation
	}
	pool, err := m.pool(ctx, run)
	if err != nil {
		return err
	}
	facts.Module = &policyapi.ModuleFacts{
		Administrative: mod.Administrative, Branch: mod.Branch, ID: mod.Slug, Labels: slices.Clone(mod.Labels), Name: mod.Name,
		Namespace: mod.Namespace, ProjectRoot: mod.ProjectRoot, Repository: mod.Repository, TerraformProvider: mod.TerraformProvider,
		Space:      policyapi.SpaceFacts{ID: space.Slug, Name: space.Name, Labels: known(space.Labels)},
		WorkerPool: pool.Value,
	}
	facts.ModuleTrackedCommit = policyapi.Fact[policyapi.CommitFacts]{Known: true}
	if mod.TrackedCommit.Hash != "" {
		facts.ModuleTrackedCommit = known(commit(stacksapi.Commit(mod.TrackedCommit)))
	}
	facts.ModuleWorkflowTool = policyapi.Fact[string]{Known: true}
	if mod.WorkflowTool != "" {
		facts.ModuleWorkflowTool = known(mod.WorkflowTool)
	}
	return nil
}

// pool is run's private worker pool, absent for a public one and for one
// that is gone.
func (m Metadata) pool(ctx context.Context, run lifecycle.Run) (policyapi.Fact[policyapi.WorkerPoolFacts], error) {
	if run.WorkerPool == nil {
		return policyapi.Fact[policyapi.WorkerPoolFacts]{}, nil
	}
	pool, err := m.Pools.PoolMetadata(ctx, run.Account, *run.WorkerPool)
	if errors.Is(err, workersapi.ErrNoPool) {
		return policyapi.Fact[policyapi.WorkerPoolFacts]{}, nil
	}
	if err != nil {
		return policyapi.Fact[policyapi.WorkerPoolFacts]{}, err //nolint:wrapcheck // the owner names the failing operation
	}
	return known(policyapi.WorkerPoolFacts{ID: known(pool.ID.String()), Name: known(pool.Name), Labels: known(pool.Labels), Public: pool.Public}), nil
}
