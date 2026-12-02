package read

import (
	"context"
	"errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/dependencies"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// ChainStore reads the edges between the runs of dependency chains;
// the runs domain's pg.Store is one.
type ChainStore interface {
	Upstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]dependencies.Link, error)
	Downstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]dependencies.Link, error)
}

// Linked is a run at the other end of one of a run's dependency edges,
// with its stack.
type Linked struct {
	dependencies.Link
	Stack stacksapi.Stack
}

// Chain is a run's place in its dependency chain: the runs it waits for,
// the runs that wait for it, and of those the ones it triggered, every
// one that did not end SKIPPED. A run on a stack the reader cannot read
// is left out.
type Chain struct {
	DependsOn, DependedOnBy, Triggered []Linked
}

// chains reads the chain of each of ids as p may read it.
func (s *Service) chains(ctx context.Context, p kernel.Principal, ids []kernel.ULID) (map[kernel.ULID]Chain, error) {
	out := map[kernel.ULID]Chain{}
	if s.d.Chains == nil {
		return out, nil
	}
	ups, err := s.d.Chains.Upstreams(ctx, p.AccountID, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	downs, err := s.d.Chains.Downstreams(ctx, p.AccountID, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	if len(ups) == 0 && len(downs) == 0 {
		return out, nil
	}
	readable := map[kernel.ULID]*stacksapi.Stack{}
	visible := func(links []dependencies.Link) ([]Linked, error) {
		out := make([]Linked, 0, len(links))
		for _, l := range links {
			st, seen := readable[l.Stack]
			if !seen {
				var err error
				if st, err = s.readable(ctx, p, l.Stack); err != nil {
					return nil, err
				}
				readable[l.Stack] = st
			}
			if st != nil {
				out = append(out, Linked{Link: l, Stack: *st})
			}
		}
		return out, nil
	}
	for _, id := range ids {
		var c Chain
		if c.DependsOn, err = visible(ups[id]); err != nil {
			return nil, err
		}
		if c.DependedOnBy, err = visible(downs[id]); err != nil {
			return nil, err
		}
		c.Triggered = make([]Linked, 0, len(c.DependedOnBy))
		for _, l := range c.DependedOnBy {
			if l.State != kernel.RunStateSkipped {
				c.Triggered = append(c.Triggered, l)
			}
		}
		out[id] = c
	}
	return out, nil
}

// readable is acct's stack id when p may read its space, nil when p may
// not or the stack is gone.
func (s *Service) readable(ctx context.Context, p kernel.Principal, id kernel.ULID) (*stacksapi.Stack, error) {
	st, err := s.d.Stacks.Get(ctx, p.AccountID, id)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return nil, nil //nolint:nilnil // a missing stack is one the reader does not see
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain names the read
	}
	ok, err := s.d.Authz.Authorize(ctx, p, accessapi.ActionSpaceRead, st.Space)
	if err != nil || !ok {
		return nil, err //nolint:wrapcheck // the authorizer names the decision
	}
	return &st, nil
}
