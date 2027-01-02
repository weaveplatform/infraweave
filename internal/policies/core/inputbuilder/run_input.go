package inputbuilder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputs"
)

// BuildRunInput uses the same field models and validation as the published
// contract. It deliberately does not read a database or recover secret values.
func (Builder) BuildRunInput(ctx context.Context, facts policyapi.RunInputFacts) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("build policy input: %w", err)
	}
	if facts.Account.IsZero() || facts.At.IsZero() || facts.Stack.ID.IsZero() == (facts.Module == nil) {
		return nil, policyapi.ErrInput
	}
	b := &inputBuilder{}
	run := b.run(facts.Run)
	stack, module := b.owner(facts)
	var document any
	switch facts.Type {
	case policyapi.Approval:
		if facts.Plan != nil || facts.PreviousRun.Known || facts.PreviousRun.Value != nil || facts.Trigger != nil {
			return nil, policyapi.ErrInput
		}
		if facts.Module != nil {
			stack = inputs.Value(b.moduleStack(facts))
		}
		document = inputs.ApprovalInput{
			Run: inputs.Value(run), Stack: stack,
			Reviews: convertFact(b, facts.Reviews, b.reviews),
		}
	case policyapi.Plan:
		if facts.Reviews.Known || facts.Reviews.Value != nil || facts.Trigger != nil {
			return nil, policyapi.ErrInput
		}
		planRun := toPlanRun(run)
		context := inputs.PlanContext{
			Run: inputs.Value(planRun), Stack: stack, Module: module,
			Commit: run.Commit, Request: inputs.Value(inputs.PlanRequest{TimestampNS: inputs.Value(facts.At.UnixNano())}),
			PreviousRun: convertFact(b, facts.PreviousRun, func(previous policyapi.RunFacts) inputs.PlanRun { return toPlanRun(b.run(previous)) }),
		}
		plan := inputs.PlanInput{Infraweave: inputs.Value(context)}
		if err := applyPlan(&plan, facts.Plan); err != nil {
			return nil, err
		}
		document = plan
	case policyapi.Initialization:
		initialization, err := initializationDocument(facts, run)
		if err != nil {
			return nil, err
		}
		initialization.Stack, initialization.Module = stack, module
		document = initialization
	case policyapi.Trigger:
		if facts.Module != nil || facts.Plan != nil || facts.PreviousRun.Known || facts.PreviousRun.Value != nil || facts.Reviews.Known || facts.Reviews.Value != nil {
			return nil, policyapi.ErrInput
		}
		trigger, err := b.trigger(facts, run, b.stack(facts.Stack))
		if err != nil {
			return nil, err
		}
		document = trigger
	default:
		return nil, policyapi.ErrInput
	}
	if b.invalid {
		return nil, policyapi.ErrInput
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode policy input: %w", policyapi.ErrInput)
	}
	if err := inputs.Validate(string(facts.Type), raw); err != nil {
		return nil, policyapi.ErrInput
	}
	return raw, nil
}

// applyPlan adds the worker's plan and its custom inputs, when there is one.
func applyPlan(input *inputs.PlanInput, plan *policyapi.SanitizedPlan) error {
	if plan == nil {
		return nil
	}
	if inputs.ApplyPlan(input, plan.Vendor, bytes.NewReader(plan.Document)) != nil ||
		inputs.ApplyCustom(input, plan.Custom) != nil {
		return policyapi.ErrInput
	}
	return nil
}

func initializationDocument(facts policyapi.RunInputFacts, run inputs.ApprovalRun) (inputs.InitializationInput, error) {
	if facts.Plan != nil || facts.PreviousRun.Known || facts.PreviousRun.Value != nil || facts.Reviews.Known || facts.Reviews.Value != nil || facts.Trigger != nil {
		return inputs.InitializationInput{}, policyapi.ErrInput
	}
	return inputs.InitializationInput{
		Commit: run.Commit, Run: inputs.Value(toPlanRun(run)),
		Request: inputs.Value(inputs.InitializationRequest{TimestampNS: inputs.Value(facts.At.UnixNano())}),
	}, nil
}

// Builder builds the input each policy type evaluates from facts its caller
// read, each in the published contract's field models.
type Builder struct{}

// inputBuilder converts facts to contract fields; invalid is set once one is
// unavailable or out of range, which refuses the whole input.
type inputBuilder struct{ invalid bool }

// owner is what the run of facts belongs to: its stack or its module, the
// other absent.
func (b *inputBuilder) owner(facts policyapi.RunInputFacts) (inputs.Field[inputs.Stack], inputs.Field[inputs.Module]) {
	if facts.Module == nil {
		return inputs.Value(b.stack(facts.Stack)), inputs.Field[inputs.Module]{}
	}
	m := b.pushModule(*facts.Module, "")
	return inputs.Field[inputs.Stack]{}, inputs.Value(inputs.Module{
		Administrative: m.Administrative, Branch: m.Branch, ID: m.ID, Labels: m.Labels, Name: m.Name,
		Namespace: m.Namespace, ProjectRoot: m.ProjectRoot, Repository: m.Repository, Space: m.Space,
		TerraformProvider: m.TerraformProvider, WorkerPool: m.WorkerPool,
	})
}

// moduleStack is the module of facts as an approval reads it, in the stack
// member: a stack that has no state, deploys nothing by itself and that
// nobody locks.
//
// ref: Spacelift as observed, 2026-12-19: the approval input of a TESTING run; capture C384
func (b *inputBuilder) moduleStack(facts policyapi.RunInputFacts) inputs.Stack {
	m := b.pushModule(*facts.Module, "")
	return inputs.Stack{
		Administrative: m.Administrative, Autodeploy: inputs.Value(false), Branch: m.Branch, ID: m.ID,
		Labels: m.Labels, Name: m.Name, Namespace: m.Namespace, ProjectRoot: m.ProjectRoot, Repository: m.Repository,
		Space: m.Space, State: inputs.Value(string(kernel.StackStateNone)), WorkerPool: m.WorkerPool,
		LockedBy: inputs.Null[string](), TerraformVersion: inputs.Null[string](), Roles: inputs.Value([]inputs.Role{}),
		TerraformWorkflowTool: fact(b, facts.ModuleWorkflowTool), TrackedCommit: convertFact(b, facts.ModuleTrackedCommit, b.commit),
	}
}

func fact[T any](b *inputBuilder, f policyapi.Fact[T]) inputs.Field[T] {
	return convertFact(b, f, func(v T) T { return v })
}

func convertFact[A, B any](b *inputBuilder, f policyapi.Fact[A], convert func(A) B) inputs.Field[B] {
	if !f.Known {
		b.invalid = b.invalid || f.Value != nil
		return inputs.Field[B]{}
	}
	if f.Value == nil {
		return inputs.Null[B]()
	}
	return inputs.Value(convert(*f.Value))
}

func (b *inputBuilder) commit(c policyapi.CommitFacts) inputs.Commit {
	if c.At.IsZero() {
		b.invalid = true
	}
	return inputs.Commit{
		Author: inputs.Value(c.Author), Branch: inputs.Value(c.Branch), Message: inputs.Value(c.Message),
		CreatedAt: inputs.Value(c.At.UnixNano()), Hash: fact(b, c.Hash), Tag: fact(b, c.Tag), URL: fact(b, c.URL),
		ExistOnTrackedBranch: fact(b, c.ExistsOnTrackedBranch), PullRequestID: fact(b, c.PullRequestID),
	}
}

func (b *inputBuilder) stack(s policyapi.StackFacts) inputs.Stack {
	return inputs.Stack{
		Administrative: inputs.Value(false), Autodeploy: inputs.Value(s.Autodeploy), Branch: inputs.Value(s.Branch),
		ID: inputs.Value(s.Slug), Name: inputs.Value(s.Name), Namespace: inputs.Value(s.Namespace),
		ProjectRoot: inputs.Value(s.ProjectRoot), Repository: inputs.Value(s.Repository), State: inputs.Value(string(s.State)),
		Labels: fact(b, s.Labels), AdditionalProjectGlobs: fact(b, s.AdditionalProjectGlobs), Contexts: fact(b, s.Contexts),
		LockedBy: fact(b, s.LockedBy), TerraformVersion: fact(b, s.TerraformVersion), TerraformWorkflowTool: fact(b, s.WorkflowTool),
		TrackedCommit: convertFact(b, s.TrackedCommit, b.commit),
		Space: convertFact(b, s.Space, func(s policyapi.SpaceFacts) inputs.Space {
			return inputs.Space{ID: inputs.Value(s.ID), Name: inputs.Value(s.Name), Labels: fact(b, s.Labels)}
		}),
		WorkerPool: convertFact(b, s.WorkerPool, func(p policyapi.WorkerPoolFacts) inputs.WorkerPool {
			return inputs.WorkerPool{ID: fact(b, p.ID), Name: fact(b, p.Name), Labels: fact(b, p.Labels), Public: inputs.Value(p.Public)}
		}),
		Roles: convertFact(b, s.Roles, func(roles []policyapi.RoleFacts) []inputs.Role {
			out := make([]inputs.Role, 0, len(roles))
			for _, r := range roles {
				if r.ID.IsZero() || r.Slug == "" || r.Name == "" {
					b.invalid = true
				}
				out = append(out, inputs.Role{ID: inputs.Value(r.Slug), Slug: inputs.Value(r.Slug), Name: inputs.Value(r.Name), ULID: inputs.Value(r.ID.String())})
			}
			return out
		}),
	}
}

func (b *inputBuilder) run(r policyapi.RunFacts) inputs.ApprovalRun {
	if r.ID.IsZero() || r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() {
		b.invalid = true
	}
	return inputs.ApprovalRun{
		ID: inputs.Value(r.ID.String()), Type: inputs.Value(string(r.Type)), State: inputs.Value(string(r.State)),
		CreatedAt: inputs.Value(r.CreatedAt.UnixNano()), UpdatedAt: inputs.Value(r.UpdatedAt.UnixNano()),
		TriggeredBy: fact(b, r.TriggeredBy), Branch: fact(b, r.Branch), Commit: convertFact(b, r.Commit, b.commit),
		Flags: fact(b, r.Flags), BasedOnLocalWorkspace: fact(b, r.BasedOnLocalWorkspace), DriftDetection: fact(b, r.DriftDetection),
		ForceApplyMode: fact(b, r.ForceApplyMode), Command: fact(b, r.Command), UserProvidedMetadata: fact(b, r.UserProvidedMetadata),
		RuntimeConfig: convertFact(b, r.RuntimeConfig, b.runtime),
		Trigger:       b.triggerChain(r.Trigger),
		Changes: convertFact(b, r.Changes, func(changes []policyapi.ChangeFacts) []inputs.Change {
			out := make([]inputs.Change, 0, len(changes))
			for _, c := range changes {
				entity := inputs.Entity{Address: inputs.Value(c.Address), Type: fact(b, c.ResourceType), Name: fact(b, c.Name), EntityVendor: inputs.Value(c.Vendor)}
				module := fact(b, c.Module)
				if module.Present() {
					entity.Data = inputs.Value(inputs.EntityData{Address: inputs.Value(c.Address), Module: module})
				}
				out = append(out, inputs.Change{Phase: inputs.Value(c.Phase), Action: inputs.Value(c.Action), Moved: fact(b, c.Moved), Entity: inputs.Value(entity)})
			}
			return out
		}),
	}
}

func toPlanRun(r inputs.ApprovalRun) inputs.PlanRun {
	return inputs.PlanRun{
		ID: r.ID, Type: r.Type, State: r.State, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		TriggeredBy: r.TriggeredBy, Branch: r.Branch, Commit: r.Commit, Flags: r.Flags,
		BasedOnLocalWorkspace: r.BasedOnLocalWorkspace, DriftDetection: r.DriftDetection,
		ForceApplyMode: r.ForceApplyMode, Command: r.Command, RuntimeConfig: r.RuntimeConfig,
		Changes: r.Changes, UserProvidedMetadata: r.UserProvidedMetadata, Trigger: r.Trigger,
	}
}

// triggerChain nests chain's levels, the direct upstream outermost, each
// level's trigger the next, the last's null; an empty known chain is
// null and an unknown one absent.
func (b *inputBuilder) triggerChain(chain policyapi.Fact[[]policyapi.TriggerFacts]) inputs.Field[*inputs.RunTrigger] {
	if !chain.Known {
		b.invalid = b.invalid || chain.Value != nil
		return inputs.Field[*inputs.RunTrigger]{}
	}
	if chain.Value == nil || len(*chain.Value) == 0 {
		return inputs.Null[*inputs.RunTrigger]()
	}
	levels := *chain.Value
	if len(levels) > policyapi.MaxTriggerDepth {
		b.invalid = true
	}
	next := inputs.Null[*inputs.RunTrigger]()
	for i := len(levels) - 1; i >= 0; i-- {
		l := levels[i]
		if l.Run.IsZero() || l.Stack == "" {
			b.invalid = true
		}
		next = inputs.Value(&inputs.RunTrigger{
			Run:     inputs.Value(inputs.RunTriggerRun{ID: inputs.Value(l.Run.String())}),
			Stack:   inputs.Value(inputs.RunTriggerStack{ID: inputs.Value(l.Stack)}),
			Trigger: next,
		})
	}
	return next
}

func (b *inputBuilder) runtime(c policyapi.RuntimeConfigFacts) inputs.RuntimeConfig {
	return inputs.RuntimeConfig{
		AfterApply: fact(b, c.AfterApply), AfterDestroy: fact(b, c.AfterDestroy), AfterInit: fact(b, c.AfterInit),
		AfterPerform: fact(b, c.AfterPerform), AfterPlan: fact(b, c.AfterPlan), AfterRun: fact(b, c.AfterRun),
		BeforeApply: fact(b, c.BeforeApply), BeforeDestroy: fact(b, c.BeforeDestroy), BeforeInit: fact(b, c.BeforeInit),
		BeforePerform: fact(b, c.BeforePerform), BeforePlan: fact(b, c.BeforePlan), GitSparseCheckoutPaths: fact(b, c.GitSparseCheckoutPaths),
		Environment: fact(b, c.Environment), ProjectRoot: inputs.Value(c.ProjectRoot), RunnerImage: inputs.Value(c.RunnerImage),
		TerraformVersion: fact(b, c.TerraformVersion),
	}
}
