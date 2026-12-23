package policytrigger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// releaseTriggeredBy names the release of the module, by its slug, that a
// policy started a run for.
//
// ref: decision 0009 § "Evaluation points"; capture C55
func releaseTriggeredBy(module string, version kernel.ULID) string {
	return "policy/" + module + "/" + version.String()
}

// release evaluates the trigger policies of p's module on its released
// version, and starts a run on each stack they name, under the rules of a
// run's trigger. The release has no run to hold a target's failure, which
// is an internal error event of the module instead.
func (s *Service) release(ctx context.Context, job queue.Job, p lifecycle.PolicyTrigger, owners ownerSnapshot) error {
	if s.d.Evaluator == nil {
		return s.complete(ctx, job)
	}
	if s.modules == nil || s.d.Releases == nil || s.d.InternalErrors == nil {
		return fmt.Errorf("%w: module releases are not bound", kernel.ErrUnavailable)
	}
	account := kernel.AccountID{ULID: job.Account}
	r, err := s.modules.Release(ctx, account, p.Module, p.Version)
	if errors.Is(err, policyapi.ErrReleaseGone) {
		return s.complete(ctx, job)
	} else if err != nil {
		return fmt.Errorf("runs: read the released version: %w", err)
	}
	target := policyapi.Target{Kind: policyapi.ModuleTarget, ID: p.Module}
	result, err := s.decide(ctx, policyapi.EvaluationRequest{
		Account: account, Type: policyapi.Trigger, Target: target,
		BuildInput: func(ctx context.Context) (json.RawMessage, error) { return s.releaseInput(ctx, account, r, owners) },
	})
	if err != nil {
		return err
	}
	if !result.HasPolicies {
		return s.complete(ctx, job)
	}
	if err := s.fanOut(ctx, account, releaseTriggeredBy(r.Module.ID, p.Version), &result, owners); err != nil {
		return err
	}
	for _, receipt := range result.Receipts {
		// The evaluator records every other failure itself.
		if receipt.Failure == nil || receipt.Failure.Code != targetFailure {
			continue
		}
		if err := s.d.InternalErrors.Record(ctx, account, policyapi.InternalError{
			Evaluation: receipt.ID, Type: policyapi.Trigger, Target: target, Failure: *receipt.Failure,
		}); err != nil {
			return fmt.Errorf("runs: record a release's trigger failure: %w", err)
		}
	}
	return s.complete(ctx, job)
}

// releaseInput is the input of r's trigger policies: its stacks are the
// consumers of the version it follows that the account still has.
func (s *Service) releaseInput(ctx context.Context, account kernel.AccountID, r policyapi.ModuleRelease, owners ownerSnapshot) (json.RawMessage, error) {
	ids := make([]kernel.ULID, 0, len(r.Consumers))
	for _, id := range r.Consumers {
		if _, found := owners.Settings[id]; found {
			ids = append(ids, id)
		}
	}
	stacks, _, err := s.stackFacts(ctx, account, ids)
	if err != nil {
		return nil, err
	}
	return s.d.Releases.BuildModuleTriggerInput(ctx, policyapi.ModuleTriggerFacts{ //nolint:wrapcheck // the contract owner validates its projection
		Account: account, Module: r.Module, Version: r.Version, Stacks: stacks,
	})
}
