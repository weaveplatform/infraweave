package logs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
)

// PhaseStore finds a phase's log and pages its chunks in the caller's
// transaction.
type PhaseStore interface {
	// Phase is the state version at which account's run last entered state,
	// through included, and how many chunks its log has; version 0 when it
	// did not or its logs were deleted.
	Phase(ctx context.Context, account kernel.AccountID, run kernel.ULID, state kernel.RunState, through int64) (version, chunks int64, err error)
	Chunks(ctx context.Context, account kernel.AccountID, run kernel.ULID, version, from int64, limit int) ([]report.Chunk, error)
}

// PhaseReader reads the end of a phase's log. It reads chunks from the
// last one back until it has enough, so a long log costs no more than a
// short one.
type PhaseReader struct {
	store   PhaseStore
	objects PlanningObjects
}

// NewPhaseReader reads the index in store and the chunks in objects.
func NewPhaseReader(store PhaseStore, objects PlanningObjects) *PhaseReader {
	return &PhaseReader{store: store, objects: objects}
}

// PhaseLog implements runsapi.PhaseLogs.
func (r *PhaseReader) PhaseLog(ctx context.Context, account kernel.AccountID, run kernel.ULID, phase kernel.RunState, through int64, maxBytes int) (runsapi.LogTail, error) {
	if maxBytes <= 0 || maxBytes > runsapi.MaxPlanningLogBytes {
		return runsapi.LogTail{}, runsapi.ErrPlanningLogInput
	}
	version, end, err := r.store.Phase(ctx, account, run, phase, through)
	if err != nil {
		return runsapi.LogTail{}, fmt.Errorf("runs: find the %s log: %w", phase, err)
	}
	var parts []string
	size := 0
	for end > 0 && size <= maxBytes {
		from := max(0, end-pageChunks)
		page, err := r.store.Chunks(ctx, account, run, version, from, pageChunks)
		if err != nil {
			return runsapi.LogTail{}, fmt.Errorf("runs: read the %s log's index: %w", phase, err)
		}
		indexed := make(map[int64]report.Chunk, len(page))
		for _, chunk := range page {
			indexed[chunk.Seq] = chunk
		}
		for ; end > from && size <= maxBytes; end-- {
			text, err := r.chunk(ctx, indexed, end-1)
			if err != nil {
				return runsapi.LogTail{}, fmt.Errorf("runs: read the %s log: %w", phase, err)
			}
			parts, size = append(parts, text), size+len(text)
		}
	}
	slices.Reverse(parts)
	text := strings.Join(parts, "")
	if size <= maxBytes {
		return runsapi.LogTail{Text: text}, nil
	}
	text = text[size-maxBytes:]
	for text != "" && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return runsapi.LogTail{Text: text, Cut: true}, nil
}

// chunk is the text of the chunk seq, Missing for one that cannot be read
// again.
func (r *PhaseReader) chunk(ctx context.Context, indexed map[int64]report.Chunk, seq int64) (string, error) {
	const missing = Missing + "\n"
	chunk, ok := indexed[seq]
	if !ok || chunk.Lost {
		return missing, nil
	}
	stream, err := r.objects.Open(ctx, objectstore.RunLogs, chunk.Key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return missing, nil
	}
	if err != nil {
		return "", err //nolint:wrapcheck // the caller names the log
	}
	raw, err := io.ReadAll(stream)
	return string(raw), errors.Join(err, stream.Close())
}

var _ runsapi.PhaseLogs = (*PhaseReader)(nil)
