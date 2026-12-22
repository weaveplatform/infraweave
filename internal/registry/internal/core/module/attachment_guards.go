package module

import (
	"context"
	"fmt"
	"strings"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Guard is a domain's say in a module's move: the configuration domain's
// configapi.ModuleGuard, the policies domain's policyapi.ModuleGuard and
// the cloud domain's cloudapi.ModuleGuard are each one.
type Guard interface {
	LostOnMove(ctx context.Context, acct kernel.AccountID, module, to kernel.ULID) ([]string, error)
}

// Guard binds the guards a module's move asks, which internal/app
// constructs before the registry and hands it after.
func (s *Service) Guard(guards ...Guard) { s.guards = guards }

// moving refuses moving m to the space to when a guard names what it
// would cut off, each by its kind and name.
func (s *Service) moving(ctx context.Context, m port.Module, to kernel.ULID) error {
	var reasons []string
	for _, g := range s.guards {
		lost, err := g.LostOnMove(ctx, m.Account, m.ID, to)
		if err != nil {
			return err //nolint:wrapcheck // each domain names its read
		}
		for _, l := range lost {
			reasons = append(reasons, fmt.Sprintf("module %s would no longer reach %s", m.Slug, l))
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	inv := &kernel.Invalid{Detail: "The move is refused: " + strings.Join(reasons, "; ") + "."}
	for _, r := range reasons {
		inv.Errors = append(inv.Errors, kernel.FieldError{
			Pointer: "/space", Reason: kernel.ReasonRule,
			Message: strings.ToUpper(r[:1]) + r[1:] + ".",
		})
	}
	return inv
}

// handAttached are acct's attachments made by hand, contexts or, with
// policies, policies, each with the module it attaches to.
func (s *Service) handAttached(ctx context.Context, acct kernel.AccountID, policies bool) ([]port.Pair, map[kernel.ULID]port.Module, error) {
	pairs, err := s.store.HandAttached(ctx, acct, policies)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	modules := map[kernel.ULID]port.Module{}
	for _, p := range pairs {
		if _, ok := modules[p.Module]; ok {
			continue
		}
		m, err := s.store.ByID(ctx, acct, p.Module)
		if err != nil {
			return nil, nil, err //nolint:wrapcheck // the store names the read
		}
		modules[p.Module] = m
	}
	return pairs, modules, nil
}

// HandAttached lists every context attachment of acct's modules made by
// hand.
func (c ContextAttachments) HandAttached(ctx context.Context, acct kernel.AccountID) ([]configapi.ModuleHandAttachment, error) {
	pairs, modules, err := c.s.handAttached(ctx, acct, false)
	if err != nil {
		return nil, err
	}
	out := make([]configapi.ModuleHandAttachment, len(pairs))
	for i, p := range pairs {
		out[i] = configapi.ModuleHandAttachment{Module: target(modules[p.Module]), Entity: p.Entity}
	}
	return out, nil
}

// HandAttached lists every policy attachment of acct's modules made by
// hand.
func (p PolicyAttachments) HandAttached(ctx context.Context, acct kernel.AccountID) ([]policyapi.ModuleHandAttachment, error) {
	pairs, modules, err := p.s.handAttached(ctx, acct, true)
	if err != nil {
		return nil, err
	}
	out := make([]policyapi.ModuleHandAttachment, len(pairs))
	for i, pair := range pairs {
		out[i] = policyapi.ModuleHandAttachment{Module: policyTarget(modules[pair.Module]), Entity: pair.Entity}
	}
	return out, nil
}
