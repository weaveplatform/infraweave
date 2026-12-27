package module

import (
	"context"
	"errors"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// PolicyAttachments is the registry's side of the policies domain's
// policyapi.ModuleAttachments: it keeps the rows the policies domain
// decides, in the transaction that domain carries.
type PolicyAttachments struct{ s *Service }

var _ policyapi.ModuleAttachments = PolicyAttachments{}

// PolicyAttachments is the service as a policyapi.ModuleAttachments.
func (s *Service) PolicyAttachments() PolicyAttachments { return PolicyAttachments{s} }

// policyTarget is m as a policy attachment reads it.
func policyTarget(m port.Module) policyapi.Module {
	return policyapi.Module{
		ID: m.ID, Slug: m.Slug, Name: m.Name, Space: m.Space, Labels: slices.Clone(m.Labels),
	}
}

// Target reads acct's module slug, holding it for the caller's
// transaction so no move or delete passes an attachment being made.
func (p PolicyAttachments) Target(ctx context.Context, acct kernel.AccountID, slug string) (policyapi.Module, error) {
	m, err := p.s.store.BySlug(ctx, acct, slug, port.Share)
	if errors.Is(err, port.ErrNotFound) {
		return policyapi.Module{}, policyapi.ErrNoModule
	}
	return policyTarget(m), err //nolint:wrapcheck // the store names the read
}

// TargetByID reads acct's module id.
func (p PolicyAttachments) TargetByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.Module, error) {
	m, err := p.s.store.ByID(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return policyapi.Module{}, policyapi.ErrNoModule
	}
	return policyTarget(m), err //nolint:wrapcheck // the store names the read
}

// AttachPolicy writes a, or makes the attachment its policy already has
// to its module one by hand.
func (p PolicyAttachments) AttachPolicy(ctx context.Context, a policyapi.ModulePolicyAttachment) error {
	return p.s.store.AttachPolicy(ctx, a) //nolint:wrapcheck // the store names the write
}

// DetachPolicy deletes acct's attachment id and answers it as it was.
func (p PolicyAttachments) DetachPolicy(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	return p.s.store.DetachPolicy(ctx, acct, id) //nolint:wrapcheck // the store names the write
}

// PolicyAttachment reads acct's attachment id.
func (p PolicyAttachments) PolicyAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	return p.s.store.PolicyAttachment(ctx, acct, id) //nolint:wrapcheck // the store names the read
}

// PolicyAttachments lists the module attachments of acct's policies.
func (p PolicyAttachments) PolicyAttachments(ctx context.Context, acct kernel.AccountID, policies ...kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return p.s.store.PolicyAttachments(ctx, acct, policies...) //nolint:wrapcheck // the store names the read
}

// ModulePolicies lists the policy attachments of acct's module.
func (p PolicyAttachments) ModulePolicies(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return p.s.store.ModulePolicies(ctx, acct, module) //nolint:wrapcheck // the store names the read
}

// Labelled lists acct's modules in spaces, with their labels, by ID.
func (p PolicyAttachments) Labelled(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]policyapi.Module, error) {
	ms, err := p.s.store.InSpaces(ctx, acct, spaces)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]policyapi.Module, len(ms))
	for i, m := range ms {
		out[i] = policyTarget(m)
	}
	return out, nil
}

// Policies reads acct's module id's policy attachments, for the module's
// view.
func (s *Service) Policies(ctx context.Context, acct kernel.AccountID, m port.Module) (policyapi.Module, []policyapi.ModulePolicyAttachment, error) {
	as, err := s.store.ModulePolicies(ctx, acct, m.ID)
	return policyTarget(m), as, err //nolint:wrapcheck // the store names the read
}

// PolicyDeleted deletes every module attachment of acct's policy.
func (p PolicyAttachments) PolicyDeleted(ctx context.Context, acct kernel.AccountID, policy kernel.ULID) error {
	return p.s.store.PolicyDeleted(ctx, acct, policy) //nolint:wrapcheck // the store names the write
}
