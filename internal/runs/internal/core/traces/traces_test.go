package traces_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
)

var errInjected = errors.New("injected")

// stored is one run's traces and the objects that hold them. What a test
// doesn't fake is left to the nil interfaces.
type stored struct {
	traces.Store
	traces.Objects
	run           lifecycle.Run
	traces        []read.Trace
	objects       map[string][]byte
	get, list, of error
	body          io.Reader
}

func (s *stored) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (lifecycle.Run, error) {
	if id != s.run.ID {
		return lifecycle.Run{}, read.ErrNotFound
	}
	return s.run, s.get
}

func (s *stored) Traces(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]read.Trace, error) {
	return map[kernel.ULID][]read.Trace{s.run.ID: s.traces}, s.list
}

func (s *stored) Open(_ context.Context, _ objectstore.Name, key string) (io.ReadCloser, error) {
	if s.of != nil {
		return nil, s.of
	}
	if s.body != nil {
		return io.NopCloser(s.body), nil
	}
	b, ok := s.objects[key]
	if !ok {
		return nil, objectstore.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func object(t *testing.T, spans ...*tracepb.Span) []byte {
	t.Helper()
	b, err := proto.Marshal(&tracepb.TracesData{ResourceSpans: []*tracepb.ResourceSpans{{
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func text(s string) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: s}}
}

func TestUnitSpans(t *testing.T) {
	values := []*commonpb.KeyValue{
		{Key: "a", Value: text("one")},
		{Key: "b", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}}},
		{Key: "c", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 7}}},
		{Key: "d", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: 1.5}}},
		{Key: "e", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: math.Inf(1)}}},
		{Key: "f", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte("x")}}},
		{Key: "g", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{text("in")}}}}},
		{
			Key:   "h",
			Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{{Key: "k", Value: text("v")}}}}},
		},
		{Key: "i"},
		{Key: "opentofu.provider.version", Value: text("3.2.1")},
	}
	s := &stored{run: lifecycle.Run{ID: kernel.NewULID()}, objects: map[string][]byte{
		"init": object(t, &tracepb.Span{
			TraceId: []byte{1}, SpanId: []byte{2}, Name: `Install Provider "x"`, StartTimeUnixNano: 5e9, EndTimeUnixNano: 7e9,
			Attributes: values, Status: &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
			Events: []*tracepb.Span_Event{{Name: "exception", TimeUnixNano: 6e9, Attributes: values[:1]}},
		}, &tracepb.Span{TraceId: []byte{1}, SpanId: []byte{3}, Name: "backwards", StartTimeUnixNano: 9e9, EndTimeUnixNano: 8e9}),
	}, traces: []read.Trace{{State: kernel.RunStateInitializing, Key: "init"}, {State: kernel.RunStatePlanning, Key: "expired"}}}
	svc := traces.New(traces.Deps{Store: s, Objects: s})
	got, err := svc.Spans(t.Context(), kernel.Principal{}, s.run.ID.String(), traces.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 2 || got.Next != "" || got.Spans[1].Duration != 0 {
		t.Fatalf("Spans = %+v", got)
	}
	const attributes = `{"a":"one","b":true,"c":7,"d":1.5,"e":"+Inf","f":"eA==","g":["in"],"h":{"k":"v"},"i":null,"opentofu.provider.version":"3.2.1"}`
	sp := got.Spans[0]
	if sp.Attributes != attributes {
		t.Errorf("attributes = %s", sp.Attributes)
	}
	if want := `[{"name":"exception","time":"1970-01-01T00:00:06Z","attributes":{"a":"one"}}]`; sp.Events != want {
		t.Errorf("events = %s", sp.Events)
	}
	if sp.Type != traces.TypeProviderInstall || !sp.OK || sp.Duration != 2*time.Second || sp.SpanID != "02" {
		t.Errorf("the span = %+v", sp)
	}
	for name, f := range map[string]traces.Filter{"trace": {TraceID: "ff"}, "parent": {ParentSpanID: "ff"}, "length": {MinDuration: time.Minute}} {
		if got, err := svc.Spans(t.Context(), kernel.Principal{}, s.run.ID.String(), f); err != nil || got.Total != 0 {
			t.Errorf("no span matches the %s: %+v, %v", name, got, err)
		}
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errInjected }

func TestUnitSpansFailures(t *testing.T) {
	id := kernel.NewULID()
	for name, c := range map[string]struct {
		run   string
		token string
		s     stored
		want  error
	}{
		"no run ID":             {run: "nope", want: read.ErrNotFound},
		"an unknown run":        {run: kernel.NewULID().String(), want: read.ErrNotFound},
		"a token of no base64":  {token: "!", want: traces.ErrToken},
		"a token of no place":   {token: "bm8", want: traces.ErrToken},
		"the traces unread":     {s: stored{list: errInjected}, want: errInjected},
		"an object unopened":    {s: stored{of: errInjected}, want: errInjected},
		"an object unread":      {s: stored{body: brokenReader{}}, want: kernel.ErrUnavailable},
		"an object of no spans": {s: stored{body: bytes.NewReader([]byte("nonsense"))}, want: kernel.ErrUnavailable},
	} {
		if c.run == "" {
			c.run = id.String()
		}
		c.s.run.ID, c.s.traces = id, []read.Trace{{Key: "a"}}
		svc := traces.New(traces.Deps{Store: &c.s, Objects: &c.s})
		if _, err := svc.Spans(t.Context(), kernel.Principal{}, c.run, traces.Filter{Token: c.token}); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// held keeps each reader of an object until it is closed.
type held struct {
	*stored
	opened, release chan struct{}
}

func (h held) Open(context.Context, objectstore.Name, string) (io.ReadCloser, error) {
	h.opened <- struct{}{}
	<-h.release
	return nil, errInjected
}

// TestUnitSpansReadersAreBounded makes a third reader wait while two decode.
func TestUnitSpansReadersAreBounded(t *testing.T) {
	id := kernel.NewULID()
	s := held{
		stored: &stored{run: lifecycle.Run{ID: id}, traces: []read.Trace{{Key: "a"}}},
		opened: make(chan struct{}), release: make(chan struct{}),
	}
	svc := traces.New(traces.Deps{Store: s, Objects: s})
	done := make(chan error)
	for range 2 {
		go func() {
			_, err := svc.Spans(t.Context(), kernel.Principal{}, id.String(), traces.Filter{})
			done <- err
		}()
		<-s.opened
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := svc.Spans(ctx, kernel.Principal{}, id.String(), traces.Filter{}); !errors.Is(err, context.Canceled) || !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("the third reader = %v", err)
	}
	close(s.release)
	for range 2 {
		if err := <-done; !errors.Is(err, errInjected) {
			t.Error(err)
		}
	}
}
