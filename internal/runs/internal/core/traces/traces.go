package traces

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
)

// The types of the tool's spans; the runner names its own.
const (
	TypeResource        = "OPENTOFU_RESOURCE"
	TypeProviderInstall = "OPENTOFU_PROVIDER_INSTALL"
)

// The attributes OpenTofu gives its spans. Only an install of a provider has
// its version, and only an install of a module a source.
//
// ref: opentofu v1.11.0 internal/tofu/node_resource_abstract_instance.go, internal/tracing/traceattrs
const (
	ResourceAddress = "opentofu.resource_instance.address"
	ProviderAddress = "opentofu.provider.address"
	ProviderVersion = "opentofu.provider.version"
	ModuleSource    = "opentofu.module.source"
)

// PageSize is how many spans a page holds.
const PageSize = 50

// ErrToken is a token that no page of spans carried.
var ErrToken = errors.New("runs: malformed spans token")

// readers bounds how many traces are decoded at once, since one takes
// several times its object's size in memory.
const readers = 2

// Store reads runs and the traces recorded for them. Each method joins the
// transaction its context carries.
type Store interface {
	// Get reads acct's run id; read.ErrNotFound when acct lacks it.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (lifecycle.Run, error)
	// Traces reads the spans recorded for each of acct's runs, by state
	// version; a run with none is absent.
	Traces(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]read.Trace, error)
	// Lock reads acct's run id and locks its row FOR UPDATE;
	// lifecycle.ErrNotFound when acct lacks it.
	Lock(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (lifecycle.Run, error)
	// Record records a, an object of run, which goes with the run's logs.
	Record(ctx context.Context, run lifecycle.Run, a report.Artifact) error
}

// Objects reads, signs and writes stored objects; blobs.Objects is one.
type Objects interface {
	Open(ctx context.Context, store objectstore.Name, key string) (io.ReadCloser, error)
	SignGet(ctx context.Context, store objectstore.Name, key string) (objectstore.Signed, error)
	Put(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error)
	Live(ctx context.Context, store objectstore.Name, key string) (bool, error)
	Commit(ctx context.Context, store objectstore.Name, key string) error
	Delete(ctx context.Context, store objectstore.Name, key string) error
}

// Jobs completes an export in the transaction ctx carries; a queue.Queue is
// one.
type Jobs interface {
	CompleteTx(ctx context.Context, j queue.Job) error
}

// Deps are what the spans are read and exported through.
type Deps struct {
	DB      tx.Beginner
	Store   Store
	Objects Objects
	Jobs    Jobs
}

// Service reads runs' spans.
type Service struct {
	d     Deps
	slots chan struct{}
}

// New returns the service over d.
func New(d Deps) *Service { return &Service{d: d, slots: make(chan struct{}, readers)} }

// Filter keeps the spans that match each field that is set.
type Filter struct {
	TraceID, ParentSpanID, NameContains, Type string
	State                                     kernel.RunState
	MinDuration                               time.Duration
	ErrorsOnly                                bool
	// Token is the last page's, whose filter was the same.
	Token string
}

// Span is one span of a run.
type Span struct {
	TraceID, SpanID, ParentSpanID string
	Name, Type, Scope             string
	State                         kernel.RunState
	Start                         time.Time
	Duration                      time.Duration
	Failed, OK                    bool
	Message                       string
	// Attributes is a JSON object and Events a JSON array.
	Attributes, Events string
	Children           int
}

// Page is a page of spans, the token of the next, empty on the last, and how
// many spans match on every page.
type Page struct {
	Spans []Span
	Next  string
	Total int
}

type ids struct{ trace, span string }

// held is a span as its object holds it.
type held struct {
	span     *tracepb.Span
	resource *resourcepb.Resource
	scope    string
	state    kernel.RunState
}

// Spans answers the page of run raw's spans that f asks for.
func (s *Service) Spans(ctx context.Context, p kernel.Principal, raw string, f Filter) (Page, error) {
	id, err := kernel.ParseULID(raw)
	if err != nil {
		return Page{}, fmt.Errorf("%w: %q", read.ErrNotFound, raw)
	}
	run, err := s.d.Store.Get(ctx, p.AccountID, id)
	if err != nil {
		return Page{}, err //nolint:wrapcheck // the store names the read
	}
	after, err := position(f.Token)
	if err != nil {
		return Page{}, err
	}
	ordered, release, err := s.load(ctx, p.AccountID, run.ID)
	if err != nil {
		return Page{}, err
	}
	defer release()
	children := map[ids]int{}
	for _, h := range ordered {
		children[ids{string(h.span.GetTraceId()), string(h.span.GetParentSpanId())}]++
	}
	var (
		page Page
		last string
		more bool
	)
	for _, h := range ordered {
		if !f.keeps(h) {
			continue
		}
		page.Total++
		at := placeOf(h.span)
		if at <= after {
			continue
		}
		if len(page.Spans) == PageSize {
			more = true
			continue
		}
		sp := spanOf(h)
		sp.Children = children[ids{string(h.span.GetTraceId()), string(h.span.GetSpanId())}]
		page.Spans, last = append(page.Spans, sp), at
	}
	if more {
		page.Next = base64.RawURLEncoding.EncodeToString([]byte(last))
	}
	return page, nil
}

// Recorded is a span and the state whose object holds it.
type Recorded struct {
	Span  *tracepb.Span
	State kernel.RunState
}

// Load reads all the spans of acct's run, oldest first.
func (s *Service) Load(ctx context.Context, acct kernel.AccountID, run kernel.ULID) ([]Recorded, error) {
	all, release, err := s.load(ctx, acct, run)
	if err != nil {
		return nil, err
	}
	defer release()
	out := make([]Recorded, len(all))
	for i, h := range all {
		out[i] = Recorded{Span: h.span, State: h.state}
	}
	return out, nil
}

// load decodes the spans of acct's run, oldest first, once one of the
// readers is free; release frees it.
func (s *Service) load(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (spans []held, release func(), err error) {
	all, err := s.d.Store.Traces(ctx, acct, []kernel.ULID{run})
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	select {
	case s.slots <- struct{}{}:
		release = func() { <-s.slots }
	case <-ctx.Done():
		return nil, nil, fmt.Errorf("runs: read run %s's spans: %w: %w", run, kernel.ErrUnavailable, ctx.Err())
	}
	found := map[ids]held{}
	for _, o := range all[run] {
		if err := s.read(ctx, o, found); err != nil {
			release()
			return nil, nil, fmt.Errorf("runs: read run %s's spans: %w", run, err)
		}
	}
	return slices.SortedFunc(maps.Values(found), func(a, b held) int { return strings.Compare(placeOf(a.span), placeOf(b.span)) }), release, nil
}

// placeOf orders spans by their start and, for those of one instant, ID.
func placeOf(s *tracepb.Span) string {
	return fmt.Sprintf("%020d%x%x", s.GetStartTimeUnixNano(), s.GetTraceId(), s.GetSpanId())
}

// position reads a page's token.
func position(token string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) > 0 && len(b) < 20 {
		return "", ErrToken
	}
	return string(b), nil
}

// read adds o's spans to found. Retention may have removed the object of a
// trace whose record is left.
func (s *Service) read(ctx context.Context, o read.Trace, found map[ids]held) error {
	r, err := s.d.Objects.Open(ctx, objectstore.RunObservability, o.Key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // blobs names the object
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", kernel.ErrUnavailable, o.Key, err)
	}
	var in tracepb.TracesData
	if err := proto.Unmarshal(b, &in); err != nil {
		return fmt.Errorf("%w: %s: %w", kernel.ErrUnavailable, o.Key, err)
	}
	for _, rs := range in.GetResourceSpans() {
		for _, sc := range rs.GetScopeSpans() {
			for _, sp := range sc.GetSpans() {
				k := ids{string(sp.GetTraceId()), string(sp.GetSpanId())}
				h, seen := found[k]
				if !seen {
					h = held{resource: rs.GetResource(), scope: sc.GetScope().GetName(), state: o.State}
				}
				if !seen || sp.GetEndTimeUnixNano() > h.span.GetEndTimeUnixNano() {
					h.span = sp
				}
				found[k] = h
			}
		}
	}
	return nil
}

func (f Filter) keeps(h held) bool {
	s := h.span
	return (f.TraceID == "" || strings.EqualFold(f.TraceID, hex.EncodeToString(s.GetTraceId()))) &&
		(f.ParentSpanID == "" || strings.EqualFold(f.ParentSpanID, hex.EncodeToString(s.GetParentSpanId()))) &&
		(f.NameContains == "" || strings.Contains(strings.ToLower(s.GetName()), strings.ToLower(f.NameContains))) &&
		(f.Type == "" || f.Type == TypeOf(s)) &&
		(f.State == "" || f.State == h.state) &&
		Lasted(s) >= f.MinDuration &&
		(!f.ErrorsOnly || s.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR)
}

// Lasted is how long s took.
func Lasted(s *tracepb.Span) time.Duration {
	return time.Duration(max(0, int64(s.GetEndTimeUnixNano()-s.GetStartTimeUnixNano()))) //nolint:gosec // a negative length counts as none
}

// TypeOf is what s describes; empty for the rest of a tool's spans.
func TypeOf(s *tracepb.Span) string {
	for _, a := range s.GetAttributes() {
		switch a.GetKey() {
		case kernel.SpanTypeAttribute:
			return a.GetValue().GetStringValue()
		case ResourceAddress:
			return TypeResource
		case ProviderVersion:
			return TypeProviderInstall
		}
	}
	return ""
}

func spanOf(h held) Span {
	s := h.span
	events := make([]event, len(s.GetEvents()))
	for i, e := range s.GetEvents() {
		events[i] = event{
			Name: e.GetName(), Attributes: valuesOf(e.GetAttributes()),
			Time: instant(e.GetTimeUnixNano()).Format(time.RFC3339Nano),
		}
	}
	// What valuesOf answers always encodes.
	attributes, _ := json.Marshal(valuesOf(s.GetAttributes()))
	list, _ := json.Marshal(events)
	return Span{
		TraceID: hex.EncodeToString(s.GetTraceId()), SpanID: hex.EncodeToString(s.GetSpanId()),
		ParentSpanID: hex.EncodeToString(s.GetParentSpanId()),
		Name:         s.GetName(), Type: TypeOf(s), Scope: h.scope, State: h.state,
		Start: instant(s.GetStartTimeUnixNano()), Duration: Lasted(s),
		Failed:  s.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR,
		OK:      s.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_OK,
		Message: s.GetStatus().GetMessage(), Attributes: string(attributes), Events: string(list),
	}
}

func instant(nanos uint64) time.Time { return time.Unix(0, int64(nanos)).UTC() } //nolint:gosec // until 2262

type event struct {
	Name       string         `json:"name"`
	Time       string         `json:"time"`
	Attributes map[string]any `json:"attributes"`
}

func valuesOf(in []*commonpb.KeyValue) map[string]any {
	out := make(map[string]any, len(in))
	for _, a := range in {
		out[a.GetKey()] = valueOf(a.GetValue())
	}
	return out
}

// valueOf is v as JSON writes it, a number that JSON has no form for as its
// text.
func valueOf(v *commonpb.AnyValue) any {
	switch v := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return v.StringValue
	case *commonpb.AnyValue_BoolValue:
		return v.BoolValue
	case *commonpb.AnyValue_IntValue:
		return v.IntValue
	case *commonpb.AnyValue_DoubleValue:
		if _, err := json.Marshal(v.DoubleValue); err != nil {
			return fmt.Sprint(v.DoubleValue)
		}
		return v.DoubleValue
	case *commonpb.AnyValue_BytesValue:
		return v.BytesValue
	case *commonpb.AnyValue_ArrayValue:
		out := make([]any, len(v.ArrayValue.GetValues()))
		for i, e := range v.ArrayValue.GetValues() {
			out[i] = valueOf(e)
		}
		return out
	case *commonpb.AnyValue_KvlistValue:
		return valuesOf(v.KvlistValue.GetValues())
	}
	return nil
}
