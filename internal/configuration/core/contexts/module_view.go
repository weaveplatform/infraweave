package contexts

import (
	"cmp"
	"context"
	"slices"
	"strings"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ModuleView is the service as the registry's configapi.ModuleConfiguration.
type ModuleView struct{ s *Service }

var _ configapi.ModuleConfiguration = ModuleView{}

// ModuleView is the service as a configapi.ModuleConfiguration.
func (s *Service) ModuleView() ModuleView { return ModuleView{s} }

// AttachedContexts reads the contexts as name, in the order a stack's view
// shows them; a write-only element's value is left out.
func (v ModuleView) AttachedContexts(ctx context.Context, acct kernel.AccountID, as []configapi.ModuleContextAttachment) ([]configapi.AttachedContext, error) {
	s := v.s
	ids := make([]kernel.ULID, len(as))
	for i, a := range as {
		ids[i] = a.Context
	}
	contexts, err := s.store.ByIDs(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	owners := make([]Owner, 0, len(contexts))
	for id := range contexts {
		owners = append(owners, Owner{Context: id})
	}
	elements, err := s.store.Elements(ctx, acct, owners)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]configapi.AttachedContext, 0, len(as))
	for _, a := range as {
		c, ok := contexts[a.Context]
		if !ok {
			continue
		}
		config := make([]configapi.Element, 0, len(elements[c.ID]))
		for _, e := range elements[c.ID] {
			config = append(config, apiElement(e))
		}
		out = append(out, configapi.AttachedContext{
			Attachment: a, Slug: c.Slug, Name: c.Name, Description: c.Description,
			Labels: slices.Clone(c.Labels), Hooks: c.Hooks, Config: config,
		})
	}
	slices.SortStableFunc(out, func(a, b configapi.AttachedContext) int {
		switch {
		case a.Attachment.Auto != b.Attachment.Auto && a.Attachment.Auto:
			return 1
		case a.Attachment.Auto != b.Attachment.Auto:
			return -1
		case a.Attachment.Auto:
			return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Slug, b.Slug))
		}
		return cmp.Or(cmp.Compare(a.Attachment.Priority, b.Attachment.Priority),
			strings.Compare(a.Slug, b.Slug))
	})
	return out, nil
}

// apiElement is e as another domain reads it, its value as read: nil when
// e is write-only.
func apiElement(e Element) configapi.Element {
	out := configapi.Element{
		Name: e.Name, FileMount: e.FileMount, WriteOnly: e.WriteOnly, FileMode: e.FileMode,
		Checksum: e.Checksum, Description: e.Description, CreatedAt: e.CreatedAt,
	}
	if e.Value != nil {
		out.Value = plain(*e.Value)
	}
	return out
}

// ResolveFor resolves in, a module's own elements and the contexts
// attached to it, by the precedence Resolve gives a stack, opening every
// context's value; a context deleted meanwhile is left out.
func (s *Service) ResolveFor(ctx context.Context, acct kernel.AccountID, in configapi.ResolveRequest) (configapi.Resolved, error) {
	ids := make([]kernel.ULID, len(in.Contexts))
	for i, c := range in.Contexts {
		ids[i] = c.Context
	}
	contexts, err := s.store.ByIDs(ctx, acct, ids)
	if err != nil {
		return configapi.Resolved{}, err //nolint:wrapcheck // the store names the read
	}
	var attached []source
	var owners []Owner
	for _, cp := range in.Contexts {
		c, ok := contexts[cp.Context]
		if !ok {
			continue
		}
		kind := configapi.SourceContext
		if cp.Auto {
			kind = configapi.SourceAutoattached
		}
		attached = append(attached, source{
			id: c.ID, kind: kind, context: c.Slug, name: c.Name, priority: cp.Priority, hooks: c.Hooks,
		})
		owners = append(owners, Owner{Context: c.ID})
	}
	opened, err := s.store.Opened(ctx, acct, owners)
	if err != nil {
		return configapi.Resolved{}, err //nolint:wrapcheck // the store names the read
	}
	for i := range attached {
		attached[i].elements = opened[attached[i].id]
	}
	own := source{kind: configapi.SourceModule}
	for _, e := range in.Elements {
		own.elements = append(own.elements, Opened{
			Element: Element{
				Name: e.Name, FileMount: e.FileMount, WriteOnly: e.WriteOnly, FileMode: e.FileMode,
				Checksum: e.Checksum, Description: e.Description, CreatedAt: e.CreatedAt,
			},
			Secret: e.Value,
		})
	}
	return resolve(own, attached, nil), nil
}
