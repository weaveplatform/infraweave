package core

import (
	"context"
	"errors"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// StackElement reads the element name of acct's stack slug. The route has
// decided SPACE_READ on the stack's space.
func (s *Service) StackElement(ctx context.Context, acct kernel.AccountID, slug, name string) (Element, error) {
	st, err := s.stack(ctx, acct, slug)
	if err != nil {
		return Element{}, err
	}
	e, err := s.store.Element(ctx, acct, Owner{Stack: st.ID}, name)
	return e, err //nolint:wrapcheck // the store names the read
}

// SetStackElement creates or replaces the element in.Name of p's
// account's stack slug and reports whether it created it, holding the
// stack so a delete of it waits. The element's kind, plaintext or secret,
// takes its own action on the stack's space, which STACK_ADD_CONFIG
// covers, and replacing one of the other kind both kinds'. Refusals
// point under at, the element's place in the request body, and its name
// at at+name. A new element may not take a name an attached context sets;
// replacing the stack's own stays allowed.
//
// ref: decision 0008 § "The run specification and its secrets"
func (s *Service) SetStackElement(ctx context.Context, p kernel.Principal, slug string, in ElementInput, at, name string) (Element, bool, error) {
	if errs := checkElement(at, name, in); len(errs) > 0 {
		return Element{}, false, &kernel.Invalid{
			Detail: "The config element is refused.",
			Errors: errs,
		}
	}
	var e Element
	var created bool
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		owner, space, err := s.stackOwner(ctx, p.AccountID, slug)
		if err != nil {
			return err
		}
		if err := s.stackElementName(ctx, p.AccountID, owner, in.Name, at+name); err != nil {
			return err
		}
		if e, created, err = s.set(ctx, p.AccountID, owner, in, at, s.permit(p, addToStack, space)); err != nil {
			return err
		}
		action := audit.StackSetConfig
		if in.Add {
			action = audit.StackAddConfig
		}
		ctx = audit.WithDetails(ctx, map[string]string{"id": in.Name})
		return audit.Change(ctx, p, action, owner.resource(slug)) //nolint:wrapcheck // the trail names the write
	})
	return e, created, err //nolint:wrapcheck // each step in the transaction names itself
}

// resource is the stack or module o names, by its ID slug, as the audit
// trail names it.
func (o Owner) resource(slug string) kernel.AuditResource {
	if !o.Module.IsZero() {
		return audit.Resource("MODULE", o.Module, slug, "")
	}
	return audit.Resource("STACK", o.Stack, slug, "")
}

// stackElementName refuses a new name held by any attached context,
// without disclosing a context the caller may not read.
func (s *Service) stackElementName(ctx context.Context, acct kernel.AccountID, owner Owner, name, pointer string) error {
	if _, err := s.element(ctx, acct, owner, name); err == nil {
		return nil
	} else if !errors.Is(err, ErrNotFound) {
		return err //nolint:wrapcheck // the store names the read
	}
	attached, err := s.attachedTo(ctx, acct, owner)
	if err != nil {
		return err
	}
	owners := make([]Owner, 0, len(attached))
	for _, a := range attached {
		owners = append(owners, Owner{Context: a.Context})
	}
	if len(owners) == 0 {
		return nil
	}
	elements, err := s.store.Elements(ctx, acct, owners)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	for _, es := range elements {
		for _, e := range es {
			if e.Name == name {
				return &kernel.Invalid{
					Detail: "The config element is refused.",
					Errors: []kernel.FieldError{{
						Pointer: pointer, Reason: kernel.ReasonDuplicate,
						Message: "an attached context already sets this name",
					}},
				}
			}
		}
	}
	return nil
}

// DeleteStackElement deletes the element name of p's account's stack slug
// and answers it as it was. The element's kind, plaintext or secret,
// takes its own action on the stack's space, which STACK_DELETE_CONFIG
// covers.
func (s *Service) DeleteStackElement(ctx context.Context, p kernel.Principal, slug, name string) (Element, error) {
	var e Element
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		owner, space, err := s.stackOwner(ctx, p.AccountID, slug)
		if err != nil {
			return err
		}
		if e, err = s.element(ctx, p.AccountID, owner, name); err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := s.permit(p, deleteFromStack, space)(ctx, e.WriteOnly); err != nil {
			return err
		}
		if err := s.deleteElements(ctx, p.AccountID, owner, []string{name}); err != nil {
			return err //nolint:wrapcheck // as above
		}
		ctx = audit.WithDetails(ctx, map[string]string{"id": name})
		return audit.Change(ctx, p, audit.StackDeleteConfig, owner.resource(slug)) //nolint:wrapcheck // the trail names the write
	})
	return e, err //nolint:wrapcheck // each step in the transaction names itself
}

// StackAttachable reads a page of the contexts p's account's stack slug
// may attach that p may read: those of its space and of each space it
// reaches while each inherits. The route has decided SPACE_READ on the
// stack's space.
func (s *Service) StackAttachable(ctx context.Context, p kernel.Principal, slug string, in search.Input) (search.Result[Context], error) {
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return search.Result[Context]{}, err
	}
	scope, err := s.reachScope(ctx, p, st.Space)
	if err != nil {
		return search.Result[Context]{}, err
	}
	res, err := s.store.Search(ctx, p.AccountID, in, scope)
	return res, err //nolint:wrapcheck // the store names the read
}

// stack reads acct's stack slug; a *Missing when acct lacks it.
func (s *Service) stack(ctx context.Context, acct kernel.AccountID, slug string) (stacksapi.Stack, error) {
	st, err := s.stacks.BySlug(ctx, acct, slug)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return stacksapi.Stack{}, &Missing{Kind: "stack", ID: slug}
	}
	return st, err //nolint:wrapcheck // the stacks domain names the read
}

// stackOwner is the owner of acct's stack slug's elements, or of its
// module slug's when no stack has it, and its space, with the stack held
// and its elements locked for the caller's transaction: a stack's row is
// the stacks domain's, and a module's the registry's, so no row lock
// orders two writers of one element as a context's row does.
func (s *Service) stackOwner(ctx context.Context, acct kernel.AccountID, slug string) (Owner, kernel.ULID, error) {
	st, err := s.stack(ctx, acct, slug)
	if _, missing := errors.AsType[*Missing](err); missing && s.modules != nil {
		m, merr := s.modules.Target(ctx, acct, slug)
		if errors.Is(merr, configapi.ErrNoModule) {
			return Owner{}, kernel.ULID{}, err
		} else if merr != nil {
			return Owner{}, kernel.ULID{}, merr //nolint:wrapcheck // the registry names the read
		}
		owner := Owner{Module: m.ID}
		return owner, m.Space, s.lockElements(ctx, acct, owner)
	}
	if err != nil {
		return Owner{}, kernel.ULID{}, err
	}
	if err := s.stacks.Hold(ctx, acct, st.ID); errors.Is(err, stacksapi.ErrNotFound) {
		return Owner{}, kernel.ULID{}, &Missing{Kind: "stack", ID: slug}
	} else if err != nil {
		return Owner{}, kernel.ULID{}, err //nolint:wrapcheck // the stacks domain names the lock
	}
	owner := Owner{Stack: st.ID}
	if err := s.lockElements(ctx, acct, owner); err != nil {
		return Owner{}, kernel.ULID{}, err //nolint:wrapcheck // the store names the lock
	}
	return owner, st.Space, nil
}
