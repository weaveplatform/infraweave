package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/intake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// evaluateModule hands a module each push its delivery prepared, decided
// by the module's push policies or the default rule, and completes the job
// in the same transaction. A push the module refuses fails the module's
// commit check with the reason. A module that is gone or no longer uses
// the delivery's integration expires the job; a pull request reaches a
// module only when it opens, and check actions are no module's.
//
// ref: decision 0012 § "Processing"; decision 0009 § "Evaluation points"
func (s *Service) evaluateModule(ctx context.Context, job queue.Job, input Evaluation) error {
	if s.d.Modules == nil {
		return fmt.Errorf("%w: the module registry is unavailable", kernel.ErrUnavailable)
	}
	meta, found, err := s.d.Store.EventContext(ctx, input.Account, input.Delivery)
	if err != nil {
		return err //nolint:wrapcheck // the store names the owner check
	}
	if !found || meta.Replays != input.Replays || meta.State != intake.Dispatched || !s.d.Now().Before(meta.Deadline) {
		return errExpired
	}
	events, err := s.d.Store.Prepared(ctx, input.Account, input.Delivery)
	if err != nil {
		return err //nolint:wrapcheck // the store names the prepared read
	}
	use, found, err := s.d.Integrations.HeldEventUse(ctx, input.Account, meta.Integration)
	if err != nil {
		return err //nolint:wrapcheck // integrations names the binding hold
	}
	if !found || use.Provider != meta.Provider {
		return errExpired
	}
	src, err := s.d.Modules.Source(ctx, input.Account, input.Module)
	if errors.Is(err, registryapi.ErrNotFound) {
		return errExpired
	} else if err != nil {
		return err //nolint:wrapcheck // the registry names the read
	}
	if !moduleUses(src, use) {
		return errExpired
	}
	if err := s.d.Spaces.Hold(ctx, input.Account, src.Space); err != nil {
		if errors.Is(err, accessapi.ErrNoSpace) || errors.Is(err, accessapi.ErrNoAccount) {
			return errExpired
		}
		return err //nolint:wrapcheck // access names the owner hold
	}
	project := Project{Branch: src.Branch, Root: &src.ProjectRoot}
	matched := false
	for _, event := range events {
		if !moduleEvent(event.Event, src.Branch) || event.Event.Repository.Namespace != src.Namespace || event.Event.Repository.Name != src.Repository {
			continue
		}
		if !s.d.Now().Before(meta.Deadline) {
			return errExpired
		}
		matched = true
		push, err := s.modulePush(ctx, input, meta.Integration, event, project)
		if err != nil {
			return err
		}
		err = s.d.Modules.Pushed(ctx, push)
		if refused, ok := errors.AsType[*registryapi.PushRefused](err); ok {
			if s.d.PolicyChecks == nil {
				return fmt.Errorf("%w: VCS push check owner is unavailable", kernel.ErrUnavailable)
			}
			err = s.d.PolicyChecks.ReportModulePush(ctx, port.ModulePushFeedback{
				Account: input.Account, Delivery: input.Delivery, Integration: meta.Integration, Module: input.Module,
				Commit: event.Commit.Hash, Reason: refused.Reason,
			})
		}
		if errors.Is(err, registryapi.ErrNotFound) {
			return errExpired
		} else if err != nil {
			return fmt.Errorf("vcs: hand the module its push: %w", err)
		}
	}
	if !matched {
		return errExpired
	}
	return s.d.Jobs.CompleteTx(ctx, job) //nolint:wrapcheck // the queue names the atomic completion
}

// moduleEvent reports whether e reaches a module that tracks branch: a
// push, a tag, and a pull request as it is opened into branch from one of
// the repository's own branches. A fork's code is not tested unasked.
//
// ref: DV-130
func moduleEvent(e vcsapi.Event, branch string) bool {
	switch e.Type {
	case "push", "tag":
		return true
	case "pull_request":
		return e.Action == "opened" && e.Head != "" && e.PullRequest != nil && e.PullRequest.BaseBranch == branch && !e.PullRequest.Fork
	}
	return false
}

// modulePush is what event asks of input's module. An opened pull request
// proposes its head when none of the module's runs tested it, which an
// attached push policy leaves to its own decisions of the pushes.
func (s *Service) modulePush(ctx context.Context, input Evaluation, integration kernel.ULID, event Prepared, project Project) (registryapi.Push, error) {
	push := registryapi.Push{
		Account: input.Account, Module: input.Module, Branch: event.Event.Branch, Tag: event.Event.Tag, Commit: event.Commit.Hash,
	}
	if event.Event.Type == "pull_request" {
		push.Branch, push.Commit, push.Untested, push.Outcome = event.Event.PullRequest.HeadBranch, event.Event.Head, true, registryapi.PushPropose
		decided, err := s.hasModulePolicies(ctx, input)
		if decided {
			push.Outcome = registryapi.PushIgnore
		}
		return push, err
	}
	decision, number, err := s.modulePushDecision(ctx, input, integration, event, project)
	push.Outcome, push.ModuleVersion = moduleOutcome(decision), number
	return push, err
}

// hasModulePolicies reports whether push policies the account has a right
// to are attached to input's module.
func (s *Service) hasModulePolicies(ctx context.Context, input Evaluation) (bool, error) {
	if s.d.PolicyAllowed == nil || s.d.PolicySelection == nil {
		return false, fmt.Errorf("%w: VCS policy selection is unavailable", kernel.ErrUnavailable)
	}
	allowed, err := s.d.PolicyAllowed(ctx, input.Account)
	if err != nil || !allowed {
		return false, err
	}
	return s.d.PolicySelection.HasPolicies(ctx, policyapi.SelectionRequest{ //nolint:wrapcheck // the policy owner names the read
		Account: input.Account, Type: policyapi.Push, Target: policyapi.Target{Kind: policyapi.ModuleTarget, ID: input.Module},
	})
}

// moduleDefault is the default rule's decision of event for a module: a
// stack's, except that creating a branch proposes whatever files it
// changes.
//
// ref: Spacelift as observed, 2026-12-19: "Creating the branch ref itself started one too"
func moduleDefault(event Prepared, project Project) Decision {
	e := event.Event
	if e.Type == "push" && e.Branch != project.Branch && port.ZeroCommit(e.Before) && !port.ZeroCommit(e.Head) {
		return Decision{Outcome: Propose}
	}
	return Default(e, project, event.Files)
}

// moduleUses reports whether a module whose source is src reaches its
// repository through the integration u.
func moduleUses(src registryapi.ModuleSource, u stacksapi.Use) bool {
	if src.Detached {
		return false
	}
	if src.Integration != nil {
		return *src.Integration == u.Integration
	}
	return u.Default && (src.Provider == u.Provider || slices.Contains(u.Aliases, src.Provider))
}

// moduleOutcome is what a decision asks of a module.
func moduleOutcome(d Decision) registryapi.PushOutcome {
	switch d.Outcome {
	case Track:
		return registryapi.PushTrack
	case Propose:
		return registryapi.PushPropose
	}
	return registryapi.PushIgnore
}

// modulePushDecision is what the GIT_PUSH policies attached to the module
// decide of event, and the version number they name, or the default rule's
// decision when none is attached. A decision's cancel and prioritize do
// not reach a module's runs.
//
// ref: report 11 § 11.2; decision 0009 § "Evaluation points"
func (s *Service) modulePushDecision(ctx context.Context, input Evaluation, integration kernel.ULID, event Prepared, project Project) (Decision, string, error) {
	if s.d.PolicyAllowed == nil || s.d.Policies == nil {
		return Decision{}, "", fmt.Errorf("%w: VCS policy evaluator is unavailable", kernel.ErrUnavailable)
	}
	allowed, err := s.d.PolicyAllowed(ctx, input.Account)
	if err != nil {
		return Decision{}, "", fmt.Errorf("VCS policy entitlement: %w", err)
	}
	var evaluation policyapi.Evaluation
	if allowed {
		evaluation, err = s.d.Policies.Evaluate(ctx, policyapi.EvaluationRequest{
			Account: input.Account, Type: policyapi.Push, Target: policyapi.Target{Kind: policyapi.ModuleTarget, ID: input.Module},
			BuildInput: func(ctx context.Context) (json.RawMessage, error) {
				return s.modulePolicyInput(ctx, input, event, integration)
			},
		})
		if err != nil {
			return Decision{}, "", fmt.Errorf("VCS module push policy evaluation: %w", err)
		}
	}
	if !evaluation.HasPolicies {
		return moduleDefault(event, project), "", nil
	}
	p := evaluation.Push
	switch {
	case p == nil:
		return Decision{}, "", fmt.Errorf("%w: VCS push evaluation has no decision", kernel.ErrUnavailable)
	case p.Ignore || len(evaluation.Failures) > 0:
		return Decision{Ignored, CustomPolicy}, "", nil
	case p.Track && !p.NoTrigger:
		return Decision{Outcome: Track}, p.ModuleVersion, nil
	case p.Propose:
		return Decision{Outcome: Propose}, "", nil
	}
	return Decision{Ignored, CustomPolicyNoTrigger}, "", nil
}

// modulePolicyInput is the push input a module's GIT_PUSH policy reads:
// the module, its space and worker pool, the integration and the push.
func (s *Service) modulePolicyInput(ctx context.Context, input Evaluation, event Prepared, integration kernel.ULID) (json.RawMessage, error) {
	if s.d.PolicyInputs == nil || s.d.PolicySpaces == nil || s.d.PolicyIntegrations == nil {
		return nil, fmt.Errorf("%w: VCS policy input owners are unavailable", kernel.ErrUnavailable)
	}
	if event.AffectedStacksCount == nil {
		return nil, policyapi.ErrInput
	}
	m, err := s.d.Modules.PushFacts(ctx, input.Account, input.Module)
	if err != nil {
		return nil, fmt.Errorf("VCS policy module facts: %w", err)
	}
	space, err := s.d.PolicySpaces.PolicySpace(ctx, input.Account, m.Space)
	if err != nil {
		return nil, fmt.Errorf("VCS policy space facts: %w", err)
	}
	module := policyapi.ModuleFacts{
		Administrative: m.Administrative, Branch: m.Branch, ID: m.Slug, Labels: m.Labels, Name: m.Name,
		Namespace: m.Namespace, ProjectRoot: m.ProjectRoot, Repository: m.Repository, TerraformProvider: m.TerraformProvider,
		Space: policyapi.SpaceFacts{ID: space.Slug, Name: space.Name, Labels: known(space.Labels)},
	}
	if m.WorkerPool != nil {
		if s.d.PolicyPools == nil {
			return nil, fmt.Errorf("%w: VCS policy worker pool owner is unavailable", kernel.ErrUnavailable)
		}
		pool, err := s.d.PolicyPools.PoolMetadata(ctx, input.Account, *m.WorkerPool)
		if err != nil {
			return nil, fmt.Errorf("VCS policy worker pool facts: %w", err)
		}
		module.WorkerPool = &policyapi.WorkerPoolFacts{ID: known(pool.ID.String()), Name: known(pool.Name), Labels: known(pool.Labels), Public: pool.Public}
	}
	facts := policyapi.PushInputFacts{Account: input.Account, Module: &module, ModuleCurrentVersion: m.CurrentVersion}
	integrationFacts, err := s.d.PolicyIntegrations.PolicyIntegration(ctx, input.Account, integration)
	if err != nil {
		return nil, fmt.Errorf("VCS policy integration facts: %w", err)
	}
	facts.VCSIntegration = known(integrationFacts)
	if facts.Push, err = pushFacts(event); err != nil {
		return nil, err
	}
	facts.PullRequest.Known = true
	return s.d.PolicyInputs.BuildPushInput(ctx, facts) //nolint:wrapcheck // the policy owner reports a safe typed input failure
}
