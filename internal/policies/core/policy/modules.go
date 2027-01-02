package policy

import (
	"context"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// moduleTypes are the policy types that attach to a module: those that
// attach to a stack but task policies, as Spacelift refuses them.
//
// ref: Spacelift as observed, 2026-12-19: "task run policies cannot be attached to a module"
var moduleTypes = []rego.Type{rego.Approval, rego.Push, rego.Initialization, rego.Plan, rego.Trigger}

func moduleAttachable(kind rego.Type) bool { return slices.Contains(moduleTypes, kind) }

// BindModules binds the registry's side of a module's policy
// attachments, which internal/app constructs after this domain. Until it
// is bound an ID that names no stack names nothing.
func (s *Service) BindModules(m policyapi.ModuleAttachments) { s.modules = m }

// moduleAttachment is a module's attachment as the service reads one.
func moduleAttachment(m policyapi.ModulePolicyAttachment) Attachment {
	return Attachment{
		Account: m.Account, ID: m.ID, Policy: m.Policy, Module: m.Module, Autoattached: m.Auto,
		CreatedAt: m.CreatedAt,
	}
}

// moduleStack is a module as an attachment's view reads its target, in the
// shape of a stack.
func moduleStack(acct kernel.AccountID, m policyapi.Module) stacksapi.Stack {
	return stacksapi.Stack{ID: m.ID, Account: acct, Slug: m.Slug, Name: m.Name, Space: m.Space}
}

// module reads acct's module slug; a *Missing stack when acct lacks it or
// no module is bound, as the route names its target a stack.
func (s *Service) module(ctx context.Context, acct kernel.AccountID, slug, kind string) (policyapi.Module, error) {
	if s.modules == nil {
		return policyapi.Module{}, &Missing{Kind: kind, ID: slug}
	}
	m, err := s.modules.Target(ctx, acct, slug)
	if errors.Is(err, policyapi.ErrNoModule) {
		return m, &Missing{Kind: kind, ID: slug}
	} else if err != nil {
		return m, fmt.Errorf("policies: read module: %w", err)
	}
	return m, nil
}

// target is the stack or the module a attaches to; stacksapi.ErrNotFound
// when either is gone.
func (s *Service) target(ctx context.Context, acct kernel.AccountID, a Attachment) (stacksapi.Stack, error) {
	if a.Module.IsZero() {
		return s.deps.Stacks.Get(ctx, acct, a.Stack) //nolint:wrapcheck // callers name the read
	}
	m, err := s.modules.TargetByID(ctx, acct, a.Module)
	if errors.Is(err, policyapi.ErrNoModule) {
		return stacksapi.Stack{}, fmt.Errorf("%w: module %s", stacksapi.ErrNotFound, a.Module)
	} else if err != nil {
		return stacksapi.Stack{}, err //nolint:wrapcheck // callers name the read
	}
	return moduleStack(acct, m), nil
}

// moduleLabels are the labels of the module a attaches to, which an
// automatic attachment must still match.
func (s *Service) moduleLabels(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]string, error) {
	m, err := s.modules.TargetByID(ctx, acct, module)
	if errors.Is(err, policyapi.ErrNoModule) {
		return nil, nil
	}
	return m.Labels, err //nolint:wrapcheck // callers name the read
}

// attachModule attaches row, locked, to p's account's module slug,
// holding the module's space and row's, as Attach does for a stack. A
// task policy is refused, and one outside the module's reach.
func (s *Service) attachModule(ctx context.Context, p kernel.Principal, row Policy, slug string) (Attachment, stacksapi.Stack, error) {
	m, err := s.module(ctx, p.AccountID, slug, "stack")
	if err != nil {
		return Attachment{}, stacksapi.Stack{}, err
	}
	if err := s.readable(ctx, p, m.Space, "stack", slug); err != nil {
		return Attachment{}, stacksapi.Stack{}, err
	}
	if !moduleAttachable(row.Type) {
		return Attachment{}, stacksapi.Stack{}, &kernel.Invalid{
			Detail: "task run policies cannot be attached to a module",
			Errors: []kernel.FieldError{{
				Pointer: "/policyId", Reason: kernel.ReasonRule,
				Message: "A module attaches approval, initialization, plan, push and trigger policies.",
			}},
		}
	}
	if err := s.action(ctx, p, accessapi.ActionStackPolicyAttach, m.Space); err != nil {
		return Attachment{}, stacksapi.Stack{}, err
	}
	for _, space := range []kernel.ULID{row.Space, m.Space} {
		if err := s.deps.Spaces.Hold(ctx, p.AccountID, space); err != nil {
			return Attachment{}, stacksapi.Stack{}, fmt.Errorf("policies: hold attachment space: %w", err)
		}
	}
	tree, err := s.deps.Spaces.Tree(ctx, p.AccountID)
	if err != nil {
		return Attachment{}, stacksapi.Stack{}, fmt.Errorf("policies: read attachment reach: %w", err)
	}
	if !reachable(tree, m.Space, row.Space) {
		return Attachment{}, stacksapi.Stack{}, &kernel.Invalid{
			Detail: "The module cannot reach this policy's space.",
			Errors: []kernel.FieldError{{
				Pointer: "/policyId", Reason: kernel.ReasonRule,
				Message: "A module attaches policies from its own space and the ancestors it inherits.",
			}},
		}
	}
	if err := s.modules.AttachPolicy(ctx, policyapi.ModulePolicyAttachment{
		Account: p.AccountID, ID: kernel.NewULID(), Module: m.ID, Policy: row.ID, CreatedAt: s.deps.Now(),
	}); err != nil {
		return Attachment{}, stacksapi.Stack{}, fmt.Errorf("policies: attach to module: %w", err)
	}
	all, err := s.modules.ModulePolicies(ctx, p.AccountID, m.ID)
	if err != nil {
		return Attachment{}, stacksapi.Stack{}, fmt.Errorf("policies: read module attachment: %w", err)
	}
	i := slices.IndexFunc(all, func(a policyapi.ModulePolicyAttachment) bool { return a.Policy == row.ID })
	if i < 0 {
		return Attachment{}, stacksapi.Stack{}, &Missing{Kind: "stack", ID: slug}
	}
	return moduleAttachment(all[i]), moduleStack(p.AccountID, m), nil
}

// checkModuleEffective answers a, p's attachment to the module m, as
// missing unless p's type still attaches to a module, m still reaches p
// and an automatic a still matches m's labels.
func (s *Service) checkModuleEffective(ctx context.Context, p Policy, a Attachment, m stacksapi.Stack) error {
	tree, err := s.deps.Spaces.Tree(ctx, p.Account)
	if err != nil {
		return fmt.Errorf("policies: read effective reach: %w", err)
	}
	labels, err := s.moduleLabels(ctx, p.Account, a.Module)
	if err != nil {
		return fmt.Errorf("policies: read effective labels: %w", err)
	}
	if !moduleAttachable(p.Type) || !reachable(tree, m.Space, p.Space) ||
		a.Autoattached && !automaticMatch(p.Labels, labels) {
		return &Missing{Kind: "policy attachment", ID: a.ID.String()}
	}
	return nil
}

// moduleHandAttachments counts row's attachments to modules made by hand,
// which hold it from an unforced delete; those an autoattach label made
// do not.
func (s *Service) moduleHandAttachments(ctx context.Context, acct kernel.AccountID, policy kernel.ULID) (int, error) {
	if s.modules == nil {
		return 0, nil
	}
	all, err := s.modules.PolicyAttachments(ctx, acct, policy)
	if err != nil {
		return 0, fmt.Errorf("policies: count module attachments: %w", err)
	}
	n := 0
	for _, a := range all {
		if !a.Auto {
			n++
		}
	}
	return n, nil
}

// ModuleAttachment reads an attachment only under its actual target
// module, as StackAttachment reads one under its stack. The route has
// decided SPACE_READ on the module's space.
func (s *Service) ModuleAttachment(ctx context.Context, p kernel.Principal, slug, id string) (Attachment, Policy, error) {
	m, err := s.module(ctx, p.AccountID, slug, "module")
	if err != nil {
		return Attachment{}, Policy{}, err
	}
	a, err := s.attachment(ctx, p.AccountID, id)
	if err != nil {
		return a, Policy{}, err
	}
	if a.Module != m.ID {
		return a, Policy{}, &Missing{Kind: "policy attachment", ID: id}
	}
	row, err := s.Get(ctx, p.AccountID, a.Policy.String())
	if err != nil {
		return a, row, err
	}
	if err := s.readable(ctx, p, row.Space, "policy attachment", id); err != nil {
		return a, row, err
	}
	if err := s.checkEffective(ctx, row, a, moduleStack(p.AccountID, m)); err != nil {
		return a, row, err
	}
	return a, row, nil
}
