package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
)

// ErrNoMetrics reports a run without figures.
var ErrNoMetrics = errors.New("runs: the run has no worker metrics")

// The window of days a run is compared over.
const (
	DefaultDays = 30
	maxDays     = 90
)

// Record is what is kept of a run that was measured: no figures when it had
// no spans.
type Record struct {
	Figures   *Figures
	Diagnosis read.Diagnosis
}

// Store reads runs and keeps their figures.
type Store interface {
	// Get reads acct's run id; read.ErrNotFound when acct lacks it.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (lifecycle.Run, error)
	// Histories reads the transitions of acct's runs, oldest first.
	Histories(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]lifecycle.Step, error)
	// Measured reads the figures of acct's run; nil when it has none.
	Measured(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (*Figures, error)
	// LastMeasured reads the figures of the newest measured tracked run of
	// run's stack created before it; nil when there is none.
	LastMeasured(ctx context.Context, run lifecycle.Run) (*Figures, error)
	// Compare counts the finished tracked runs of run's stack created in
	// the days before it that measured an apply, and reads the 95th
	// percentile of each duration at least RequiredRuns of them have.
	Compare(ctx context.Context, run lifecycle.Run, days int) (Comparison, error)
	// RecordMeasured keeps r as run's, in place of any kept before. It keeps
	// nothing of a run that is gone or whose logs were deleted.
	RecordMeasured(ctx context.Context, run lifecycle.Run, r Record) error
}

// Spans reads what a run's worker recorded; *traces.Service is one.
type Spans interface {
	Load(ctx context.Context, acct kernel.AccountID, run kernel.ULID) ([]traces.Recorded, error)
}

// Deps are what the diagnostics read and write through.
type Deps struct {
	Store Store
	Spans Spans
}

// Service measures runs and answers their figures.
type Service struct{ d Deps }

// New returns the service over d.
func New(d Deps) *Service { return &Service{d: d} }

// Handle measures the run a lifecycle.MeasureKind job names.
func (s *Service) Handle(ctx context.Context, j queue.Job) error {
	var m lifecycle.Measure
	if err := json.Unmarshal(j.Payload, &m); err != nil {
		//nolint:wrapcheck // marks it
		return queue.Permanent(fmt.Errorf("runs: %s %d: %w", j.Kind, j.ID, err))
	}
	run, err := s.d.Store.Get(ctx, kernel.AccountID{ULID: j.Account}, m.Run)
	if errors.Is(err, read.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	spans, err := s.d.Spans.Load(ctx, run.Account, run.ID)
	if err != nil {
		return err //nolint:wrapcheck // traces names the read
	}
	var out Record
	if f, ok := Measure(spans); ok {
		c, last, err := s.compare(ctx, run)
		if err != nil {
			return err
		}
		out = Record{Figures: &f, Diagnosis: diagnose(run.State, f, c, last, run.WorkerPool != nil)}
	}
	return s.d.Store.RecordMeasured(ctx, run, out) //nolint:wrapcheck // the store names the write
}

// compare reads what run is judged against, nothing for a module's run.
func (s *Service) compare(ctx context.Context, run lifecycle.Run) (Comparison, *Figures, error) {
	if run.Module != nil {
		return Comparison{Days: DefaultDays}, nil, nil
	}
	c, err := s.d.Store.Compare(ctx, run, DefaultDays)
	if err != nil {
		return Comparison{}, nil, err //nolint:wrapcheck // the store names the read
	}
	last, err := s.d.Store.LastMeasured(ctx, run)
	return c, last, err //nolint:wrapcheck // as above
}

// Duration is a measured duration beside the stack's. Seconds is nil for a
// state only the stack's other runs measured, and P95 when too few did.
type Duration struct {
	Seconds, P95 *float64
	// Ratio and Severity are set when both of them are.
	Ratio    *float64
	Severity read.Severity
}

// Measurement is one state of Metrics.
type Measurement struct {
	State
	Duration Duration
	// FailedRun is whether the run ended because this state failed.
	FailedRun bool
}

// Resources reports whether the state works on resources.
func (m Measurement) Resources() bool { return m.State.State != kernel.RunStateInitializing }

// FailedGroup counts the resources of one type that failed in one state.
type FailedGroup struct {
	State kernel.RunState
	Type  string
	Count int
}

// Metrics are a run's figures beside those of its stack.
type Metrics struct {
	Duration   Duration
	States     []Measurement
	Failed     []FailedGroup
	Providers  []Provider
	Modules    []Module
	Comparison Comparison
}

// Metrics reads run raw's figures beside those of its stack's runs in the
// days before it, DefaultDays when days is nil.
func (s *Service) Metrics(ctx context.Context, p kernel.Principal, raw string, days *int32) (Metrics, error) {
	window := DefaultDays
	if days != nil {
		window = int(*days)
	}
	if window < 1 || window > maxDays {
		return Metrics{}, &kernel.Invalid{
			Detail: "The comparison window is not one a run is compared over.",
			Errors: []kernel.FieldError{{
				Pointer: "/comparisonWindowDays", Reason: kernel.ReasonRule,
				Message: fmt.Sprintf("The comparisonWindowDays field takes 1 to %d days.", maxDays),
			}},
		}
	}
	id, err := kernel.ParseULID(raw)
	if err != nil {
		return Metrics{}, fmt.Errorf("%w: %q", read.ErrNotFound, raw)
	}
	run, err := s.d.Store.Get(ctx, p.AccountID, id)
	if err != nil {
		return Metrics{}, err //nolint:wrapcheck // the store names the read
	}
	f, err := s.d.Store.Measured(ctx, p.AccountID, id)
	if err != nil {
		return Metrics{}, err //nolint:wrapcheck // as above
	}
	if f == nil {
		return Metrics{}, ErrNoMetrics
	}
	c := Comparison{Days: window}
	if run.Module == nil {
		if c, err = s.d.Store.Compare(ctx, run, window); err != nil {
			return Metrics{}, err //nolint:wrapcheck // as above
		}
	}
	histories, err := s.d.Store.Histories(ctx, p.AccountID, []kernel.ULID{id})
	if err != nil {
		return Metrics{}, err //nolint:wrapcheck // as above
	}
	return metrics(run, histories[id], *f, c), nil
}

func metrics(run lifecycle.Run, history []lifecycle.Step, f Figures, c Comparison) Metrics {
	out := Metrics{
		Duration: c.beside(whole, &f.Seconds), Providers: f.Providers[:min(len(f.Providers), slowest)],
		Modules: f.Modules, Comparison: c,
	}
	in := read.FailedIn(run, history)
	for _, name := range measured {
		m := Measurement{State: State{State: name}, FailedRun: in == name}
		var seconds *float64
		if i := slices.IndexFunc(f.States, func(s State) bool { return s.State == name }); i >= 0 {
			m.State = f.States[i]
			seconds = &m.Seconds
		}
		m.Duration = c.beside(stateKey(name), seconds)
		if seconds == nil && m.Duration.P95 == nil {
			continue
		}
		for _, kind := range m.kinds() {
			out.Failed = append(out.Failed, FailedGroup{State: name, Type: kind, Count: m.Failed[kind]})
		}
		out.States = append(out.States, m)
	}
	return out
}

// beside is a duration of seconds, nil when the run has none, beside c's.
func (c Comparison) beside(name string, seconds *float64) Duration {
	out := Duration{Seconds: seconds}
	p95, ok := c.P95[name]
	if !ok {
		return out
	}
	out.P95 = &p95
	if seconds == nil {
		return out
	}
	if p95 > 0 {
		ratio := *seconds / p95
		out.Ratio = &ratio
	}
	out.Severity = read.SeverityNone
	if c.slow(name, *seconds) {
		out.Severity = read.SeverityMajor
	}
	return out
}

// Since is when the window of days before a run created at begins.
func Since(at time.Time, days int) time.Time { return at.Add(-time.Duration(days) * 24 * time.Hour) }
