package destinations

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"slices"
	"strings"
	"time"

	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	v1 "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
)

const (
	protobuf = "application/x-protobuf"
	scope    = "infraweave.audit"
	// eventName is the event_name of every record.
	eventName = "infraweave.audit_trail.entry"
	entryID   = "infraweave.audit.entry_id"
	isTest    = "infraweave.audit.test"
)

// longestMessage bounds what is kept of a collector's answer.
const longestMessage = 1024

// sent is what a request came to. rejected is how many records of an
// accepted one the collector dropped, and why says what it gave as the
// reason.
type sent struct {
	at       time.Time
	status   int
	failure  *Failure
	after    time.Duration
	rejected int64
	why      string
}

// post sends items to d, a record each.
func (s *Service) post(ctx context.Context, d Destination, items []shipping.Item, test bool) (sent, error) {
	payloads, err := s.d.Payloads.Of(ctx, d.Account, items)
	if err != nil {
		return sent{}, err //nolint:wrapcheck // names the read
	}
	records := make([]*logs.LogRecord, 0, len(items))
	for i, item := range items {
		r, err := record(item, payloads[i], test)
		if err != nil {
			return sent{}, err
		}
		records = append(records, r)
	}
	body, err := proto.Marshal(&collector.ExportLogsServiceRequest{ResourceLogs: []*logs.ResourceLogs{{
		Resource: &v1.Resource{Attributes: []*common.KeyValue{text("service.name", "infraweave"), text("service.version", s.d.Version)}},
		ScopeLogs: []*logs.ScopeLogs{{
			Scope: &common.InstrumentationScope{Name: scope, Version: s.d.Version}, LogRecords: records,
		}},
	}}})
	if err != nil {
		return sent{}, fmt.Errorf("encode audit entries for OpenTelemetry: %w", err)
	}
	out := sent{at: s.d.Now()}
	reply := s.d.Posts.Post(ctx, calling.Endpoint{ID: d.ID, Account: d.Account, URL: d.Endpoint, Headers: d.Headers}, protobuf, body)
	out.status, out.after = reply.Status, reply.After
	if reply.Failure != nil {
		message := reply.Failure.Error()
		if told := reply.Redact(refusal(reply)); told != "" {
			message = told
		}
		out.failure = &Failure{Status: reply.Status, Message: message, At: out.at}
		return out, nil
	}
	var answer collector.ExportLogsServiceResponse
	if speaks(reply, protobuf) && proto.Unmarshal(reply.Body, &answer) == nil && answer.GetPartialSuccess().GetRejectedLogRecords() > 0 {
		out.rejected = answer.GetPartialSuccess().GetRejectedLogRecords()
		out.why = cut(reply.Redact(answer.GetPartialSuccess().GetErrorMessage()))
		if out.why == "" {
			out.why = "the collector rejected the record"
		}
	}
	return out, nil
}

// refusal is what the collector said in an answer that is no success: the
// message of a Status, as OTLP has it, or the text itself.
func refusal(r calling.Reply) string {
	if speaks(r, protobuf) {
		return cut(statusMessage(r.Body))
	}
	return cut(string(r.Body))
}

// messageField is the number of message in the Status an OTLP receiver
// answers a refusal with.
//
// ref: https://opentelemetry.io/docs/specs/otlp/#failures
const messageField = 2

// statusMessage is the message of an encoded Status, none when body is no
// such thing.
func statusMessage(body []byte) string {
	var message string
	for len(body) > 0 {
		number, kind, n := protowire.ConsumeTag(body)
		if n < 0 {
			return ""
		}
		body = body[n:]
		if n = protowire.ConsumeFieldValue(number, kind, body); n < 0 {
			return ""
		}
		if number == messageField && kind == protowire.BytesType {
			text, _ := protowire.ConsumeBytes(body)
			message = string(text)
		}
		body = body[n:]
	}
	return message
}

func speaks(r calling.Reply, kind string) bool {
	is, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && is == kind
}

func cut(message string) string {
	message = strings.TrimSpace(strings.ToValidUTF8(message, "�"))
	if len(message) > longestMessage {
		message = strings.ToValidUTF8(message[:longestMessage], "") + "…"
	}
	return message
}

// record is the log record of item, whose body holds the fields of p.
func record(item shipping.Item, p shipping.Payload, test bool) (*logs.LogRecord, error) {
	raw, err := shipping.Encode(p)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the entry
	}
	var fields any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	// A number keeps the digits it was sent with where int64 holds them.
	decoder.UseNumber()
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("decode the audit entry: %w", err)
	}
	at := uint64(item.At.UnixNano()) //nolint:gosec // entries are of this century
	out := &logs.LogRecord{
		TimeUnixNano: at, ObservedTimeUnixNano: at, SeverityNumber: logs.SeverityNumber_SEVERITY_NUMBER_INFO, SeverityText: "INFO",
		EventName: eventName, Body: value(fields), Attributes: []*common.KeyValue{text(entryID, item.ID.String())},
	}
	if test {
		out.Attributes = append(out.Attributes, &common.KeyValue{Key: isTest, Value: value(true)})
	}
	return out, nil
}

func text(key, is string) *common.KeyValue { return &common.KeyValue{Key: key, Value: value(is)} }

// value is a decoded JSON value. OpenTelemetry writes null as a value of no
// kind.
func value(of any) *common.AnyValue {
	switch v := of.(type) {
	case string:
		return &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: v}}
	case bool:
		return &common.AnyValue{Value: &common.AnyValue_BoolValue{BoolValue: v}}
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return &common.AnyValue{Value: &common.AnyValue_IntValue{IntValue: n}}
		}
		if n, err := v.Float64(); err == nil {
			return &common.AnyValue{Value: &common.AnyValue_DoubleValue{DoubleValue: n}}
		}
		return value(v.String())
	case []any:
		list := &common.ArrayValue{}
		for _, e := range v {
			list.Values = append(list.Values, value(e))
		}
		return &common.AnyValue{Value: &common.AnyValue_ArrayValue{ArrayValue: list}}
	case map[string]any:
		list := &common.KeyValueList{}
		for _, key := range slices.Sorted(maps.Keys(v)) {
			list.Values = append(list.Values, &common.KeyValue{Key: key, Value: value(v[key])})
		}
		return &common.AnyValue{Value: &common.AnyValue_KvlistValue{KvlistValue: list}}
	}
	return &common.AnyValue{}
}
