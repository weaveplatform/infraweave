package pg_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/diagnostics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// applied are the figures of a run whose apply took seconds.
func applied(seconds float64) *diagnostics.Figures {
	return &diagnostics.Figures{
		Seconds: seconds + 5,
		States: []diagnostics.State{
			{State: kernel.RunStatePlanning, Seconds: 5},
			{State: kernel.RunStateApplying, Seconds: seconds, Errors: []diagnostics.Error{{Message: "it failed"}}},
		},
	}
}

// measured inserts a run of w's stack created at created and records f as
// its figures.
func (w *world) measured(t *testing.T, typ kernel.RunType, state kernel.RunState, created time.Time, f *diagnostics.Figures) lifecycle.Run {
	t.Helper()
	run, err := w.store.Get(t.Context(), w.acct, w.aged(t, typ, state, created, created))
	if err != nil {
		t.Fatal(err)
	}
	record := diagnostics.Record{Figures: f}
	if f != nil {
		record.Diagnosis = read.Diagnosis{Measured: true, Category: read.OutcomeHealthy, Findings: []read.Finding{}}
	}
	if err := w.store.RecordMeasured(t.Context(), run, record); err != nil {
		t.Fatal(err)
	}
	return run
}

// TestAccCompareRuns compares a run only with the finished tracked runs of
// its stack that applied within the days before it, and reads a percentile
// once three of them measured the duration.
func TestAccCompareRuns(t *testing.T) {
	w := newWorld(t)
	const tracked, finished = kernel.RunTypeTracked, kernel.RunStateFinished
	day := 24 * time.Hour
	at := func(ago time.Duration) time.Time { return w.now.Add(-ago) }
	w.measured(t, tracked, finished, at(40*day), applied(1000))
	w.measured(t, tracked, finished, at(3*day), applied(10))
	w.measured(t, tracked, finished, at(2*day), applied(20))
	w.measured(t, tracked, kernel.RunStateFailed, at(day), applied(1000))
	w.measured(t, kernel.RunTypeProposed, finished, at(day), applied(1000))
	w.measured(t, tracked, finished, at(day), nil)
	planned := &diagnostics.Figures{Seconds: 1000, States: []diagnostics.State{{State: kernel.RunStatePlanning, Seconds: 1000}}}
	w.measured(t, tracked, finished, at(day), planned)
	run := w.measured(t, tracked, finished, w.now, applied(1000))
	w.measured(t, tracked, finished, w.now.Add(time.Hour), applied(1000))

	got, err := w.store.Compare(t.Context(), run, 30)
	if want := (diagnostics.Comparison{Days: 30, Runs: 2, P95: map[string]float64{}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("two runs = %+v, %v; want %+v", got, err, want)
	}
	w.measured(t, tracked, finished, at(day), applied(30))
	got, err = w.store.Compare(t.Context(), run, 30)
	want := diagnostics.Comparison{Days: 30, Runs: 3, P95: map[string]float64{"run": 34, "state PLANNING": 5, "state APPLYING": 29}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("three runs = %+v, %v; want %+v", got, err, want)
	}
	if got, err = w.store.Compare(t.Context(), run, 90); err != nil || got.Runs != 4 {
		t.Errorf("over 90 days = %+v, %v; want 4 runs", got, err)
	}
}

// TestAccRunFigures keeps a run's figures and its diagnosis, in place of
// those before, finds those of the stack's last tracked run, and deletes
// all but the durations with the run's logs, after which none are kept.
func TestAccRunFigures(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	figures := func(run lifecycle.Run) *diagnostics.Figures {
		t.Helper()
		f, err := w.store.Measured(ctx, w.acct, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	earlier := w.measured(t, kernel.RunTypeTracked, kernel.RunStateFinished, w.now, applied(10))
	w.measured(t, kernel.RunTypeProposed, kernel.RunStateFinished, w.now, applied(11))
	w.measured(t, kernel.RunTypeTracked, kernel.RunStateFinished, w.now, nil)
	run := w.measured(t, kernel.RunTypeTracked, kernel.RunStateFailed, w.now, nil)
	if f := figures(run); f != nil {
		t.Errorf("a run without spans has the figures %+v", f)
	}
	diagnosis := read.Diagnosis{Measured: true, Category: read.OutcomeFailed, Findings: []read.Finding{{Type: read.FindingSlowState, Severity: read.SeverityMajor, Title: "Slow"}}}
	if err := w.store.RecordMeasured(ctx, run, diagnostics.Record{Figures: applied(12), Diagnosis: diagnosis}); err != nil {
		t.Fatal(err)
	}
	if f := figures(run); !reflect.DeepEqual(f, applied(12)) {
		t.Errorf("figures = %+v", f)
	}
	if f, err := w.store.LastMeasured(ctx, run); err != nil || !reflect.DeepEqual(f, applied(10)) {
		t.Errorf("the last tracked run's figures = %+v, %v", f, err)
	}
	if f, err := w.store.LastMeasured(ctx, earlier); err != nil || f != nil {
		t.Errorf("figures before the first run = %+v, %v", f, err)
	}
	diagnoses := func() read.Diagnosis {
		t.Helper()
		all, err := w.store.Diagnoses(ctx, w.acct, []kernel.ULID{run.ID, kernel.NewULID()})
		if err != nil || len(all) != 1 {
			t.Fatalf("Diagnoses = %+v, %v", all, err)
		}
		return all[run.ID]
	}
	if got := diagnoses(); !reflect.DeepEqual(got, diagnosis) {
		t.Errorf("diagnosis = %+v, want %+v", got, diagnosis)
	}

	if _, err := w.store.DeleteLogs(ctx, run, w.now); err != nil {
		t.Fatal(err)
	}
	if f, d := figures(run), diagnoses(); f != nil || d.Measured || d.Category != "" || len(d.Findings) != 0 {
		t.Errorf("after the logs' deletion: %+v, %+v", f, d)
	}
	var kept bool
	if err := w.db.QueryRow(ctx, `SELECT durations ? 'run' FROM run_measurements WHERE run_id = $1`, run.ID).Scan(&kept); err != nil || !kept {
		t.Errorf("the durations were kept: %v, %v", kept, err)
	}
	if err := w.store.RecordMeasured(ctx, run, diagnostics.Record{Figures: applied(12), Diagnosis: diagnosis}); err != nil || figures(run) != nil {
		t.Errorf("figures kept after the logs' deletion: %+v, %v", figures(run), err)
	}
	if got := w.read(t, run.ID); got.LogsDeletedAt == nil {
		t.Error("the run's logs aren't marked deleted")
	}

	gone, cancel := context.WithCancel(ctx)
	cancel()
	for name, call := range map[string]func() error{
		"Diagnoses":      func() error { _, err := w.store.Diagnoses(gone, w.acct, nil); return err },
		"Measured":       func() error { _, err := w.store.Measured(gone, w.acct, run.ID); return err },
		"Compare":        func() error { _, err := w.store.Compare(gone, run, 30); return err },
		"RecordMeasured": func() error { return w.store.RecordMeasured(gone, run, diagnostics.Record{}) },
	} {
		if err := call(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s = %v", name, err)
		}
	}
}
