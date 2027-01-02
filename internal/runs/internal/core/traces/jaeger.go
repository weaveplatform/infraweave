package traces

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

// The JSON of a trace, as Jaeger's query API answers it. Times and lengths
// are in microseconds.
//
// ref: jaeger v1.62.0 model/json/model.go
type (
	jaegerSpan struct {
		TraceID       string            `json:"traceID"` //nolint:tagliatelle // Jaeger's spelling
		SpanID        string            `json:"spanID"`  //nolint:tagliatelle // as above
		OperationName string            `json:"operationName"`
		References    []jaegerReference `json:"references"`
		StartTime     uint64            `json:"startTime"`
		Duration      int64             `json:"duration"`
		Tags          []jaegerTag       `json:"tags"`
		Logs          []jaegerLog       `json:"logs"`
		ProcessID     string            `json:"processID"` //nolint:tagliatelle // as above
	}
	jaegerReference struct {
		RefType string `json:"refType"`
		TraceID string `json:"traceID"` //nolint:tagliatelle // as above
		SpanID  string `json:"spanID"`  //nolint:tagliatelle // as above
	}
	jaegerTag struct {
		Key   string `json:"key"`
		Type  string `json:"type"`
		Value any    `json:"value"`
	}
	jaegerLog struct {
		Timestamp uint64      `json:"timestamp"`
		Fields    []jaegerTag `json:"fields"`
	}
	jaegerProcess struct {
		ServiceName string      `json:"serviceName"`
		Tags        []jaegerTag `json:"tags"`
	}
)

const (
	serviceName    = "service.name"
	unknownService = "unknown_service"
)

// writeJaeger writes spans to w as a Jaeger file, a span at a time, since
// the file is several times the size of what was uploaded.
func writeJaeger(w io.Writer, spans []held) error {
	var order []string
	traces := map[string][]held{}
	for _, h := range spans {
		id := hex.EncodeToString(h.span.GetTraceId())
		if _, seen := traces[id]; !seen {
			order = append(order, id)
		}
		traces[id] = append(traces[id], h)
	}
	out := &jsonWriter{w: w}
	out.text(`{"data":[`)
	for i, id := range order {
		if i > 0 {
			out.text(",")
		}
		out.text(`{"traceID":"` + id + `","spans":[`)
		processes, names := map[string]jaegerProcess{}, map[string]string{}
		for j, h := range traces[id] {
			if j > 0 {
				out.text(",")
			}
			p := processOf(h)
			key := fmt.Sprint(p)
			if _, seen := names[key]; !seen {
				names[key] = fmt.Sprintf("p%d", len(names)+1)
				processes[names[key]] = p
			}
			out.value(jaegerSpanOf(h, names[key]))
		}
		out.text(`],"processes":`)
		out.value(processes)
		out.text("}")
	}
	out.text("]}\n")
	return out.err
}

// jsonWriter writes parts of a JSON document until a write fails.
type jsonWriter struct {
	w   io.Writer
	err error
}

func (j *jsonWriter) text(s string) {
	if j.err == nil {
		_, j.err = io.WriteString(j.w, s)
	}
}

func (j *jsonWriter) value(v any) {
	// Every value holds only strings and what valueOf answers, which encode.
	b, _ := json.Marshal(v)
	if j.err == nil {
		_, j.err = j.w.Write(b)
	}
}

func processOf(h held) jaegerProcess {
	out := jaegerProcess{ServiceName: unknownService, Tags: []jaegerTag{}}
	for _, a := range h.resource.GetAttributes() {
		if a.GetKey() == serviceName {
			out.ServiceName = a.GetValue().GetStringValue()
			continue
		}
		out.Tags = append(out.Tags, tagOf(a))
	}
	return out
}

// jaegerSpanOf is h's span with what Jaeger has no field for as tags, by
// the names OpenTelemetry gives them.
//
// ref: opentelemetry-specification v1.20.0 specification/trace/sdk_exporters/jaeger.md
func jaegerSpanOf(h held, process string) jaegerSpan {
	s := h.span
	id := hex.EncodeToString(s.GetTraceId())
	out := jaegerSpan{
		TraceID: id, SpanID: hex.EncodeToString(s.GetSpanId()), OperationName: s.GetName(),
		References: []jaegerReference{}, StartTime: s.GetStartTimeUnixNano() / 1000, Duration: Lasted(s).Microseconds(),
		Tags: tagsOf(s.GetAttributes()), Logs: make([]jaegerLog, len(s.GetEvents())), ProcessID: process,
	}
	if parent := s.GetParentSpanId(); len(parent) > 0 {
		out.References = append(out.References, jaegerReference{RefType: "CHILD_OF", TraceID: id, SpanID: hex.EncodeToString(parent)})
	}
	for _, l := range s.GetLinks() {
		out.References = append(out.References, jaegerReference{
			RefType: "FOLLOWS_FROM", TraceID: hex.EncodeToString(l.GetTraceId()), SpanID: hex.EncodeToString(l.GetSpanId()),
		})
	}
	for i, e := range s.GetEvents() {
		out.Logs[i] = jaegerLog{Timestamp: e.GetTimeUnixNano() / 1000, Fields: tagsOf(e.GetAttributes())}
		// An event's own attribute of this name goes before its name.
		if !slices.ContainsFunc(out.Logs[i].Fields, func(t jaegerTag) bool { return t.Key == "event" }) {
			out.Logs[i].Fields = append(out.Logs[i].Fields, jaegerTag{Key: "event", Type: "string", Value: e.GetName()})
		}
	}
	text := func(key, value string) {
		if value != "" {
			out.Tags = append(out.Tags, jaegerTag{Key: key, Type: "string", Value: value})
		}
	}
	text("otel.scope.name", h.scope)
	if k := s.GetKind(); k > tracepb.Span_SPAN_KIND_INTERNAL {
		text("span.kind", strings.ToLower(strings.TrimPrefix(k.String(), "SPAN_KIND_")))
	}
	switch s.GetStatus().GetCode() {
	case tracepb.Status_STATUS_CODE_ERROR:
		out.Tags = append(out.Tags, jaegerTag{Key: "error", Type: "bool", Value: true})
		text("otel.status_code", "ERROR")
		text("otel.status_description", s.GetStatus().GetMessage())
	case tracepb.Status_STATUS_CODE_OK:
		text("otel.status_code", "OK")
	case tracepb.Status_STATUS_CODE_UNSET:
	}
	return out
}

func tagsOf(in []*commonpb.KeyValue) []jaegerTag {
	out := make([]jaegerTag, len(in))
	for i, a := range in {
		out[i] = tagOf(a)
	}
	return out
}

// tagOf is a as a tag. Jaeger has no type for a list or a map, which are
// JSON text.
func tagOf(a *commonpb.KeyValue) jaegerTag {
	t := jaegerTag{Key: a.GetKey(), Type: "string", Value: valueOf(a.GetValue())}
	switch v := t.Value.(type) {
	case string:
	case bool:
		t.Type = "bool"
	case int64:
		t.Type = "int64"
	case float64:
		t.Type = "float64"
	case []byte:
		t.Type = "binary"
	case nil:
		t.Value = ""
	default:
		b, _ := json.Marshal(v)
		t.Value = string(b)
	}
	return t
}
