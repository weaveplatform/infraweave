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
	tail := plainTail{limit: maxBytes}
	for end > 0 && !tail.full() {
		from := max(0, end-pageChunks)
		page, err := r.store.Chunks(ctx, account, run, version, from, pageChunks)
		if err != nil {
			return runsapi.LogTail{}, fmt.Errorf("runs: read the %s log's index: %w", phase, err)
		}
		indexed := make(map[int64]report.Chunk, len(page))
		for _, chunk := range page {
			indexed[chunk.Seq] = chunk
		}
		for ; end > from && !tail.full(); end-- {
			text, err := r.chunk(ctx, indexed, end-1)
			if err != nil {
				return runsapi.LogTail{}, fmt.Errorf("runs: read the %s log: %w", phase, err)
			}
			tail.before(text)
		}
	}
	return tail.result(), nil
}

// longestEscape is how much of a line is read beyond the limit to find where
// an escape sequence that the limit falls in began.
const longestEscape = 4 << 10

// plainTail collects a log from its end without its escape sequences. A
// sequence ends with its line at the latest but not with its chunk, so a
// line is stripped only when its beginning has been read.
type plainTail struct {
	limit int
	// done are the stripped pieces, the last of the log first, and size
	// their length.
	done []string
	size int
	// open are the pieces of the line whose beginning is not read yet, the
	// last first, and held their length.
	open []string
	held int
}

func (t *plainTail) full() bool { return t.size > t.limit }

// before adds text, which precedes everything added so far.
func (t *plainTail) before(text string) {
	first := strings.IndexByte(text, '\n') + 1
	t.open, t.held = append(t.open, text[first:]), t.held+len(text)-first
	// A line too long to keep is stripped in pieces.
	if first > 0 || t.held > t.limit+longestEscape {
		t.strip()
	}
	if first > 0 {
		t.open, t.held = append(t.open, text[:first]), first
	}
}

func (t *plainTail) strip() {
	slices.Reverse(t.open)
	lines := strings.SplitAfter(strings.Join(t.open, ""), "\n")
	for i, line := range lines {
		body, ended := strings.CutSuffix(line, "\n")
		if lines[i] = Sanitize(body); ended {
			lines[i] += "\n"
		}
	}
	text := strings.Join(lines, "")
	t.done, t.size = append(t.done, text), t.size+len(text)
	t.open, t.held = nil, 0
}

// result is the end of what was added, never beginning inside a character.
func (t *plainTail) result() runsapi.LogTail {
	t.strip()
	slices.Reverse(t.done)
	text := strings.Join(t.done, "")
	if t.size <= t.limit {
		return runsapi.LogTail{Text: text}
	}
	text = text[t.size-t.limit:]
	for text != "" && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return runsapi.LogTail{Text: text, Cut: true}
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
