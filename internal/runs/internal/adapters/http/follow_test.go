package http

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
)

// finishedRun is a run that planned, wrote one chunk and finished.
type finishedRun struct {
	logs.Store
	logs.Objects
	run lifecycle.Run
}

var entered = time.Unix(1_800_000_000, 0)

func (f finishedRun) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (lifecycle.Run, error) {
	if id != f.run.ID {
		return lifecycle.Run{}, read.ErrNotFound
	}
	return f.run, nil
}

func (finishedRun) StateAt(_ context.Context, _ kernel.AccountID, _ kernel.ULID, version int64) (kernel.RunState, error) {
	return map[int64]kernel.RunState{1: kernel.RunStatePlanning, 2: kernel.RunStateFinished}[version], nil
}

func (finishedRun) After(_ context.Context, _ kernel.AccountID, _ kernel.ULID, version int64) (logs.Transition, bool, error) {
	states := []kernel.RunState{kernel.RunStatePlanning, kernel.RunStateFinished}
	if version >= 2 {
		return logs.Transition{}, false, nil
	}
	return logs.Transition{Version: version + 1, State: states[version], At: entered}, true, nil
}

func (finishedRun) Chunks(_ context.Context, _ kernel.AccountID, _ kernel.ULID, version, from int64, _ int) ([]report.Chunk, error) {
	if version != 1 || from > 0 {
		return nil, nil
	}
	return []report.Chunk{{Version: 1, State: kernel.RunStatePlanning, Key: "chunk", FirstAt: entered, LastAt: entered}}, nil
}

func (finishedRun) Extent(_ context.Context, _ kernel.AccountID, _ kernel.ULID, version, _ int64) (logs.Extent, error) {
	return logs.Extent{Chunks: 2 - version}, nil
}

func (finishedRun) Open(context.Context, objectstore.Name, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("\x1b[1mplan\x1b[0m\n")), nil
}

// TestUnitFollowerReadsARunByItsTokens checks each step of a run's log, that
// a line's token is the one runLogs reads on with, and the tokens it refuses.
func TestUnitFollowerReadsARunByItsTokens(t *testing.T) {
	acct := kernel.NewAccountID()
	r := finishedRun{run: lifecycle.Run{Account: acct, ID: kernel.NewULID(), State: kernel.RunStateFinished, Version: 2}}
	id := r.run.ID.String()
	f := NewFollower(logs.New(logs.Deps{Store: r, Objects: r}))
	first, err := f.Follow(t.Context(), acct, id, "", true)
	if err != nil || first.Entered == nil || first.Entered.State != kernel.RunStatePlanning || first.Entered.Version != 1 || !first.Entered.At.Equal(entered) {
		t.Fatalf("first: %+v, %v", first, err)
	}
	lines, err := f.Follow(t.Context(), acct, id, first.Token, true)
	if err != nil || lines.Lines == nil || lines.Lines.State != kernel.RunStatePlanning || !lines.Lines.Finished ||
		len(lines.Lines.Lines) != 1 || lines.Lines.Lines[0] != (struct {
		Message string
		At      time.Time
	}{"plan", entered}) {
		t.Fatalf("lines: %+v, %v", lines, err)
	}
	c, err := page.Decode[position](logsList, lines.Token)
	if err != nil || c.ID != id || c.Key != (position{State: kernel.RunStatePlanning, Version: 1, Seq: 1}) {
		t.Errorf("the lines' token is %+v, %v", c, err)
	}
	last, err := f.Follow(t.Context(), acct, id, lines.Token, true)
	if err != nil || last.Entered == nil || last.Entered.State != kernel.RunStateFinished {
		t.Fatalf("last: %+v, %v", last, err)
	}
	if end, err := f.Follow(t.Context(), acct, id, last.Token, true); err != nil || !end.Ended {
		t.Errorf("end: %+v, %v", end, err)
	}

	elsewhere, _ := page.Encode(logsList, kernel.Cursor[position]{Key: position{State: kernel.RunStateApplying, Version: 1}, ID: id})
	for name, c := range map[string]struct {
		run, token string
		status     int
	}{
		"garbage":              {id, "garbage", 400},
		"another run's token":  {kernel.NewULID().String(), first.Token, 400},
		"a state it never had": {id, elsewhere, 400},
		"an unknown run":       {kernel.NewULID().String(), "", 404},
	} {
		_, err := f.Follow(t.Context(), acct, c.run, c.token, false)
		if p, ok := errors.AsType[*problem.Error](err); !ok || p.Problem.Status != c.status {
			t.Errorf("%s: %v, want %d", name, err, c.status)
		}
	}
}
