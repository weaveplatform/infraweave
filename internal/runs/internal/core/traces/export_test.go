package traces_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
)

// exported is a stored run whose trace is written as a file. The call named
// in fail fails.
type exported struct {
	stored
	fail string
	// deleted is when a caller deleted the logs while the file was written.
	deleted *time.Time
	gone    bool
	// taken is a key an earlier attempt holds, which live says it committed.
	taken, live bool

	file     []byte
	recorded []report.Artifact
	calls    []string
}

func (s *exported) does(call string) error {
	s.calls = append(s.calls, call)
	if s.fail == call {
		return errInjected
	}
	return nil
}

func (s *exported) Lock(context.Context, kernel.AccountID, kernel.ULID) (lifecycle.Run, error) {
	if s.gone {
		return lifecycle.Run{}, lifecycle.ErrNotFound
	}
	run := s.run
	run.LogsDeletedAt = s.deleted
	return run, s.does("lock")
}

func (s *exported) Record(_ context.Context, _ lifecycle.Run, a report.Artifact) error {
	s.recorded = append(s.recorded, a)
	return s.does("record")
}

func (s *exported) Put(_ context.Context, _ objectstore.Name, _ string, r io.Reader, size int64) (objectstore.Object, error) {
	if s.taken {
		return objectstore.Object{}, blobs.ErrKeyInUse
	}
	if err := s.does("put"); err != nil {
		return objectstore.Object{}, err
	}
	b, err := io.ReadAll(r)
	if err == nil && int64(len(b)) != size {
		err = objectstore.ErrSize
	}
	s.file = b
	return objectstore.Object{}, err //nolint:wrapcheck // the error under test
}

func (s *exported) Live(context.Context, objectstore.Name, string) (bool, error) {
	return s.live, s.does("live")
}

func (s *exported) Commit(context.Context, objectstore.Name, string) error { return s.does("commit") }

func (s *exported) Delete(context.Context, objectstore.Name, string) error { return s.does("delete") }

func (s *exported) CompleteTx(context.Context, queue.Job) error { return s.does("complete") }

func (s *exported) SignGet(_ context.Context, _ objectstore.Name, key string) (objectstore.Signed, error) {
	if err := s.does("sign"); err != nil {
		return objectstore.Signed{}, err
	}
	if s.file == nil {
		return objectstore.Signed{}, objectstore.ErrNotFound
	}
	return objectstore.Signed{URL: "https://objects.test/" + key}, nil
}

type beginner struct{}

func (beginner) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return nopTx{}, nil }

type nopTx struct{ pgx.Tx }

func (nopTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (nopTx) Commit(context.Context) error   { return nil }
func (nopTx) Rollback(context.Context) error { return nil }

func ended(objects map[string][]byte) *exported {
	s := &exported{stored: stored{objects: objects, run: lifecycle.Run{
		Account: kernel.NewAccountID(), ID: kernel.NewULID(), State: kernel.RunStateFinished, Version: 9,
	}}}
	for key := range objects {
		s.traces = append(s.traces, read.Trace{State: kernel.RunStatePlanning, Key: key})
	}
	return s
}

func exporting(s *exported) *traces.Service {
	return traces.New(traces.Deps{DB: beginner{}, Store: s, Objects: s, Jobs: s})
}

func exportOf(t *testing.T, s *exported) error {
	t.Helper()
	payload, err := json.Marshal(lifecycle.ExportTrace{Run: s.run.ID})
	if err != nil {
		t.Fatal(err)
	}
	return exporting(s).Export(t.Context(), queue.Job{Account: s.run.Account.ULID, Payload: payload}) //nolint:wrapcheck // the error under test
}

func TestUnitExportWritesAJaegerFile(t *testing.T) {
	list := &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{text("in")}}}}
	resource := func(name string) *resourcepb.Resource {
		return &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: text(name)}, {Key: "os", Value: text("linux")}}}
	}
	body, err := proto.Marshal(&tracepb.TracesData{ResourceSpans: []*tracepb.ResourceSpans{
		{Resource: resource("infraweave-runner"), ScopeSpans: []*tracepb.ScopeSpans{{Scope: &commonpb.InstrumentationScope{Name: "runner"}, Spans: []*tracepb.Span{
			{
				TraceId: []byte{1}, SpanId: []byte{2}, Name: "run", StartTimeUnixNano: 5_000_001_999, EndTimeUnixNano: 7_000_001_999,
				Status: &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
			},
			{
				TraceId: []byte{1}, SpanId: []byte{3}, ParentSpanId: []byte{2}, Name: "plan", Kind: tracepb.Span_SPAN_KIND_CLIENT,
				StartTimeUnixNano: 6e9, EndTimeUnixNano: 65e8,
				Status: &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "it failed"},
				Attributes: []*commonpb.KeyValue{
					{Key: "s", Value: text("one")},
					{Key: "b", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}}},
					{Key: "i", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 7}}},
					{Key: "f", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: 1.5}}},
					{Key: "x", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte("x")}}},
					{Key: "l", Value: list},
					{Key: "n"},
				},
				Events: []*tracepb.Span_Event{
					{Name: "exception", TimeUnixNano: 61e8, Attributes: []*commonpb.KeyValue{{Key: "a", Value: text("b")}}},
					{Name: "unused", TimeUnixNano: 62e8, Attributes: []*commonpb.KeyValue{{Key: "event", Value: text("own")}}},
				},
				Links: []*tracepb.Span_Link{{TraceId: []byte{8}, SpanId: []byte{9}}},
			},
		}}}},
		{Resource: resource("tofu"), ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{
			{TraceId: []byte{1}, SpanId: []byte{4}, ParentSpanId: []byte{3}, Name: "graph", StartTimeUnixNano: 62e8, EndTimeUnixNano: 62e8},
		}}}},
		{ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{
			{TraceId: []byte{5}, SpanId: []byte{6}, Name: "apart", StartTimeUnixNano: 8e9, EndTimeUnixNano: 8e9},
		}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	s := ended(map[string][]byte{"a": body})
	if err := exportOf(t, s); err != nil {
		t.Fatal(err)
	}
	const want = `{"data":[{"traceID":"01","spans":[` +
		`{"traceID":"01","spanID":"02","operationName":"run","references":[],"startTime":5000001,"duration":2000000,` +
		`"tags":[{"key":"otel.scope.name","type":"string","value":"runner"},{"key":"otel.status_code","type":"string","value":"OK"}],"logs":[],"processID":"p1"},` +
		`{"traceID":"01","spanID":"03","operationName":"plan","references":[{"refType":"CHILD_OF","traceID":"01","spanID":"02"},` +
		`{"refType":"FOLLOWS_FROM","traceID":"08","spanID":"09"}],"startTime":6000000,"duration":500000,` +
		`"tags":[{"key":"s","type":"string","value":"one"},{"key":"b","type":"bool","value":true},{"key":"i","type":"int64","value":7},` +
		`{"key":"f","type":"float64","value":1.5},{"key":"x","type":"binary","value":"eA=="},{"key":"l","type":"string","value":"[\"in\"]"},` +
		`{"key":"n","type":"string","value":""},{"key":"otel.scope.name","type":"string","value":"runner"},{"key":"span.kind","type":"string","value":"client"},` +
		`{"key":"error","type":"bool","value":true},{"key":"otel.status_code","type":"string","value":"ERROR"},` +
		`{"key":"otel.status_description","type":"string","value":"it failed"}],` +
		`"logs":[{"timestamp":6100000,"fields":[{"key":"a","type":"string","value":"b"},{"key":"event","type":"string","value":"exception"}]},` +
		`{"timestamp":6200000,"fields":[{"key":"event","type":"string","value":"own"}]}],"processID":"p1"},` +
		`{"traceID":"01","spanID":"04","operationName":"graph","references":[{"refType":"CHILD_OF","traceID":"01","spanID":"03"}],` +
		`"startTime":6200000,"duration":0,"tags":[],"logs":[],"processID":"p2"}],` +
		`"processes":{"p1":{"serviceName":"infraweave-runner","tags":[{"key":"os","type":"string","value":"linux"}]},` +
		`"p2":{"serviceName":"tofu","tags":[{"key":"os","type":"string","value":"linux"}]}}},` +
		`{"traceID":"05","spans":[{"traceID":"05","spanID":"06","operationName":"apart","references":[],"startTime":8000000,"duration":0,` +
		`"tags":[],"logs":[],"processID":"p1"}],"processes":{"p1":{"serviceName":"unknown_service","tags":[]}}}]}` + "\n"
	if string(s.file) != want {
		t.Errorf("the file = %s", s.file)
	}
	if len(s.recorded) != 1 || s.recorded[0].Version != 9 || s.recorded[0].SHA256 != sha256.Sum256(s.file) || s.recorded[0].Size != int64(len(s.file)) {
		t.Errorf("recorded %+v", s.recorded)
	}
	if want := []string{"put", "lock", "commit", "record", "complete"}; !slices.Equal(s.calls, want) {
		t.Errorf("calls %q, want %q", s.calls, want)
	}
}

func TestUnitExportStoresNothing(t *testing.T) {
	now := time.Now()
	one := map[string][]byte{"a": object(t, &tracepb.Span{TraceId: []byte{1}, SpanId: []byte{2}, Name: "run"})}
	for name, c := range map[string]struct {
		with  func(*exported)
		calls string
		again bool
	}{
		"no spans":                    {with: func(s *exported) { s.traces = nil }},
		"logs deleted meanwhile":      {with: func(s *exported) { s.deleted = &now }, calls: "put lock delete complete"},
		"a run gone meanwhile":        {with: func(s *exported) { s.gone = true }, calls: "put delete complete"},
		"an unfinished attempt's key": {with: func(s *exported) { s.taken = true }, calls: "lock live delete", again: true},
		"a file already committed":    {with: func(s *exported) { s.taken, s.live = true, true }, calls: "lock live complete"},
	} {
		s := ended(one)
		c.with(s)
		err := exportOf(t, s)
		if (err != nil) != c.again || strings.Join(s.calls, " ") != c.calls || len(s.recorded) > 0 {
			t.Errorf("%s: %v, calls %q, recorded %v", name, err, s.calls, s.recorded)
		}
	}
	unknown := ended(one)
	job := queue.Job{Payload: []byte(`{"run":"` + kernel.NewULID().String() + `"}`)}
	if err := exporting(unknown).Export(t.Context(), job); err != nil || len(unknown.calls) > 0 {
		t.Errorf("a run that is gone: %v, calls %q", err, unknown.calls)
	}
}

func TestUnitExportFailures(t *testing.T) {
	one := map[string][]byte{"a": object(t, &tracepb.Span{TraceId: []byte{1}, SpanId: []byte{2}, Name: "run"})}
	now := time.Now()
	for name, with := range map[string]func(*exported){
		"the run unread":       func(s *exported) { s.get = errInjected },
		"the spans unread":     func(s *exported) { s.of = errInjected },
		"the file unwritten":   func(s *exported) { s.fail = "put" },
		"the run unlocked":     func(s *exported) { s.fail = "lock" },
		"the file unpublished": func(s *exported) { s.fail = "commit" },
		"the file unrecorded":  func(s *exported) { s.fail = "record" },
		"the key unread":       func(s *exported) { s.taken, s.fail = true, "live" },
		"the file undeleted":   func(s *exported) { s.deleted, s.fail = &now, "delete" },
	} {
		s := ended(one)
		with(s)
		if err := exportOf(t, s); !errors.Is(err, errInjected) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if exporting(ended(one)).Export(t.Context(), queue.Job{Payload: []byte("{")}) == nil {
		t.Error("a payload of no JSON is exported")
	}
}

func TestUnitJaegerFile(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		status  read.TraceStatus
		state   kernel.RunState
		deleted *time.Time
		file    []byte
		want    *logs.Download
	}{
		"no worker reached":  {status: read.TracesNotEligible, state: kernel.RunStateDiscarded},
		"a run that goes on": {status: read.TracesPartial, state: kernel.RunStatePlanning, want: &logs.Download{Ongoing: true}},
		"spans not written":  {status: read.TracesAvailable, state: kernel.RunStateFinished, want: &logs.Download{Ongoing: true}},
		"no spans":           {status: read.TracesUnavailable, state: kernel.RunStateFinished, want: &logs.Download{Expired: true}},
		"logs deleted":       {status: read.TracesUnavailable, state: kernel.RunStateFinished, deleted: &now, want: &logs.Download{Expired: true, Deleted: true}},
		"written":            {status: read.TracesAvailable, state: kernel.RunStateFinished, file: []byte("{}"), want: &logs.Download{}},
	} {
		s := ended(nil)
		s.run.State, s.run.LogsDeletedAt, s.file = c.state, c.deleted, c.file
		if c.file != nil {
			c.want.URL = "https://objects.test/" + s.run.Account.String() + "/" + s.run.ID.String() + "/FINISHED-9/trace.jaeger.json"
		}
		got, err := exporting(s).JaegerFile(t.Context(), s.run, c.status)
		if err != nil || (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, c.want)
		}
	}
	s := ended(nil)
	s.fail = "sign"
	if _, err := exporting(s).JaegerFile(t.Context(), s.run, read.TracesAvailable); !errors.Is(err, errInjected) {
		t.Errorf("an unsigned URL: %v", err)
	}
}
