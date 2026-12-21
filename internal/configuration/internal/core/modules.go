package core

import (
	"context"
	"errors"
	"fmt"
	"slices"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// BindModules binds the registry's side of a module's attachments, which
// internal/app constructs after this domain. Until it is bound an ID that
// names no stack names nothing.
func (s *Service) BindModules(m configapi.ModuleAttachments) { s.modules = m }

// moduleAttachment is a module's attachment as the service reads one.
func moduleAttachment(m configapi.ModuleContextAttachment) Attachment {
	return Attachment{
		ID: m.ID, Account: m.Account, Context: m.Context, Module: m.Module, Priority: m.Priority,
		Autoattached: m.Auto, CreatedAt: m.CreatedAt,
	}
}

// targetStack is a module as an attachment's view reads its target, in
// the shape of a stack.
func targetStack(acct kernel.AccountID, m configapi.ModuleTarget) stacksapi.Stack {
	return stacksapi.Stack{ID: m.ID, Account: acct, Slug: m.Slug, Name: m.Name, Space: m.Space}
}

// target is the stack or the module a attaches to; stacksapi.ErrNotFound
// when either is gone.
func (s *Service) target(ctx context.Context, acct kernel.AccountID, a Attachment) (stacksapi.Stack, error) {
	if a.Module.IsZero() {
		return s.stacks.Get(ctx, acct, a.Stack) //nolint:wrapcheck // the stacks domain names the read
	}
	m, err := s.modules.TargetByID(ctx, acct, a.Module)
	if errors.Is(err, configapi.ErrNoModule) {
		return stacksapi.Stack{}, fmt.Errorf("%w: module %s", stacksapi.ErrNotFound, a.Module)
	} else if err != nil {
		return stacksapi.Stack{}, err //nolint:wrapcheck // the registry names the read
	}
	return targetStack(acct, m), nil
}

// attachModule attaches c, whose row the caller holds locked, to acct's
// module slug at priority, automatically when auto is set, or sets the
// priority of the attachment it has, holding the module's space and c's
// so no move passes it unseen. A context outside the module's reach is
// refused, as for a stack; the route has decided the action on the
// module's space.
func (s *Service) attachModule(ctx context.Context, c Context, slug string, priority int32, auto bool) (Attachment, stacksapi.Stack, error) {
	m, err := s.modules.Target(ctx, c.Account, slug)
	if errors.Is(err, configapi.ErrNoModule) {
		return Attachment{}, stacksapi.Stack{}, &Missing{Kind: "stack", ID: slug}
	} else if err != nil {
		return Attachment{}, stacksapi.Stack{}, err //nolint:wrapcheck // the registry names the read
	}
	for _, sp := range []kernel.ULID{m.Space, c.Space} {
		if err := s.spaces.Hold(ctx, c.Account, sp); err != nil {
			return Attachment{}, stacksapi.Stack{}, err //nolint:wrapcheck // the access domain names the lock
		}
	}
	tree, err := s.spaces.Tree(ctx, c.Account)
	if err != nil {
		return Attachment{}, stacksapi.Stack{}, err //nolint:wrapcheck // the access domain names the read
	}
	if !slices.Contains(Reach(index(tree), m.Space), c.Space) {
		return Attachment{}, stacksapi.Stack{}, &kernel.Invalid{
			Detail: fmt.Sprintf("Module %s cannot reach context %s.", m.Slug, c.Slug),
			Errors: []kernel.FieldError{{
				Pointer: "/stackId", Reason: kernel.ReasonRule, Message: fmt.Sprintf(
					"A module attaches the contexts of its space and of the spaces it inherits "+
						"from; context %s is in neither.", c.Slug),
			}},
		}
	}
	if err := s.modules.AttachContext(ctx, configapi.ModuleContextAttachment{
		Account: c.Account, ID: kernel.NewULID(), Module: m.ID, Context: c.ID, Priority: priority,
		Auto: auto, CreatedAt: s.now(),
	}); err != nil {
		return Attachment{}, stacksapi.Stack{}, err //nolint:wrapcheck // the registry names the write
	}
	all, err := s.modules.ContextAttachments(ctx, c.Account, c.ID)
	if err != nil {
		return Attachment{}, stacksapi.Stack{}, err //nolint:wrapcheck // the registry names the read
	}
	i := slices.IndexFunc(all, func(a configapi.ModuleContextAttachment) bool { return a.Module == m.ID })
	if i < 0 {
		return Attachment{}, stacksapi.Stack{}, &Missing{Kind: "stack", ID: slug}
	}
	return moduleAttachment(all[i]), targetStack(c.Account, m), nil
}

// moduleTarget reads acct's module slug; a *Missing when acct lacks it or
// no module is bound.
func (s *Service) moduleTarget(ctx context.Context, acct kernel.AccountID, slug string) (configapi.ModuleTarget, error) {
	if s.modules == nil {
		return configapi.ModuleTarget{}, &Missing{Kind: "module", ID: slug}
	}
	m, err := s.modules.Target(ctx, acct, slug)
	if errors.Is(err, configapi.ErrNoModule) {
		return configapi.ModuleTarget{}, &Missing{Kind: "module", ID: slug}
	}
	return m, err //nolint:wrapcheck // the registry names the read
}

// ModuleAttachable reads a page of the contexts p's account's module slug
// may attach that p may read, by the reach rule a stack's follow. The
// route has decided SPACE_READ on the module's space.
func (s *Service) ModuleAttachable(ctx context.Context, p kernel.Principal, slug string, in search.Input) (search.Result[Context], error) {
	m, err := s.moduleTarget(ctx, p.AccountID, slug)
	if err != nil {
		return search.Result[Context]{}, err
	}
	scope, err := s.reachScope(ctx, p, m.Space)
	if err != nil {
		return search.Result[Context]{}, err
	}
	res, err := s.store.Search(ctx, p.AccountID, in, scope)
	return res, err //nolint:wrapcheck // the store names the read
}
