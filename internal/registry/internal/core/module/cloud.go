package module

import (
	"context"
	"errors"
	"slices"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// CloudAttachments is the registry's side of the cloud domain's
// cloudapi.ModuleAttachments: it keeps the rows the cloud domain decides,
// in the transaction that domain carries.
type CloudAttachments struct{ s *Service }

var _ cloudapi.ModuleAttachments = CloudAttachments{}

// CloudAttachments is the service as a cloudapi.ModuleAttachments.
func (s *Service) CloudAttachments() CloudAttachments { return CloudAttachments{s} }

// cloudTarget is m as a cloud attachment reads it.
func cloudTarget(m port.Module) cloudapi.ModuleTarget {
	return cloudapi.ModuleTarget{
		ID: m.ID, Slug: m.Slug, Name: m.Name, Space: m.Space, Labels: slices.Clone(m.Labels),
		WorkerPool: m.WorkerPool,
	}
}

// Target reads acct's module slug, holding it for the caller's
// transaction so no move or delete passes an attachment being made.
func (c CloudAttachments) Target(ctx context.Context, acct kernel.AccountID, slug string) (cloudapi.ModuleTarget, error) {
	m, err := c.s.store.BySlug(ctx, acct, slug, port.Share)
	if errors.Is(err, port.ErrNotFound) {
		return cloudapi.ModuleTarget{}, cloudapi.ErrNoModule
	}
	return cloudTarget(m), err //nolint:wrapcheck // the store names the read
}

// Module reads acct's module id.
func (c CloudAttachments) Module(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleTarget, error) {
	m, err := c.s.store.ByID(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return cloudapi.ModuleTarget{}, cloudapi.ErrNoModule
	}
	return cloudTarget(m), err //nolint:wrapcheck // the store names the read
}

// AttachAws writes a.
func (c CloudAttachments) AttachAws(ctx context.Context, a cloudapi.ModuleAwsAttachment) error {
	return c.s.store.AttachAws(ctx, a) //nolint:wrapcheck // the store names the write
}

// UpdateAws sets the sides of acct's attachment id.
func (c CloudAttachments) UpdateAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool) (bool, error) {
	return c.s.store.UpdateAws(ctx, acct, id, read, write) //nolint:wrapcheck // the store names the write
}

// DetachAws deletes acct's attachment id and answers it as it was.
func (c CloudAttachments) DetachAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	return c.s.store.DetachAws(ctx, acct, id) //nolint:wrapcheck // the store names the write
}

// AwsAttachment reads acct's attachment id.
func (c CloudAttachments) AwsAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	return c.s.store.AwsAttachment(ctx, acct, id) //nolint:wrapcheck // the store names the read
}

// AwsAttachments lists the module attachments of acct's integration.
func (c CloudAttachments) AwsAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return c.s.store.AwsAttachments(ctx, acct, integration) //nolint:wrapcheck // the store names the read
}

// ModuleAws lists the AWS attachments of acct's module.
func (c CloudAttachments) ModuleAws(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return c.s.store.ModuleAws(ctx, acct, module) //nolint:wrapcheck // the store names the read
}

// AwsIntegrationDeleted deletes the module attachments of acct's AWS
// integration.
func (c CloudAttachments) AwsIntegrationDeleted(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error {
	return c.s.store.IntegrationDeleted(ctx, acct, integration, false) //nolint:wrapcheck // the store names the write
}

// AzureIntegrationDeleted deletes the module attachments of acct's Azure
// integration.
func (c CloudAttachments) AzureIntegrationDeleted(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error {
	return c.s.store.IntegrationDeleted(ctx, acct, integration, true) //nolint:wrapcheck // the store names the write
}

// Stored lists every AWS and Azure attachment of acct's modules, each
// with its module.
func (c CloudAttachments) Stored(ctx context.Context, acct kernel.AccountID) ([]cloudapi.ModuleStoredAttachment, error) {
	var out []cloudapi.ModuleStoredAttachment
	modules := map[kernel.ULID]port.Module{}
	for _, azure := range []bool{false, true} {
		pairs, err := c.s.store.CloudAttached(ctx, acct, azure)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store names the read
		}
		for _, p := range pairs {
			m, ok := modules[p.Module]
			if !ok {
				if m, err = c.s.store.ByID(ctx, acct, p.Module); err != nil {
					return nil, err //nolint:wrapcheck // the store names the read
				}
				modules[p.Module] = m
			}
			out = append(out, cloudapi.ModuleStoredAttachment{Module: cloudTarget(m), Integration: p.Entity, Azure: azure})
		}
	}
	return out, nil
}

// InSpaces lists acct's modules in spaces, with their labels and worker
// pools, by ID.
func (c CloudAttachments) InSpaces(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]cloudapi.ModuleTarget, error) {
	ms, err := c.s.store.InSpaces(ctx, acct, spaces)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]cloudapi.ModuleTarget, len(ms))
	for n, m := range ms {
		out[n] = cloudTarget(m)
	}
	return out, nil
}

// AttachAzure writes a.
func (c CloudAttachments) AttachAzure(ctx context.Context, a cloudapi.ModuleAzureAttachment) error {
	return c.s.store.AttachAzure(ctx, a) //nolint:wrapcheck // the store names the write
}

// UpdateAzure sets the sides and the subscription of acct's attachment id.
func (c CloudAttachments) UpdateAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool, sub *string) (bool, error) {
	return c.s.store.UpdateAzure(ctx, acct, id, read, write, sub) //nolint:wrapcheck // the store names the write
}

// DetachAzure deletes acct's attachment id and answers it as it was.
func (c CloudAttachments) DetachAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	return c.s.store.DetachAzure(ctx, acct, id) //nolint:wrapcheck // the store names the write
}

// AzureAttachment reads acct's attachment id.
func (c CloudAttachments) AzureAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	return c.s.store.AzureAttachment(ctx, acct, id) //nolint:wrapcheck // the store names the read
}

// AzureAttachments lists the module attachments of acct's integration.
func (c CloudAttachments) AzureAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return c.s.store.AzureAttachments(ctx, acct, integration) //nolint:wrapcheck // the store names the read
}

// ModuleAzure lists the Azure attachments of acct's module.
func (c CloudAttachments) ModuleAzure(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return c.s.store.ModuleAzure(ctx, acct, module) //nolint:wrapcheck // the store names the read
}
