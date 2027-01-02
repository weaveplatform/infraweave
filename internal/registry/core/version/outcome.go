package version

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Outcomes hears of each version that leaves PENDING.
type Outcomes interface {
	// Settled is told of v, in the transaction that moved it to the state
	// it has; an error undoes the move.
	Settled(ctx context.Context, v Version) error
}

// settled moves v out of PENDING to st and tells the service's outcomes.
// It is the one way out of PENDING, so a version has one outcome: one that
// is no longer PENDING, or no longer there, stays as it is and is told of
// no more.
func (s *Service) settled(ctx context.Context, v Version, st State) error {
	moved, err := s.store.SetVersionState(ctx, v.Account, v.Module, v.ID, st)
	if err != nil || !moved {
		return err //nolint:wrapcheck // the store names the write
	}
	if s.outcomes == nil {
		return fmt.Errorf("%w: nothing hears of version %s's outcome", kernel.ErrUnavailable, v.ID)
	}
	v.State = st
	return s.outcomes.Settled(ctx, v) //nolint:wrapcheck // the outcomes name their writes
}
