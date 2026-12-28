package api

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// LogLine is a logged line and when the worker began the chunk that holds it.
type LogLine struct {
	Message string
	At      time.Time
}

// LogState is a state the run entered.
type LogState struct {
	State   kernel.RunState
	Version int64
	At      time.Time
}

// LogLines are lines of the state State. Finished says that the state has no
// more, Expired that lines these would hold are no longer kept, and Deleted
// that they were deleted on demand.
type LogLines struct {
	State                      kernel.RunState
	Version                    int64
	Lines                      []LogLine
	Finished, Expired, Deleted bool
}

// LogStep is what comes next in a run's log: a state it entered, or lines, or
// its end. None is set while the run has logged nothing more. Token goes on
// after it, and for lines is the token of the runLogs operation too.
type LogStep struct {
	Token   string
	Entered *LogState
	Lines   *LogLines
	Ended   bool
}

// LogFollower reads a run's whole log step by step.
type LogFollower interface {
	// Follow reads the step after token, the log's first when it is empty. A
	// token of another run's log is refused as invalid-cursor. The caller has
	// decided SPACE_READ on the run's stack's space.
	Follow(ctx context.Context, account kernel.AccountID, run, token string, sanitize bool) (LogStep, error)
}
