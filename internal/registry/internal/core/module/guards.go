package module

import (
	"context"
	"maps"
	"slices"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// SpaceGuard is the registry's say in the access domain's space deletes
// and moves.
type SpaceGuard struct{ s *Service }

var _ accessapi.SpaceGuard = SpaceGuard{}

// SpaceGuard is the service as an accessapi.SpaceGuard.
func (s *Service) SpaceGuard() SpaceGuard { return SpaceGuard{s} }

// SpaceInUse reports whether a module or a Terraform provider lives in
// space, which refuses its deletion.
func (g SpaceGuard) SpaceInUse(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	return g.s.store.InSpace(ctx, acct, space) //nolint:wrapcheck // the store names the read
}

// LostOnMove lists each module in the moved spaces whose worker pool its
// space reaches today and would not once m is made. A move changes the
// ancestors of the spaces it moves alone, so only a module in one of them
// can lose its pool.
func (g SpaceGuard) LostOnMove(ctx context.Context, m accessapi.SpaceMove) ([]accessapi.LostReach, error) {
	s := g.s
	moved := append([]kernel.ULID{m.Space}, m.Subtree...)
	modules, err := s.store.Pooled(ctx, m.Account, moved)
	if err != nil || len(modules) == 0 || s.metadata == nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	nodes, err := s.spaces.Tree(ctx, m.Account)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	before := make(map[kernel.ULID]accessapi.SpaceNode, len(nodes))
	for _, n := range nodes {
		before[n.ID] = n
	}
	after := maps.Clone(before)
	if n, ok := after[m.Space]; ok && len(m.To) > 0 {
		n.Parent = m.To[0]
		after[m.Space] = n
	}
	var lost []accessapi.LostReach
	for _, mod := range modules {
		pool, err := s.metadata.PoolMetadata(ctx, m.Account, *mod.WorkerPool)
		if err != nil {
			return nil, err //nolint:wrapcheck // the workers domain names the read
		}
		if slices.Contains(reach(before, mod.Space), pool.Space) &&
			!slices.Contains(reach(after, mod.Space), pool.Space) {
			lost = append(lost, accessapi.LostReach{
				Stack: mod.Slug, Entity: "worker pool " + pool.Name, Module: true,
			})
		}
	}
	slices.SortFunc(lost, func(a, b accessapi.LostReach) int { return strings.Compare(a.Stack, b.Stack) })
	return lost, nil
}

// reach is the spaces whose worker pools a module in space may use: space,
// then each ancestor reached through an unbroken chain of spaces that
// inherit their parent's entities.
func reach(t map[kernel.ULID]accessapi.SpaceNode, space kernel.ULID) []kernel.ULID {
	out := []kernel.ULID{space}
	for x := t[space]; x.Inherit && !x.Parent.IsZero(); x = t[x.Parent] {
		out = append(out, x.Parent)
	}
	return out
}

// Purge deletes the deleted account acct's modules, batch rows at a
// time; a purge stopped part way keeps what it deleted, and running it
// again finishes.
func (s *Service) Purge(ctx context.Context, acct kernel.AccountID, batch int) error {
	for {
		done, err := s.store.Purge(ctx, acct, batch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}
