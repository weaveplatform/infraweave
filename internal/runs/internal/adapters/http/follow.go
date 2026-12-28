package http

import (
	"context"
	"errors"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
)

// Follower is runsapi.LogFollower over the logs service. Its tokens are
// runLogs' own, so a client goes on by polling with the last it was given.
type Follower struct{ logs *logs.Service }

var _ runsapi.LogFollower = Follower{}

// NewFollower returns a follower of the runs of svc.
func NewFollower(svc *logs.Service) Follower { return Follower{logs: svc} }

// Follow implements runsapi.LogFollower.
func (f Follower) Follow(ctx context.Context, account kernel.AccountID, run, token string, sanitize bool) (runsapi.LogStep, error) {
	var at logs.Place
	if token != "" {
		c, err := page.Decode[position](logsList, token)
		if err != nil {
			return runsapi.LogStep{}, err //nolint:wrapcheck // a problem, answered as it is
		}
		if !strings.EqualFold(c.ID, run) {
			return runsapi.LogStep{}, foreignToken()
		}
		at = logs.Place{State: c.Key.State, Version: c.Key.Version, Seq: c.Key.Seq}
	}
	step, err := f.logs.Follow(ctx, kernel.Principal{AccountID: account}, run, at, sanitize)
	if errors.Is(err, logs.ErrPlace) {
		return runsapi.LogStep{}, foreignToken()
	}
	if err != nil {
		return runsapi.LogStep{}, runError(err, "", run)
	}
	out := runsapi.LogStep{Ended: step.Ended}
	if out.Token, err = page.Encode(logsList, kernel.Cursor[position]{
		Key: position{State: step.Next.State, Version: step.Next.Version, Seq: step.Next.Seq}, ID: run,
	}); err != nil {
		return runsapi.LogStep{}, err //nolint:wrapcheck // names the cursor
	}
	if e := step.Entered; e != nil {
		out.Entered = &runsapi.LogState{State: e.State, Version: e.Version, At: e.At}
	}
	if pg := step.Page; pg != nil {
		out.Lines = &runsapi.LogLines{
			State: at.State, Version: pg.Version, Lines: make([]runsapi.LogLine, len(pg.Lines)),
			Finished: pg.Finished(), Expired: pg.Expired, Deleted: pg.Deleted,
		}
		for i, l := range pg.Lines {
			out.Lines.Lines[i] = runsapi.LogLine{Message: l.Message, At: l.At}
		}
	}
	return out, nil
}

func foreignToken() error {
	//nolint:wrapcheck // a problem, answered as it is
	return problem.InvalidCursor.Error("The token belongs to another run's log.")
}
