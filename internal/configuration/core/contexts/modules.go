package contexts

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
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

// moduleDetails adds to d the module attachments of acct's contexts ids and
// the modules they name, each context's attachments sorted by priority. An
// attachment whose module is deleted between the reads is left out.
func (s *Service) moduleDetails(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID, d *Details) error {
	if s.modules == nil {
		return nil
	}
	rows, err := s.modules.ContextAttachments(ctx, acct, ids...)
	if err != nil {
		return err //nolint:wrapcheck // the registry names the read
	}
	modules := map[kernel.ULID]stacksapi.Stack{}
	attached := map[kernel.ULID][]Attachment{}
	for _, id := range ids {
		attached[id] = slices.Clone(d.Attachments[id])
	}
	for _, row := range rows {
		a := moduleAttachment(row)
		if _, ok := modules[a.Module]; !ok {
			m, err := s.target(ctx, acct, a)
			if errors.Is(err, stacksapi.ErrNotFound) {
				continue
			} else if err != nil {
				return err
			}
			modules[a.Module] = m
		}
		attached[a.Context] = append(attached[a.Context], a)
	}
	for _, all := range attached {
		slices.SortStableFunc(all, func(a, b Attachment) int { return cmp.Compare(a.Priority, b.Priority) })
	}
	maps.Copy(modules, d.Stacks)
	d.Attachments, d.Stacks = attached, modules
	return nil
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

// plain is a value the service hands the registry to seal.
type plain []byte

func (p plain) Reveal() []byte { return p }

// element reads owner's element name; ErrNotFound when it has none. A
// module's element is read through the registry, its ID the module's, so
// a replaced element is told from a new one as a row's ID tells it.
func (s *Service) element(ctx context.Context, acct kernel.AccountID, owner Owner, name string) (Element, error) {
	if owner.Module.IsZero() {
		return s.store.Element(ctx, acct, owner, name) //nolint:wrapcheck // the store names the read
	}
	e, ok, err := s.modules.Element(ctx, acct, owner.Module, name)
	switch {
	case err != nil:
		return Element{}, err //nolint:wrapcheck // the registry names the read
	case !ok:
		return Element{}, fmt.Errorf("%w: config element %q", ErrNotFound, name)
	}
	return moduleElement(acct, owner, e), nil
}

// moduleElement is e, an element of owner's module, as the service reads
// one: a write-only value is left nil, as the store leaves it.
func moduleElement(acct kernel.AccountID, owner Owner, e configapi.Element) Element {
	out := Element{
		ID: owner.Module, Account: acct, Owner: owner, Name: e.Name, FileMount: e.FileMount,
		Checksum: e.Checksum, WriteOnly: e.WriteOnly, Description: e.Description,
		FileMode: e.FileMode, CreatedAt: e.CreatedAt,
	}
	if !e.WriteOnly && e.Value != nil {
		v := string(e.Value.Reveal())
		out.Value = &v
	}
	return out
}

// putElement writes e, sealing its value, or keeping the value of the
// element it replaces when e.Value is nil.
func (s *Service) putElement(ctx context.Context, e Element) error {
	if e.Owner.Module.IsZero() {
		return s.store.PutElement(ctx, e) //nolint:wrapcheck // the store names the write
	}
	out := configapi.Element{
		Name: e.Name, FileMount: e.FileMount, WriteOnly: e.WriteOnly, FileMode: e.FileMode,
		Checksum: e.Checksum, Description: e.Description, CreatedAt: e.CreatedAt,
	}
	if e.Value != nil {
		out.Value = plain(*e.Value)
	}
	return s.modules.SetElement(ctx, e.Account, e.Owner.Module, out) //nolint:wrapcheck // the registry names the write
}

// deleteElements deletes owner's elements names.
func (s *Service) deleteElements(ctx context.Context, acct kernel.AccountID, owner Owner, names []string) error {
	if owner.Module.IsZero() {
		return s.store.DeleteElements(ctx, acct, owner, names) //nolint:wrapcheck // the store names the write
	}
	for _, name := range names {
		if _, err := s.modules.DeleteElement(ctx, acct, owner.Module, name); err != nil {
			return err //nolint:wrapcheck // the registry names the write
		}
	}
	return nil
}

// lockElements locks owner's elements until the transaction ends. ULIDs
// are unique across entities, so a module's ID keys its lock apart from
// every stack's.
func (s *Service) lockElements(ctx context.Context, acct kernel.AccountID, owner Owner) error {
	if !owner.Module.IsZero() {
		owner = Owner{Stack: owner.Module}
	}
	return s.store.LockElements(ctx, acct, owner) //nolint:wrapcheck // the store names the lock
}

// attachedTo lists the contexts attached to owner, a stack or a module.
func (s *Service) attachedTo(ctx context.Context, acct kernel.AccountID, owner Owner) ([]Attachment, error) {
	if owner.Module.IsZero() {
		attached, err := s.store.Attachments(ctx, acct, []kernel.ULID{owner.Stack}, true)
		return attached[owner.Stack], err //nolint:wrapcheck // the store names the read
	}
	all, err := s.modules.ModuleContexts(ctx, acct, owner.Module)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	out := make([]Attachment, len(all))
	for i, a := range all {
		out[i] = moduleAttachment(a)
	}
	return out, nil
}

// ownElements reads owner's own elements, a context's or a module's.
func (s *Service) ownElements(ctx context.Context, acct kernel.AccountID, owner Owner) ([]Element, error) {
	if owner.Module.IsZero() {
		own, err := s.store.Elements(ctx, acct, []Owner{owner})
		return own[owner.Context], err //nolint:wrapcheck // the store names the read
	}
	all, err := s.modules.Elements(ctx, acct, owner.Module)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	out := make([]Element, len(all))
	for i, e := range all {
		out[i] = moduleElement(acct, owner, e)
	}
	return out, nil
}

// ModuleElement reads the element name of acct's module slug. The route
// has decided SPACE_READ on the module's space.
func (s *Service) ModuleElement(ctx context.Context, acct kernel.AccountID, slug, name string) (Element, error) {
	m, err := s.moduleTarget(ctx, acct, slug)
	if err != nil {
		return Element{}, err
	}
	return s.element(ctx, acct, Owner{Module: m.ID}, name)
}
