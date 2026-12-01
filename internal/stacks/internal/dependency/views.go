package dependency

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// View is a stack's place in the graph as the stack view shows it: the
// dependencies it has, those on it, and every dependency reachable from
// it in either direction.
type View struct {
	DependsOn    []stacksapi.Dependency
	DependedOnBy []stacksapi.Dependency
	FullGraph    []stacksapi.Dependency
}

// Views are the views of p's account's stacks ids, each holding only the
// dependencies whose both stacks p may read. A stack in no dependency is
// left out, and its transitive graph is read only for a stack in one.
func (s *Service) Views(ctx context.Context, p kernel.Principal, ids []kernel.ULID) (map[kernel.ULID]View, error) {
	on, err := s.store.DependsOn(ctx, p.AccountID, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	by, err := s.store.DependedOnBy(ctx, p.AccountID, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	checks := newReads(s, p)
	out := map[kernel.ULID]View{}
	for _, id := range ids {
		if len(on[id]) == 0 && len(by[id]) == 0 {
			continue
		}
		up, err := s.store.Upstream(ctx, p.AccountID, []kernel.ULID{id})
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		down, err := s.store.Downstream(ctx, p.AccountID, []kernel.ULID{id})
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		var v View
		for _, l := range []struct {
			to   *[]stacksapi.Dependency
			from []stacksapi.Dependency
		}{{&v.DependsOn, on[id]}, {&v.DependedOnBy, by[id]}, {&v.FullGraph, append(up, down...)}} {
			if *l.to, err = checks.visible(ctx, l.from); err != nil {
				return nil, err
			}
		}
		out[id] = v
	}
	return out, nil
}

// visible are those of ds whose both stacks the caller may read, never
// nil.
func (r *reads) visible(ctx context.Context, ds []stacksapi.Dependency) ([]stacksapi.Dependency, error) {
	out := make([]stacksapi.Dependency, 0, len(ds))
	for _, d := range ds {
		ok, err := r.both(ctx, d)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, d)
		}
	}
	return out, nil
}
