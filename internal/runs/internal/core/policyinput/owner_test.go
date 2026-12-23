package policyinput

import (
	"context"
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

var errOwner = errors.New("owner")

// moduleOwners answers a module's space and pool, or the errors set.
type moduleOwners struct{ space, pool error }

func (o moduleOwners) PolicySpace(_ context.Context, _ kernel.AccountID, id kernel.ULID) (accessapi.PolicySpace, error) {
	return accessapi.PolicySpace{ID: id, Slug: "team", Name: "Team"}, o.space
}

func (o moduleOwners) PoolMetadata(_ context.Context, _ kernel.AccountID, id kernel.ULID) (workersapi.PoolMetadata, error) {
	return workersapi.PoolMetadata{ID: id, Name: "private"}, o.pool
}

func TestUnitAParseRunIsJudgedByNoPolicy(t *testing.T) {
	module := &runsapi.Module{ID: kernel.NewULID()}
	if target, judged := Target(lifecycle.Run{Type: kernel.RunTypeParse, Module: module}); judged {
		t.Errorf("a PARSE run is judged on %+v, want by none", target)
	}
	if target, judged := Target(lifecycle.Run{Type: kernel.RunTypeTask, Module: module}); !judged || target != (policyapi.Target{Kind: policyapi.ModuleTarget, ID: module.ID}) {
		t.Errorf("a module's task is judged %t on %+v, want on the module", judged, target)
	}
}

func TestUnitAModulesFactsComeFromItsRun(t *testing.T) {
	pool := kernel.NewULID()
	run := lifecycle.Run{Account: kernel.NewAccountID(), WorkerPool: &pool, Module: &runsapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-vpc"}}
	for name, tt := range map[string]struct {
		owners moduleOwners
		want   error
		pooled bool
	}{
		"its space cannot be read": {owners: moduleOwners{space: errOwner}, want: errOwner},
		"its pool cannot be read":  {owners: moduleOwners{pool: errOwner}, want: errOwner},
		"its pool is gone":         {owners: moduleOwners{pool: workersapi.ErrNoPool}},
		"its owners answer":        {pooled: true},
	} {
		t.Run(name, func(t *testing.T) {
			var facts policyapi.RunInputFacts
			vendor, err := Metadata{SpaceFacts: tt.owners, Pools: tt.owners}.Owner(t.Context(), run, nil, &facts)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Owner = %v, want %v", err, tt.want)
			}
			if err != nil {
				return
			}
			if vendor != "terraform" || facts.Module == nil || (facts.Module.WorkerPool != nil) != tt.pooled {
				t.Errorf("Owner = %s, %+v; want a terraform module, pooled %t", vendor, facts.Module, tt.pooled)
			}
			// Null, not absent: the module tracks no commit and names no tool.
			if !facts.ModuleTrackedCommit.Known || facts.ModuleTrackedCommit.Value != nil || !facts.ModuleWorkflowTool.Known || facts.ModuleWorkflowTool.Value != nil {
				t.Errorf("the tracked commit is %+v and the tool %+v, want both null", facts.ModuleTrackedCommit, facts.ModuleWorkflowTool)
			}
		})
	}
}
