package trace_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/trace"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// decoded is a snapshot line's JSON.
func decoded(t *testing.T, line string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSuffix(line, "\n"), trace.Prefix)), &out); err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	return out
}

func TestUnitASnapshotOfCRLFAndLFTracesMatchesItsGolden(t *testing.T) {
	golden, err := repofiles.Read(t, "internal/devtools/lab/trace/testdata/parity.golden")
	if err != nil {
		t.Fatal(err)
	}
	if got := trace.Take(filepath.Join("testdata", "parity")).Line(); got != string(golden) {
		t.Errorf("snapshot:\n%s\nwant:\n%s", got, golden)
	}
}

func TestUnitMissingTraceDoesNotClaimCompletion(t *testing.T) {
	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "absent")} {
		if got := trace.Take(dir).Line(); got != trace.Prefix+`{"traces": [], "phase": "waiting-for-progress"}`+"\n" {
			t.Errorf("%s: %q", dir, got)
		}
	}
}

func TestUnitPartialWriteRetainsLastCompleteBoundaryWithoutPrivateFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, trace.File)
	write(t, path, `{"event": "step_end", "scenario": "real plan", "step": 3, "request": "credential-sentinel", "error": "private-error"}`+
		"\n"+`{"request":"partial-secret`)
	line := trace.Take(dir).Line()
	got := decoded(t, line)["traces"].([]any)[0].(map[string]any)
	if got["event"] != "step_end" || got["step"] != float64(3) {
		t.Errorf("trace = %v", got)
	}
	for _, private := range []string{"credential-sentinel", "private-error", "partial-secret"} {
		if strings.Contains(line, private) {
			t.Errorf("%q leaked: %s", private, line)
		}
	}
	write(t, path, `{"event": "suite_end", "exitCode": 1}`+"\n")
	if got := decoded(t, trace.Take(dir).Line())["traces"].([]any)[0].(map[string]any); got["exitCode"] != float64(1) {
		t.Errorf("trace = %v", got)
	}
}

func TestUnitReportsTheRealFileAndBoundsValues(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "capture-replays", trace.File),
		`{"event": "scenario_start", "scenario": "`+strings.Repeat("x", 10000)+`", "uri": {"secret": "nested-private"}}`+"\n")
	line := trace.Take(dir).Line()
	got := decoded(t, line)["traces"].([]any)[0].(map[string]any)
	if got["file"] != "capture-replays/progress.jsonl" || len(got["scenario"].(string)) != trace.MaxRunes {
		t.Errorf("trace = %v", got)
	}
	if strings.Contains(line, "nested-private") {
		t.Errorf("a nested value leaked: %s", line)
	}
}

func TestUnitReadsOnlyTheTailAndTheFirstTraces(t *testing.T) {
	dir := t.TempDir()
	head := `{"event": "only-in-the-head"}` + "\n"
	write(t, filepath.Join(dir, trace.File), head+strings.Repeat(" ", trace.TailBytes)+"\n")
	if got := trace.Take(dir); len(got.Traces) != 0 {
		t.Errorf("a record before the tail counted: %+v", got)
	}
	for i := range trace.MaxTraces + 2 {
		write(t, filepath.Join(dir, "d"+string(rune('a'+i)), trace.File), `{"step": 1}`)
	}
	got := trace.Take(dir)
	if len(got.Traces) != trace.MaxTraces || got.Traces[0].File != "da/progress.jsonl" {
		t.Errorf("traces = %+v", got.Traces)
	}
}

// stopAfter cancels its context on the nth line written.
type stopAfter struct {
	n      int
	lines  []string
	cancel context.CancelFunc
}

func (s *stopAfter) Write(p []byte) (int, error) {
	s.lines = append(s.lines, string(p))
	if len(s.lines) == s.n {
		s.cancel()
	}
	return len(p), nil
}

func TestUnitWatchPrintsUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	out := &stopAfter{n: 2, cancel: cancel}
	if err := trace.Watch(ctx, t.TempDir(), out, time.Millisecond, false); err != nil || len(out.lines) != 2 {
		t.Errorf("Watch = %v after %d lines", err, len(out.lines))
	}
	once := &stopAfter{n: 0, cancel: func() {}}
	if err := trace.Watch(t.Context(), t.TempDir(), once, time.Hour, true); err != nil || len(once.lines) != 1 {
		t.Errorf("Watch once = %v after %d lines", err, len(once.lines))
	}
	if err := trace.Watch(t.Context(), t.TempDir(), failing{}, time.Hour, true); err == nil {
		t.Error("a failed write passed")
	}
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, os.ErrClosed }
