package exec

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
)

// MaxTrace is the largest object of spans the runner uploads, which is the
// largest observability artifact the worker API takes.
//
// ref: decision 0008 § "Logs and artifacts"
const MaxTrace = 64 << 20

// spans records what one execution of a run on a worker did: a root span,
// a span for each state below it, and below that one for each hook, with
// the spans the tool sent. Every span is kept, whether or not the trace is
// sampled, since a run's spans are the user's record of it.
type spans struct {
	mu      sync.Mutex
	now     func() time.Time
	context trace.SpanContext
	root    *tracepb.Span
	state   *tracepb.Span
	hook    *tracepb.Span
	ended   []*tracepb.Span
	tools   []toolSpan
	// size is about how many bytes tools take in an object, and dropped how
	// many spans of the state were left out.
	size    int
	dropped int
}

// toolSpan is one of the tool's spans with what it was sent under.
type toolSpan struct {
	resource *resourcepb.Resource
	scope    *commonpb.InstrumentationScope
	span     *tracepb.Span
}

// newSpans begins an execution's root span, which continues the trace that
// parent and state name, as W3C's headers write them, or a new one when
// they name none.
func newSpans(ctx context.Context, parent, state string, now func() time.Time) *spans {
	s := &spans{now: now, context: trace.SpanContextFromContext(propagation.TraceContext{}.Extract(
		ctx, propagation.MapCarrier{"traceparent": parent, "tracestate": state}))}
	var above []byte
	if s.context.IsValid() {
		id := s.context.SpanID()
		above = id[:]
	} else {
		s.context = trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: trace.TraceID(random(16)), TraceFlags: trace.FlagsSampled,
		})
	}
	s.root = s.start("run", kernel.SpanTypeRoot, above)
	return s
}

// random is n random bytes.
func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails
	return b
}

func (s *spans) start(name, kind string, parent []byte) *tracepb.Span {
	id := s.context.TraceID()
	return &tracepb.Span{
		TraceId: id[:], SpanId: random(8), ParentSpanId: parent, Name: name,
		TraceState: s.context.TraceState().String(), Flags: uint32(s.context.TraceFlags()),
		Kind: tracepb.Span_SPAN_KIND_INTERNAL, StartTimeUnixNano: nanos(s.now()),
		Attributes: []*commonpb.KeyValue{text(kernel.SpanTypeAttribute, kind)},
	}
}

func nanos(t time.Time) uint64 { return uint64(max(t.UnixNano(), 0)) } //nolint:gosec // not negative

func text(key, value string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{
		Value: &commonpb.AnyValue_StringValue{StringValue: value},
	}}
}

// begin starts state's span.
func (s *spans) begin(state wire.WorkerState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = s.start(string(state), kernel.SpanTypeState, s.root.GetSpanId())
	s.state.Attributes = append(s.state.Attributes, text(kernel.SpanStateAttribute, string(state)))
}

// maxHookCommand is how many characters of a hook's command line its span
// keeps, as a hook can be a whole script.
const maxHookCommand = 200

// shortened is command as its hook's span names it.
func shortened(command string) string {
	command = strings.TrimSpace(command)
	if runes := []rune(command); len(runes) > maxHookCommand {
		return string(runes[:maxHookCommand]) + "…"
	}
	return command
}

// cached records on the state's span whether its tool has a provider cache.
func (s *spans) cached(cache bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != nil {
		s.state.Attributes = append(s.state.Attributes, &commonpb.KeyValue{
			Key: kernel.ProviderCacheAttribute, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: cache}},
		})
	}
}

// beginHook starts the span of a hook, below the state's or, once the run
// ended, the root. Its command is whole until take, as a mask that came after
// a cut would miss the part of a secret the cut left.
func (s *spans) beginHook(name, command string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	above := s.root
	if s.state != nil {
		above = s.state
	}
	s.hook = s.start(name, kernel.SpanTypeHook, above.GetSpanId())
	s.hook.Attributes = append(s.hook.Attributes, text(kernel.HookCommandAttribute, command))
}

// endHook ends the hook's span, failed with failure unless that is empty.
func (s *spans) endHook(failure string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.end(s.hook, failure)
	s.hook = nil
}

func (s *spans) end(span *tracepb.Span, failure string) {
	span.EndTimeUnixNano = nanos(s.now())
	span.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK}
	if failure != "" {
		span.Status = failed(failure)
	}
	s.ended = append(s.ended, span)
}

func failed(message string) *tracepb.Status {
	return &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: message}
}

// environ carries the running span to a command as its parent.
func (s *spans) environ() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	running := s.root
	for _, inner := range []*tracepb.Span{s.state, s.hook} {
		if inner != nil {
			running = inner
		}
	}
	out := []string{fmt.Sprintf("TRACEPARENT=00-%s-%s-%s", s.context.TraceID(),
		hex.EncodeToString(running.GetSpanId()), s.context.TraceFlags())}
	if ts := s.context.TraceState().String(); ts != "" {
		out = append(out, "TRACESTATE="+ts)
	}
	return out
}

// received keeps the spans a tool sent. A tool that sends far more than an
// object holds has its shortest ones dropped as they come, so that they
// never fill the runner's memory.
func (s *spans) received(in []*tracepb.ResourceSpans) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range in {
		for _, sc := range r.GetScopeSpans() {
			for _, sp := range sc.GetSpans() {
				s.tools = append(s.tools, toolSpan{r.GetResource(), sc.GetScope(), sp})
				s.size += weight(sp)
			}
		}
	}
	if s.size > 2*MaxTrace {
		s.cut(MaxTrace)
	}
}

// weight is the most bytes span adds to an object that holds it: its own
// and its field's tag and length.
func weight(span *tracepb.Span) int { return proto.Size(span) + 6 }

// cut drops the tool's shortest spans until the rest take at most room.
func (s *spans) cut(room int) {
	slices.SortStableFunc(s.tools, func(a, b toolSpan) int { return cmp.Compare(lasted(b.span), lasted(a.span)) })
	n := len(s.tools)
	for n > 0 && s.size > room {
		n--
		s.size -= weight(s.tools[n].span)
		s.dropped++
	}
	clear(s.tools[n:])
	s.tools = s.tools[:n]
}

func lasted(s *tracepb.Span) uint64 {
	if s.GetEndTimeUnixNano() < s.GetStartTimeUnixNano() {
		return 0
	}
	return s.GetEndTimeUnixNano() - s.GetStartTimeUnixNano()
}

// hide masks what the spans say of the run, and then shortens the hooks'
// commands.
func (s *spans) hide(masked func(string) string) {
	for _, span := range append([]*tracepb.Span{s.root}, s.ended...) {
		if span.GetStatus() != nil {
			span.Status.Message = masked(span.GetStatus().GetMessage())
		}
		for _, a := range span.GetAttributes() {
			if a.GetKey() == kernel.HookCommandAttribute {
				hideValue(a.GetValue(), func(command string) string { return shortened(masked(command)) })
			}
		}
	}
	s.size = 0
	for _, t := range s.tools {
		hide([]*tracepb.ResourceSpans{{Resource: t.resource, ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{t.span}}}}}, masked)
		s.size += weight(t.span)
	}
}

// take ends the state's span, if one runs, failed with failure unless that
// is empty, and answers what was recorded since the last take, at most
// limit bytes encoded. It masks all of it, since a word the run masks can be
// in a span that came before. The root span is in every answer as it is so far,
// so whichever object is the last names the whole execution, and a runner
// that is killed leaves the earlier ones complete.
func (s *spans) take(resource *resourcepb.Resource, masked func(string) string, failure string, limit int) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	if state != nil {
		s.end(state, failure)
		s.state = nil
	}
	if failure != "" {
		s.root.Status = failed(failure)
	}
	s.root.EndTimeUnixNano = nanos(s.now())
	s.hide(masked)
	own := &tracepb.ResourceSpans{Resource: resource, ScopeSpans: []*tracepb.ScopeSpans{{
		Scope: &commonpb.InstrumentationScope{Name: "infraweave.runner", Version: buildinfo.Version()},
		Spans: append([]*tracepb.Span{s.root}, s.ended...),
	}}}
	// Each of the tool's resources and scopes is written once.
	type under struct{ resource, scope string }
	groups, order := map[under]*tracepb.ResourceSpans{}, []under{}
	heads := 0
	keys := make([]under, len(s.tools))
	for i, t := range s.tools {
		r, _ := proto.Marshal(t.resource)
		sc, _ := proto.Marshal(t.scope)
		keys[i] = under{string(r), string(sc)}
		if groups[keys[i]] == nil {
			groups[keys[i]] = &tracepb.ResourceSpans{Resource: t.resource, ScopeSpans: []*tracepb.ScopeSpans{{Scope: t.scope}}}
			heads += len(r) + len(sc) + 32
		}
	}
	s.cut(limit - proto.Size(own) - heads - 64)
	if s.dropped > 0 && state != nil {
		state.Attributes = append(state.Attributes, &commonpb.KeyValue{
			Key:   kernel.SpansDroppedAttribute,
			Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: int64(s.dropped)}},
		})
	}
	data := &tracepb.TracesData{ResourceSpans: []*tracepb.ResourceSpans{own}}
	for _, t := range s.tools {
		r, _ := proto.Marshal(t.resource)
		sc, _ := proto.Marshal(t.scope)
		k := under{string(r), string(sc)}
		if len(groups[k].ScopeSpans[0].Spans) == 0 {
			order = append(order, k)
		}
		groups[k].ScopeSpans[0].Spans = append(groups[k].ScopeSpans[0].Spans, t.span)
	}
	for _, k := range order {
		data.ResourceSpans = append(data.ResourceSpans, groups[k])
	}
	s.ended, s.tools, s.size, s.dropped = nil, nil, 0, 0
	out, err := proto.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("encode the spans: %w", err)
	}
	return out, nil
}

// failure is what a report says went wrong, empty when nothing did.
func failure(rep wire.RunReport) string {
	if rep.Event != wire.Failed || rep.Details == nil {
		return ""
	}
	return *rep.Details
}

// resource describes the runner to whoever reads its spans.
func (r *run) resource() *resourcepb.Resource {
	return &resourcepb.Resource{Attributes: []*commonpb.KeyValue{
		text("service.name", "infraweave-runner"), text("service.version", buildinfo.Version()),
		text("infraweave.run.id", r.h.Run), text("infraweave.stack.slug", r.h.Spec.Stack.Id),
	}}
}

// saveSpans uploads what the run did in state as the state's trace, before
// the phase's report, and sends it to the operator's collector. It is best
// effort, as a CPU profile is: a trace that isn't saved is noted in the
// state's log and fails nothing.
//
// ref: decision 0008 § "Logs and artifacts"
func (r *run) saveSpans(ctx context.Context, rep wire.RunReport) {
	if r.usesTofu() {
		r.spans.cached(slices.ContainsFunc(r.variables(), func(e string) bool {
			value, named := strings.CutPrefix(e, "TF_PLUGIN_CACHE_DIR=")
			return named && value != "" || e == "TF_PLUGIN_CACHE_DIR"
		}))
	}
	data, err := r.taken(ctx, failure(rep))
	if err == nil {
		r.export(ctx, data)
		err = r.scratch()
	}
	var u upload
	if err == nil {
		u, err = r.sealed(wire.UploadKindObservability, kernel.TraceName(kernel.RunState(rep.State)),
			func(w io.Writer) error {
				_, err := w.Write(data)
				return err //nolint:wrapcheck // sealed's own file
			})
	}
	if err == nil {
		err = r.send(ctx, rep.StateVersion, []upload{u})
	}
	if err != nil {
		_, _ = fmt.Fprintf(r.log, "infraweave: the %s trace is not saved: %v\n", rep.State, err)
		r.d.Log.WarnContext(ctx, "trace not saved", "run", r.h.Run, "state", rep.State, "error", err)
	}
}

// taken are the spans recorded since the last ones, masked as the log is once
// it has read every line so far. Without that wait a word the last lines mask
// could be in them, so a wait that fails leaves them out.
func (r *run) taken(ctx context.Context, failure string) ([]byte, error) {
	unread := r.log.Sync(ctx)
	data, err := r.spans.take(r.resource(), r.log.Masked, failure, MaxTrace)
	if unread != nil {
		return nil, unread //nolint:wrapcheck // names the log
	}
	return data, err
}

// scratch makes the run's temporary directory when its preparation did not
// get as far.
func (r *run) scratch() error {
	if r.temp != "" {
		return nil
	}
	var err error
	r.temp, err = os.MkdirTemp("", "infraweave-run-")
	return err //nolint:wrapcheck // names the path
}

func (r *run) usesTofu() bool { return r.h.Spec.Tool != nil && r.h.Spec.Tool.Name == wire.Tofu }

// variables are the run's environment, each NAME=value, with the names
// alone of the variables the worker passes through.
func (r *run) variables() []string {
	names := slices.Clone(r.env)
	for _, v := range r.passthrough(r.exposure) {
		names = append(names, v.Name)
	}
	return names
}

// toolTracing are the variables that send an OpenTofu command's spans to
// the runner; none for another tool, or when the run sets where its tool's
// telemetry goes itself.
func (r *run) toolTracing() []string {
	if r.tools == nil || !r.usesTofu() {
		return nil
	}
	names := r.variables()
	if slices.ContainsFunc(names, func(e string) bool {
		name, _, _ := strings.Cut(e, "=")
		return name == "OTEL_TRACES_EXPORTER" || strings.HasPrefix(name, "OTEL_EXPORTER_OTLP_")
	}) {
		return nil
	}
	out := []string{
		"OTEL_TRACES_EXPORTER=otlp", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=" + r.tools.url,
	}
	if !slices.ContainsFunc(names, func(e string) bool { return strings.HasPrefix(e, "USER=") || e == "USER" }) {
		out = append(out, "USER="+userName())
	}
	return out
}

// userName is the name of the runner's user, or its ID when the container
// gives it none. OpenTofu names its user in its telemetry and refuses to
// start when neither /etc/passwd nor USER has one.
func userName() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return strconv.Itoa(os.Getuid())
}

// trace begins the run's trace and listens for its tool's spans. A runner
// that can't listen records its own spans alone.
func (r *run) trace(ctx context.Context) {
	now := r.d.Now
	if now == nil {
		now = time.Now
	}
	value := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	r.spans = newSpans(ctx, value(r.h.Spec.Traceparent), value(r.h.Spec.Tracestate), now)
	var err error
	r.tools, err = collect(ctx, r.log.Masked, r.spans.received, func(err error) {
		r.d.Log.WarnContext(ctx, "tool's spans not read", "run", r.h.Run, "error", err)
	})
	if err != nil {
		r.d.Log.WarnContext(ctx, "tool's spans not collected", "run", r.h.Run, "error", err)
	}
}
