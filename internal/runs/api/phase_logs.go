package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// LogTail is the end of a log, as the worker masked and stored it but
// without its terminal escape sequences. Cut says that the log is longer
// than what was asked for.
type LogTail struct {
	Text string
	Cut  bool
}

// PhaseLogs reads the end of the log a run wrote in one of its states.
type PhaseLogs interface {
	// PhaseLog is up to maxBytes, at most MaxPlanningLogBytes, of the end of
	// what account's run logged when it was last in phase, not counting
	// what it entered after its transition through. maxBytes counts the text
	// without its escape sequences, and the text begins inside neither a
	// character nor an escape sequence. A run that was not in phase by then, or whose logs were
	// deleted, has an empty log.
	PhaseLog(ctx context.Context, account kernel.AccountID, run kernel.ULID, phase kernel.RunState, through int64, maxBytes int) (LogTail, error)
}
