package policy

import (
	"context"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// ModuleGuard is the domain's say in the registry's module moves.
type ModuleGuard struct{ s *Service }

var _ policyapi.ModuleGuard = ModuleGuard{}

// ModuleGuard is the service as a policyapi.ModuleGuard.
func (s *Service) ModuleGuard() ModuleGuard { return ModuleGuard{s} }

// LostOnMove names each policy attached to acct's module by hand that the
// space to would not reach, as "policy <name>", by name. An automatic
// attachment follows the move instead.
func (g ModuleGuard) LostOnMove(ctx context.Context, acct kernel.AccountID, module, to kernel.ULID) ([]string, error) {
	s := g.s
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.ModulePolicies(ctx, acct, module)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	var ids []kernel.ULID
	for _, a := range all {
		if !a.Auto {
			ids = append(ids, a.Policy)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.deps.Store.ByIDs(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	tree, err := s.deps.Spaces.Tree(ctx, acct)
	if err != nil {
		return nil, fmt.Errorf("policies: read module move reach: %w", err)
	}
	var lost []string
	for _, row := range rows {
		if !reachable(tree, to, row.Space) {
			lost = append(lost, "policy "+row.Name)
		}
	}
	slices.Sort(lost)
	return lost, nil
}

// modulesLostOnChange names each module whose policy attached by hand
// tree, the proposed space tree, would leave out of its reach.
func (s *Service) modulesLostOnChange(ctx context.Context, acct kernel.AccountID, tree []accessapi.SpaceNode) ([]string, error) {
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.HandAttached(ctx, acct)
	if err != nil || len(all) == 0 {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	ids := make([]kernel.ULID, len(all))
	for i, a := range all {
		ids[i] = a.Entity
	}
	rows, err := s.deps.Store.ByIDs(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	var lost []string
	for _, a := range all {
		if p, ok := rows[a.Entity]; ok && !reachable(tree, a.Module.Space, p.Space) {
			lost = append(lost, fmt.Sprintf("module %s would no longer reach policy %s", a.Module.Slug, p.Name))
		}
	}
	return lost, nil
}

// modulesLosing refuses moving p to space when a module attached to it by
// hand could no longer reach it, naming the module.
func (s *Service) modulesLosing(ctx context.Context, p Policy, space kernel.ULID) error {
	if s.modules == nil {
		return nil
	}
	all, err := s.modules.PolicyAttachments(ctx, p.Account, p.ID)
	if err != nil {
		return err //nolint:wrapcheck // the registry names the read
	}
	tree, err := s.deps.Spaces.Tree(ctx, p.Account)
	if err != nil {
		return fmt.Errorf("policies: read policy move reach: %w", err)
	}
	for _, a := range all {
		if a.Auto {
			continue
		}
		m, err := s.modules.TargetByID(ctx, p.Account, a.Module)
		if err != nil {
			return fmt.Errorf("policies: read policy move module: %w", err)
		}
		if !reachable(tree, m.Space, space) {
			return &kernel.Invalid{Detail: fmt.Sprintf("The move is refused: module %s would no longer reach policy %s.", m.Slug, p.Name)}
		}
	}
	return nil
}
