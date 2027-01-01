package read

import (
	"context"
	"fmt"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// Trace is the object of the spans recorded in one state of a run.
type Trace struct {
	State kernel.RunState
	Key   string
}

// TraceStatus says how complete a run's spans are.
type TraceStatus string

const (
	// TracesNotEligible is a run that ended without reaching a worker.
	TracesNotEligible TraceStatus = "NOT_ELIGIBLE"
	// TracesProcessing is a run that waits for its first worker.
	TracesProcessing TraceStatus = "PROCESSING"
	// TracesPartial is a run that reached a worker and has not ended.
	TracesPartial TraceStatus = "PARTIAL_DATA_AVAILABLE"
	// TracesAvailable is a run that ended and whose spans are stored.
	TracesAvailable TraceStatus = "AVAILABLE"
	// TracesUnavailable is a run that ended and has no spans stored: its
	// worker uploaded none, or they expired or were deleted.
	TracesUnavailable TraceStatus = "UNAVAILABLE"
)

// TraceStatusOf is how complete the spans of r are, whose transitions are
// history; stored is whether the store still holds them.
func TraceStatusOf(r lifecycle.Run, history []lifecycle.Step, stored bool) TraceStatus {
	reached := slices.ContainsFunc(history, func(st lifecycle.Step) bool { return st.State == kernel.RunStatePreparing })
	switch ended := r.State.Terminal(); {
	case ended && !reached:
		return TracesNotEligible
	case ended && stored:
		return TracesAvailable
	case ended:
		return TracesUnavailable
	case reached:
		return TracesPartial
	}
	return TracesProcessing
}

// traced is the trace status of each of acct's runs, at most a page of them.
func (s *Service) traced(ctx context.Context, acct kernel.AccountID, runs []lifecycle.Run, histories map[kernel.ULID][]lifecycle.Step) (map[kernel.ULID]TraceStatus, error) {
	var ended []kernel.ULID
	for _, r := range runs {
		if r.State.Terminal() {
			ended = append(ended, r.ID)
		}
	}
	kept, err := s.stored(ctx, acct, ended)
	if err != nil {
		return nil, err
	}
	out := make(map[kernel.ULID]TraceStatus, len(runs))
	for _, r := range runs {
		out[r.ID] = TraceStatusOf(r, histories[r.ID], kept[r.ID])
	}
	return out, nil
}

// stored are those of acct's runs whose spans the store holds.
func (s *Service) stored(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]bool, error) {
	out := map[kernel.ULID]bool{}
	if len(runs) == 0 || s.d.Objects == nil {
		return out, nil
	}
	recorded, err := s.d.Store.Traces(ctx, acct, runs)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	// A run's last object expires after its others, so it alone is asked for.
	last := make(map[kernel.ULID]string, len(recorded))
	keys := make([]string, 0, len(recorded))
	for run, traces := range recorded {
		last[run] = traces[len(traces)-1].Key
		keys = append(keys, last[run])
	}
	if len(keys) == 0 {
		return out, nil
	}
	kept, err := s.d.Objects.AvailableBatch(ctx, objectstore.RunObservability, keys, s.now())
	if err != nil {
		return nil, fmt.Errorf("runs: read whether the runs' spans expired: %w", err)
	}
	for run, key := range last {
		out[run] = kept[key]
	}
	return out, nil
}
