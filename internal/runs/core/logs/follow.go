package logs

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrPlace reports a place in no state the run entered.
var ErrPlace = errors.New("runs: the place is not in this run's log")

// done is the chunk of a place after a state's log that was deleted, which
// has no last chunk to count from.
const done = math.MaxInt64

// Place is where a follower is in a run's whole log: the state it reads, by
// its state version, and the chunk it reads next. The zero Place is before the
// first state.
type Place struct {
	State   kernel.RunState
	Version int64
	Seq     int64
}

// Transition is a state the run entered.
type Transition struct {
	Version int64
	State   kernel.RunState
	At      time.Time
}

// Step is what comes next in a run's log: the state the run entered, or lines
// of the state it reads, or the log's end. None is set while the run has
// logged nothing more. Next is the place after it.
type Step struct {
	Next    Place
	Entered *Transition
	Page    *Page
	Ended   bool
}

// Follow reads one step of p's run raw's log after at. A follower that calls
// it from each step's Next gets every state the run enters, in order, and in
// each what Page reads of it. An ongoing step without anything is to be asked
// for again once a chunk is indexed or the run changes.
func (s *Service) Follow(ctx context.Context, p kernel.Principal, raw string, at Place, sanitize bool) (Step, error) {
	run, err := s.get(ctx, p.AccountID, raw)
	if err != nil {
		return Step{}, err
	}
	if at.Version != 0 && at.Seq != done {
		pg, err := s.Page(ctx, p, raw, Query{State: at.State, Version: &at.Version, From: at.Seq, Sanitize: sanitize})
		switch {
		case err != nil:
			return Step{}, err
		case !pg.Exists:
			return Step{}, ErrPlace
		case pg.Deleted:
			return Step{Next: Place{at.State, at.Version, done}, Page: &pg}, nil
		case pg.Next > at.Seq:
			return Step{Next: Place{at.State, at.Version, pg.Next}, Page: &pg}, nil
		case pg.Ongoing && !run.State.Terminal():
			return Step{Next: at}, nil
		}
	}
	next, ok, err := s.d.Store.After(ctx, run.Account, run.ID, at.Version)
	switch {
	case err != nil:
		return Step{}, err //nolint:wrapcheck // the store names the read
	case ok:
		return Step{Next: Place{next.State, next.Version, 0}, Entered: &next}, nil
	}
	// The run was read before the transitions, so in its last state it has
	// entered no later one.
	return Step{Next: at, Ended: run.State.Terminal() && run.Version == at.Version}, nil
}
