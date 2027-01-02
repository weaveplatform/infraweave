package diagnostics_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/diagnostics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
)

var errInjected = errors.New("injected")

// span is a recorded span id under parent that took seconds in state.
func span(state kernel.RunState, id, parent, name string, seconds float64, attributes map[string]any) traces.Recorded {
	s := &tracepb.Span{
		SpanId: []byte(id), ParentSpanId: []byte(parent), Name: name,
		StartTimeUnixNano: 1_000_000_000, EndTimeUnixNano: 1_000_000_000 + uint64(seconds*1e9),
	}
	for _, k := range slices.Sorted(maps.Keys(attributes)) {
		v := &commonpb.AnyValue{}
		switch a := attributes[k].(type) {
		case string:
			v.Value = &commonpb.AnyValue_StringValue{StringValue: a}
		case bool:
			v.Value = &commonpb.AnyValue_BoolValue{BoolValue: a}
		}
		s.Attributes = append(s.Attributes, &commonpb.KeyValue{Key: k, Value: v})
	}
	return traces.Recorded{Span: s, State: state}
}

func failing(r traces.Recorded, message string) traces.Recorded {
	r.Span.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: message}
	return r
}

func stateSpan(state kernel.RunState, id string, seconds float64, attributes map[string]any) traces.Recorded {
	all := map[string]any{kernel.SpanTypeAttribute: kernel.SpanTypeState}
	maps.Copy(all, attributes)
	return span(state, id, "", strings.ToLower(string(state)), seconds, all)
}

func resourceSpan(state kernel.RunState, id, parent, address string, seconds float64) traces.Recorded {
	return span(state, id, parent, "Apply resource instance changes", seconds, map[string]any{traces.ResourceAddress: address})
}

func providerSpan(id, address, version string, seconds float64) traces.Recorded {
	return span(kernel.RunStateInitializing, id, "init", "Install Provider", seconds,
		map[string]any{traces.ProviderAddress: address, traces.ProviderVersion: version})
}

const (
	aws    = "registry.opentofu.org/hashicorp/aws"
	random = "registry.opentofu.org/hashicorp/random"
)

// failedApply are the spans of a run that failed in its apply.
func failedApply() []traces.Recorded {
	const initializing, planning, applying = kernel.RunStateInitializing, kernel.RunStatePlanning, kernel.RunStateApplying
	module := map[string]any{traces.ModuleSource: "./modules/web"}
	out := []traces.Recorded{
		stateSpan(initializing, "init", 20, map[string]any{kernel.ProviderCacheAttribute: false}),
		span(initializing, "hook", "init", "before_init 1", 2, map[string]any{kernel.SpanTypeAttribute: kernel.SpanTypeHook, kernel.HookCommandAttribute: "make keys"}),
		providerSpan("p1", aws, "6.1.0", 8),
		providerSpan("p2", random, "3.7.0", 1),
		span(initializing, "m1", "init", "Install Module", 3, module),
		span(initializing, "m2", "m1", "Install Local Module", 2, module),
		span(initializing, "m3", "init", "Install Module", 4, map[string]any{traces.ModuleSource: "registry.opentofu.org/a/b/c"}),
		stateSpan(planning, "plan", 10, nil),
		failing(stateSpan(applying, "apply", 30, nil), "exit status 1"),
		resourceSpan(applying, "r0", "apply", `module.web["a.b"].aws_instance.this[0]`, 9),
		resourceSpan(applying, "r0b", "r0", `module.web["a.b"].aws_instance.this[0]`, 8),
		failing(resourceSpan(applying, "r1", "apply", "aws_vpc.main", 5), "VpcLimitExceeded: no more VPCs"),
		failing(resourceSpan(applying, "r2", "apply", `aws_vpc.other["x"]`, 1), "VpcLimitExceeded: no more VPCs"),
		resourceSpan(applying, "r3", "apply", "data.aws_ami.base", 4),
		resourceSpan(applying, "r4", "apply", "random_id.a", 3),
		resourceSpan(applying, "r5", "apply", "random_id.b", 2),
	}
	return out
}

// TestUnitRunWorkerMetrics measures a run that failed in its apply: every
// duration, the slowest five resources, what failed and with what message.
func TestUnitRunWorkerMetrics(t *testing.T) {
	t.Parallel()
	got, ok := diagnostics.Measure(failedApply())
	no := false
	want := diagnostics.Figures{
		Seconds: 60, Cached: &no,
		States: []diagnostics.State{
			{
				State: kernel.RunStateInitializing, Seconds: 20, Failed: map[string]int{},
				Hooks: []diagnostics.Hook{{Command: "make keys", Phase: "before", Seconds: 2}}, Resources: []diagnostics.Resource{},
			},
			{State: kernel.RunStatePlanning, Seconds: 10, Failed: map[string]int{}, Hooks: []diagnostics.Hook{}, Resources: []diagnostics.Resource{}},
			{
				State: kernel.RunStateApplying, Seconds: 30, Failed: map[string]int{"aws_vpc": 2}, Hooks: []diagnostics.Hook{},
				Resources: []diagnostics.Resource{
					{Address: `module.web["a.b"].aws_instance.this[0]`, Type: "aws_instance", Seconds: 9},
					{Address: "aws_vpc.main", Type: "aws_vpc", Seconds: 5, Failed: true},
					{Address: "data.aws_ami.base", Type: "aws_ami", Seconds: 4},
					{Address: "random_id.a", Type: "random_id", Seconds: 3},
					{Address: "random_id.b", Type: "random_id", Seconds: 2},
				},
				Errors: []diagnostics.Error{
					{Message: "VpcLimitExceeded: no more VPCs", Resource: "aws_vpc.main"},
					{Message: "VpcLimitExceeded: no more VPCs", Resource: `aws_vpc.other["x"]`},
				},
			},
		},
		Providers: []diagnostics.Provider{{Address: aws, Versions: []string{"6.1.0"}, Seconds: 8}, {Address: random, Versions: []string{"3.7.0"}, Seconds: 1}},
		Modules:   []diagnostics.Module{{Source: "registry.opentofu.org/a/b/c", Seconds: 4}, {Source: "./modules/web", Seconds: 3}},
	}
	if !ok || !reflect.DeepEqual(got, want) {
		a, _ := json.MarshalIndent(got, "", " ")
		b, _ := json.MarshalIndent(want, "", " ")
		t.Errorf("Measure = %v\n%s\nwant\n%s", ok, a, b)
	}
	if got.Modules[0].Local() || !got.Modules[1].Local() {
		t.Error("only the module of a path is local")
	}
}

// TestUnitStateErrorWithoutAResource keeps the state's own message, cut to a
// length, when no resource of it failed.
func TestUnitStateErrorWithoutAResource(t *testing.T) {
	t.Parallel()
	got, ok := diagnostics.Measure([]traces.Recorded{
		failing(stateSpan(kernel.RunStatePlanning, "plan", 3, nil), strings.Repeat("é", 5000)),
		span(kernel.RunStateReady, "other", "", "outside any measured state", 9, nil),
	})
	if !ok || got.Seconds != 3 || len(got.States) != 1 || len(got.States[0].Errors) != 1 {
		t.Fatalf("Measure = %+v, %v", got, ok)
	}
	if e := got.States[0].Errors[0]; e.Resource != "" || e.Message != strings.Repeat("é", 4096)+"…" {
		t.Errorf("the state's error names %q and has %d bytes", e.Resource, len(e.Message))
	}
	if _, ok := diagnostics.Measure(nil); ok {
		t.Error("a run without spans was measured")
	}
}

// fake is a store of one run and a source of its spans.
type fake struct {
	run      lifecycle.Run
	history  []lifecycle.Step
	spans    []traces.Recorded
	p95      map[string]float64
	last     *diagnostics.Figures
	measured *diagnostics.Figures
	days     []int
	recorded *diagnostics.Record
	fail     string
}

func (f *fake) failing(call string) error {
	if f.fail == call {
		return errInjected
	}
	return nil
}

func (f *fake) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (lifecycle.Run, error) {
	if id != f.run.ID {
		return lifecycle.Run{}, read.ErrNotFound
	}
	return f.run, f.failing("get")
}

func (f *fake) Histories(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]lifecycle.Step, error) {
	return map[kernel.ULID][]lifecycle.Step{f.run.ID: f.history}, f.failing("histories")
}

func (f *fake) Measured(context.Context, kernel.AccountID, kernel.ULID) (*diagnostics.Figures, error) {
	return f.measured, f.failing("measured")
}

func (f *fake) LastMeasured(context.Context, lifecycle.Run) (*diagnostics.Figures, error) {
	return f.last, f.failing("last")
}

func (f *fake) Compare(_ context.Context, _ lifecycle.Run, days int) (diagnostics.Comparison, error) {
	f.days = append(f.days, days)
	return diagnostics.Comparison{Days: days, Runs: 4, P95: f.p95}, f.failing("compare")
}

func (f *fake) RecordMeasured(_ context.Context, _ lifecycle.Run, r diagnostics.Record) error {
	f.recorded = &r
	return f.failing("record")
}

func (f *fake) Load(context.Context, kernel.AccountID, kernel.ULID) ([]traces.Recorded, error) {
	return f.spans, f.failing("load")
}

func (f *fake) service() *diagnostics.Service {
	return diagnostics.New(diagnostics.Deps{Store: f, Spans: f})
}

func (f *fake) handle(t *testing.T) error {
	t.Helper()
	payload, err := json.Marshal(lifecycle.Measure{Run: f.run.ID})
	if err != nil {
		t.Fatal(err)
	}
	return f.service().Handle(t.Context(), queue.Job{Payload: payload, Account: f.run.Account.ULID}) //nolint:wrapcheck // the error under test
}

// ended is a run on a private pool that ended in state with spans.
func ended(state kernel.RunState, spans ...traces.Recorded) *fake {
	pool := kernel.NewULID()
	return &fake{
		run:   lifecycle.Run{ID: kernel.NewULID(), Account: kernel.NewAccountID(), State: state, WorkerPool: &pool},
		spans: spans,
	}
}

func finished(seconds float64, more ...traces.Recorded) *fake {
	return ended(kernel.RunStateFinished, append([]traces.Recorded{
		stateSpan(kernel.RunStateInitializing, "init", 5, map[string]any{kernel.ProviderCacheAttribute: false}),
		stateSpan(kernel.RunStateApplying, "apply", seconds, nil),
	}, more...)...)
}

// TestUnitDiagnosis says how a run went and what stands out in it, against
// the 95th percentiles of its stack's recent runs.
func TestUnitDiagnosis(t *testing.T) {
	t.Parallel()
	usual := map[string]float64{"run": 15, "state INITIALIZING": 5, "state APPLYING": 10, "provider " + aws: 2}
	before := &diagnostics.Figures{Providers: []diagnostics.Provider{{Address: aws, Versions: []string{"6.0.0"}}, {Address: random, Versions: []string{"3.7.0"}}}}
	public := finished(10, providerSpan("p", aws, "6.0.0", 30))
	public.run.WorkerPool = nil
	for name, c := range map[string]struct {
		f        *fake
		p95      map[string]float64
		last     *diagnostics.Figures
		category read.OutcomeCategory
		findings []read.FindingType
	}{
		"a usual run":                         {f: finished(10), p95: usual, category: read.OutcomeHealthy},
		"three times the 95th percentile":     {f: finished(40), p95: usual, category: read.OutcomeSlow, findings: []read.FindingType{read.FindingSlowState}},
		"three times as long, but by seconds": {f: finished(6), p95: map[string]float64{"run": 3, "state APPLYING": 2}, category: read.OutcomeHealthy},
		"too few runs to compare with":        {f: finished(4000), category: read.OutcomeHealthy},
		"a failed run":                        {f: ended(kernel.RunStateFailed, failedApply()...), category: read.OutcomeFailed},
		"a stopped run":                       {f: ended(kernel.RunStateStopped, failedApply()...), category: read.OutcomeInterrupted},
		"a discarded run":                     {f: ended(kernel.RunStateDiscarded, failedApply()...), category: read.OutcomeInterrupted},
		"a provider at another version": {
			f: finished(10, providerSpan("p", aws, "6.1.0", 1), providerSpan("q", random, "3.7.0", 1)), last: before,
			category: read.OutcomeFinished, findings: []read.FindingType{read.FindingProviderChange},
		},
		"a provider at two versions": {
			f:        finished(10, providerSpan("p", aws, "6.1.0", 1), providerSpan("q", aws, "6.0.0", 1)),
			category: read.OutcomeFinished, findings: []read.FindingType{read.FindingProviderConflict},
		},
		"a provider from two registries": {
			f:        finished(10, providerSpan("p", aws, "6.1.0", 1), providerSpan("q", "registry.terraform.io/hashicorp/aws", "6.1.0", 1)),
			category: read.OutcomeFinished, findings: []read.FindingType{read.FindingProviderDuplicate},
		},
		"a slow install without a cache": {
			f: finished(10, providerSpan("p", aws, "6.0.0", 30)), p95: usual,
			category: read.OutcomeFinished, findings: []read.FindingType{read.FindingSlowInstall},
		},
		"a slow install on a public worker": {f: public, p95: usual, category: read.OutcomeHealthy},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c.f.p95, c.f.last = c.p95, c.last
			if err := c.f.handle(t); err != nil || c.f.recorded == nil || c.f.recorded.Figures == nil {
				t.Fatalf("Handle = %v, recorded %+v", err, c.f.recorded)
			}
			d := c.f.recorded.Diagnosis
			found := make([]read.FindingType, 0, len(d.Findings))
			for _, f := range d.Findings {
				found = append(found, f.Type)
				if f.Title == "" || f.Description == "" || f.Recommendation == "" || f.Severity == read.SeverityNone {
					t.Errorf("an incomplete finding: %+v", f)
				}
			}
			if d.Category != c.category || !slices.Equal(found, c.findings) || !d.Measured {
				t.Errorf("%s with %v, want %s with %v", d.Category, found, c.category, c.findings)
			}
		})
	}
}

// TestUnitMeasureJobs records a run without spans as such, compares no
// module's run, drops the job of a run that is gone, and fails on each
// failed call so that the queue tries again.
func TestUnitMeasureJobs(t *testing.T) {
	t.Parallel()
	empty := ended(kernel.RunStateFinished)
	if err := empty.handle(t); err != nil || empty.recorded == nil || empty.recorded.Figures != nil || empty.days != nil {
		t.Errorf("a run without spans: %v, recorded %+v", err, empty.recorded)
	}
	module := finished(10)
	module.run.Module = &runsapi.Module{}
	if err := module.handle(t); err != nil || module.recorded.Figures == nil || module.days != nil {
		t.Errorf("a module's run: %v, compared over %v", err, module.days)
	}
	gone := finished(10)
	payload, _ := json.Marshal(lifecycle.Measure{Run: kernel.NewULID()})
	if err := gone.service().Handle(t.Context(), queue.Job{Payload: payload}); err != nil || gone.recorded != nil {
		t.Errorf("a run that is gone: %v, recorded %+v", err, gone.recorded)
	}
	if err := gone.service().Handle(t.Context(), queue.Job{Payload: []byte("{")}); err == nil {
		t.Error("a payload that isn't JSON was taken")
	}
	for _, call := range []string{"get", "load", "compare", "last", "record"} {
		f := finished(10)
		f.fail = call
		if err := f.handle(t); !errors.Is(err, errInjected) {
			t.Errorf("a failed %s = %v", call, err)
		}
	}
}

// TestUnitMetricsBesideTheStack reads a failed run's figures beside the 95th
// percentiles there are, with the state it failed in, and the states only
// the stack's other runs went through.
func TestUnitMetricsBesideTheStack(t *testing.T) {
	t.Parallel()
	f := ended(kernel.RunStateFailed)
	figures, _ := diagnostics.Measure(failedApply())
	f.measured = &figures
	f.p95 = map[string]float64{"state APPLYING": 10, "state PLANNING": 20, "state DESTROYING": 7}
	f.history = []lifecycle.Step{{State: kernel.RunStatePlanning}, {State: kernel.RunStateApplying}, {State: kernel.RunStateFailed}}
	p := kernel.Principal{AccountID: f.run.Account}
	got, err := f.service().Metrics(t.Context(), p, f.run.ID.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.days, []int{30}) || got.Comparison.Runs != 4 || got.Comparison.Days != 30 {
		t.Errorf("compared over %v: %+v", f.days, got.Comparison)
	}
	if d := got.Duration; d.Seconds == nil || *d.Seconds != 60 || d.P95 != nil || d.Ratio != nil || d.Severity != "" {
		t.Errorf("the run's duration without a percentile = %+v", d)
	}
	type row struct {
		state     kernel.RunState
		ratio     float64
		severity  read.Severity
		failed    bool
		resources bool
	}
	rows := make([]row, 0, len(got.States))
	for _, s := range got.States {
		r := row{state: s.State.State, severity: s.Duration.Severity, failed: s.FailedRun, resources: s.Resources()}
		if s.Duration.Ratio != nil {
			r.ratio = *s.Duration.Ratio
		}
		rows = append(rows, r)
	}
	want := []row{
		{state: kernel.RunStateInitializing},
		{state: kernel.RunStatePlanning, ratio: 0.5, severity: read.SeverityNone, resources: true},
		{state: kernel.RunStateApplying, ratio: 3, severity: read.SeverityMajor, failed: true, resources: true},
		{state: kernel.RunStateDestroying, resources: true},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("states = %+v, want %+v", rows, want)
	}
	if d := got.States[3].Duration; d.Seconds != nil || d.P95 == nil || *d.P95 != 7 {
		t.Errorf("a state only other runs went through = %+v", d)
	}
	if want := []diagnostics.FailedGroup{{State: kernel.RunStateApplying, Type: "aws_vpc", Count: 2}}; !slices.Equal(got.Failed, want) {
		t.Errorf("failed = %+v, want %+v", got.Failed, want)
	}
}

// TestUnitMetricsRefusals refuses a window out of range and answers a run
// that is unknown or has no figures apart from a failed read.
func TestUnitMetricsRefusals(t *testing.T) {
	t.Parallel()
	f := finished(10)
	p := kernel.Principal{AccountID: f.run.Account}
	s := f.service()
	for _, days := range []int32{0, -1, 91} {
		_, err := s.Metrics(t.Context(), p, f.run.ID.String(), &days)
		if in, ok := errors.AsType[*kernel.Invalid](err); !ok || in.Errors[0].Pointer != "/comparisonWindowDays" {
			t.Errorf("a window of %d days = %v", days, err)
		}
	}
	for _, id := range []string{"no-ulid", kernel.NewULID().String()} {
		if _, err := s.Metrics(t.Context(), p, id, nil); !errors.Is(err, read.ErrNotFound) {
			t.Errorf("run %s = %v", id, err)
		}
	}
	if _, err := s.Metrics(t.Context(), p, f.run.ID.String(), nil); !errors.Is(err, diagnostics.ErrNoMetrics) {
		t.Errorf("a run without figures = %v", err)
	}
	f.measured = &diagnostics.Figures{}
	for _, call := range []string{"get", "measured", "compare", "histories"} {
		f.fail = call
		if _, err := s.Metrics(t.Context(), p, f.run.ID.String(), nil); !errors.Is(err, errInjected) {
			t.Errorf("a failed %s = %v", call, err)
		}
	}
	f.fail = ""
	days := int32(90)
	f.run.Module, f.days = &runsapi.Module{}, nil
	if m, err := s.Metrics(t.Context(), p, f.run.ID.String(), &days); err != nil || f.days != nil || m.Comparison.Days != 90 {
		t.Errorf("a module's run = %+v, %v, compared over %v", m.Comparison, err, f.days)
	}
}
