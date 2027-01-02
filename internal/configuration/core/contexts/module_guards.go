package contexts

import (
	"context"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ModuleGuard is the domain's say in the registry's module moves.
type ModuleGuard struct{ s *Service }

var _ configapi.ModuleGuard = ModuleGuard{}

// ModuleGuard is the service as a configapi.ModuleGuard.
func (s *Service) ModuleGuard() ModuleGuard { return ModuleGuard{s} }

// LostOnMove names each context attached to acct's module by hand that
// the space to would not reach, as "context <slug>", by slug. An
// automatic attachment follows the move instead.
func (g ModuleGuard) LostOnMove(ctx context.Context, acct kernel.AccountID, module, to kernel.ULID) ([]string, error) {
	s := g.s
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.ModuleContexts(ctx, acct, module)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	var ids []kernel.ULID
	for _, a := range all {
		if !a.Auto {
			ids = append(ids, a.Context)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	contexts, err := s.store.ByIDs(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	nodes, err := s.spaces.Tree(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	reach := Reach(index(nodes), to)
	var lost []string
	for _, c := range contexts {
		if !slices.Contains(reach, c.Space) {
			lost = append(lost, "context "+c.Slug)
		}
	}
	slices.Sort(lost)
	return lost, nil
}

// modulesLostOnMove lists each module in the spaces m moves whose context
// attached by hand m would cut off, as SpaceGuard.LostOnMove lists a
// stack's.
func (s *Service) modulesLostOnMove(ctx context.Context, m accessapi.SpaceMove, before, after Tree) ([]accessapi.LostReach, error) {
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.HandAttached(ctx, m.Account)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	moved := append([]kernel.ULID{m.Space}, m.Subtree...)
	var inside []configapi.ModuleHandAttachment
	var ids []kernel.ULID
	for _, a := range all {
		if slices.Contains(moved, a.Module.Space) {
			inside = append(inside, a)
			ids = append(ids, a.Entity)
		}
	}
	if len(inside) == 0 {
		return nil, nil
	}
	contexts, err := s.store.ByIDs(ctx, m.Account, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	var lost []accessapi.LostReach
	for _, a := range inside {
		c, ok := contexts[a.Entity]
		if ok && slices.Contains(Reach(before, a.Module.Space), c.Space) &&
			!slices.Contains(Reach(after, a.Module.Space), c.Space) {
			lost = append(lost, accessapi.LostReach{Stack: a.Module.Slug, Entity: "context " + c.Slug, Module: true})
		}
	}
	return lost, nil
}

// modulesLosing names each module attached to c by hand that could no
// longer reach c in space, by slug.
func (s *Service) modulesLosing(ctx context.Context, c Context, space kernel.ULID, t Tree) ([]string, error) {
	if s.modules == nil {
		return nil, nil
	}
	all, err := s.modules.ContextAttachments(ctx, c.Account, c.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	var lost []string
	for _, a := range all {
		if a.Auto {
			continue
		}
		m, err := s.modules.TargetByID(ctx, c.Account, a.Module)
		if err != nil {
			return nil, fmt.Errorf("configuration: read module %s: %w", a.Module, err)
		}
		if !slices.Contains(Reach(t, m.Space), space) {
			lost = append(lost, m.Slug)
		}
	}
	slices.Sort(lost)
	return lost, nil
}
