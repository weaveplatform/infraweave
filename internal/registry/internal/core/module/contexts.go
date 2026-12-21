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

// Target reads acct's module slug.
func (c ContextAttachments) Target(ctx context.Context, acct kernel.AccountID, slug string) (configapi.ModuleTarget, error) {
	m, err := c.s.store.BySlug(ctx, acct, slug, port.NoLock)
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

// ContextAttachments lists the module attachments of acct's context.
func (c ContextAttachments) ContextAttachments(ctx context.Context, acct kernel.AccountID, context kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return c.s.store.ContextAttachments(ctx, acct, context) //nolint:wrapcheck // the store names the read
}
