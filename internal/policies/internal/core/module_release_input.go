package core

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/internal/inputs"
)

// BuildModuleTriggerInput projects a module's release into the trigger
// input its trigger policies read.
func (*Service) BuildModuleTriggerInput(ctx context.Context, facts policyapi.ModuleTriggerFacts) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("build module trigger policy input: %w", err)
	}
	if facts.Account.IsZero() || facts.Module.ID == "" || facts.Version.ID == "" {
		return nil, policyapi.ErrInput
	}
	b := &inputBuilder{}
	stacks, err := b.triggerStacks(facts.Stacks)
	if err != nil {
		return nil, err
	}
	m := b.pushModule(facts.Module, "")
	document := inputs.TriggerInput{
		Stacks: inputs.Value(stacks),
		Module: inputs.Value(inputs.TriggerModule{
			Administrative: m.Administrative, Branch: m.Branch, ID: m.ID, Labels: m.Labels, Name: m.Name,
			Namespace: m.Namespace, ProjectRoot: m.ProjectRoot, Repository: m.Repository, Space: m.Space,
			TerraformProvider: m.TerraformProvider, WorkerPool: m.WorkerPool, Version: inputs.Value(b.version(facts.Version)),
		}),
	}
	if b.invalid {
		return nil, policyapi.ErrInput
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, policyapi.ErrInput
	}
	if err := inputs.Validate(string(policyapi.Trigger), raw); err != nil {
		return nil, policyapi.ErrInput
	}
	return raw, nil
}

func (b *inputBuilder) version(v policyapi.VersionFacts) inputs.Version {
	if v.CreatedAt.IsZero() {
		b.invalid = true
	}
	runs := make([]inputs.VersionTestRun, 0, len(v.TestRuns))
	for _, r := range v.TestRuns {
		if r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() {
			b.invalid = true
		}
		runs = append(runs, inputs.VersionTestRun{
			CreatedAt: inputs.Value(r.CreatedAt.UnixNano()), ID: inputs.Value(r.ID), State: inputs.Value(r.State),
			Title: inputs.Value(r.Title), UpdatedAt: inputs.Value(r.UpdatedAt.UnixNano()),
		})
	}
	return inputs.Version{
		Commit: inputs.Value(b.commit(v.Commit)), CreatedAt: inputs.Value(v.CreatedAt.UnixNano()), ID: inputs.Value(v.ID),
		Latest: inputs.Value(v.Latest), Number: inputs.Value(v.Number), State: inputs.Value(v.State), TestRuns: inputs.Value(runs),
	}
}

// Record appends e as an internal error event on its target module.
func (s *Service) Record(ctx context.Context, account kernel.AccountID, e policyapi.InternalError) error {
	if !tx.In(ctx) {
		return outbox.ErrNoTransaction
	}
	if e.Target.Kind != policyapi.ModuleTarget || s.modules == nil {
		return fmt.Errorf("%w: an internal error on %s", policyapi.ErrTarget, e.Target.Kind)
	}
	m, err := s.modules.TargetByID(ctx, account, e.Target.ID)
	if err != nil {
		return fmt.Errorf("policies: read the internal error's module: %w", err)
	}
	doc, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("policies: encode internal error: %w", err)
	}
	return s.evaluationEvent(ctx, policyapi.EvaluationRequest{Account: account}, m.Space,
		policyapi.InternalErrorKind, kernel.NewULID(), doc)
}
