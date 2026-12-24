package module

import (
	"context"
	"errors"
	"slices"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// ContextAttachments is the registry's side of the configuration
// domain's configapi.ModuleAttachments: it keeps the rows the
// configuration domain decides, in the transaction that domain carries.
type ContextAttachments struct{ s *Service }

var _ configapi.ModuleAttachments = ContextAttachments{}

// ContextAttachments is the service as a configapi.ModuleAttachments.
func (s *Service) ContextAttachments() ContextAttachments { return ContextAttachments{s} }

// target is m as an attachment reads it.
func target(m port.Module) configapi.ModuleTarget {
	return configapi.ModuleTarget{
		ID: m.ID, Slug: m.Slug, Name: m.Name, Space: m.Space, Labels: slices.Clone(m.Labels),
	}
}

// Target reads acct's module slug, holding it for the caller's
// transaction so no move or delete passes an attachment being made.
func (c ContextAttachments) Target(ctx context.Context, acct kernel.AccountID, slug string) (configapi.ModuleTarget, error) {
	m, err := c.s.store.BySlug(ctx, acct, slug, port.Share)
	if errors.Is(err, port.ErrNotFound) {
		return configapi.ModuleTarget{}, configapi.ErrNoModule
	}
	return target(m), err //nolint:wrapcheck // the store names the read
}

// TargetByID reads acct's module id.
func (c ContextAttachments) TargetByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (configapi.ModuleTarget, error) {
	m, err := c.s.store.ByID(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return configapi.ModuleTarget{}, configapi.ErrNoModule
	}
	return target(m), err //nolint:wrapcheck // the store names the read
}

// AttachContext writes a, or the priority and kind of the attachment its
// context already has to its module.
func (c ContextAttachments) AttachContext(ctx context.Context, a configapi.ModuleContextAttachment) error {
	return c.s.store.AttachContext(ctx, a) //nolint:wrapcheck // the store names the write
}

// DetachContext deletes acct's attachment id and answers it as it was.
func (c ContextAttachments) DetachContext(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	return c.s.store.DetachContext(ctx, acct, id) //nolint:wrapcheck // the store names the write
}

// ContextAttachment reads acct's attachment id.
func (c ContextAttachments) ContextAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	return c.s.store.ContextAttachment(ctx, acct, id) //nolint:wrapcheck // the store names the read
}

// ContextAttachments lists the module attachments of acct's contexts.
func (c ContextAttachments) ContextAttachments(ctx context.Context, acct kernel.AccountID, contexts ...kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return c.s.store.ContextAttachments(ctx, acct, contexts...) //nolint:wrapcheck // the store names the read
}

// ModuleContexts lists the context attachments of acct's module.
func (c ContextAttachments) ModuleContexts(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return c.s.store.ModuleContexts(ctx, acct, module) //nolint:wrapcheck // the store names the read
}

// ContextDeleted deletes every module attachment of acct's context.
func (c ContextAttachments) ContextDeleted(ctx context.Context, acct kernel.AccountID, context kernel.ULID) error {
	return c.s.store.ContextDeleted(ctx, acct, context) //nolint:wrapcheck // the store names the write
}

// Labelled lists acct's modules in spaces, with their labels, by ID.
func (c ContextAttachments) Labelled(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]configapi.ModuleTarget, error) {
	ms, err := c.s.store.InSpaces(ctx, acct, spaces)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]configapi.ModuleTarget, len(ms))
	for i, m := range ms {
		out[i] = target(m)
	}
	return out, nil
}

// SetElement writes e as acct's module's element.
func (c ContextAttachments) SetElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, e configapi.Element) error {
	return c.s.store.SetElement(ctx, acct, module, e) //nolint:wrapcheck // the store names the write
}

// DeleteElement deletes acct's module's element name.
func (c ContextAttachments) DeleteElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (bool, error) {
	return c.s.store.DeleteElement(ctx, acct, module, name) //nolint:wrapcheck // the store names the write
}

// Element reads acct's module's element name.
func (c ContextAttachments) Element(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (configapi.Element, bool, error) {
	return c.s.store.Element(ctx, acct, module, name) //nolint:wrapcheck // the store names the read
}

// Elements reads acct's module's elements.
func (c ContextAttachments) Elements(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]configapi.Element, error) {
	return c.s.store.Elements(ctx, acct, module) //nolint:wrapcheck // the store names the read
}

// Configuration reads acct's module id's context attachments and its own
// elements, their values opened, for the module's view.
func (s *Service) Configuration(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]configapi.ModuleContextAttachment, []configapi.Element, error) {
	as, err := s.store.ModuleContexts(ctx, acct, id)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	own, err := s.store.Elements(ctx, acct, id)
	return as, own, err //nolint:wrapcheck // the store names the read
}
