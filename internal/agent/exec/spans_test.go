package exec

import (
	"strings"
	"testing"
	"time"

	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// sent is one export of the tool's spans, each of size bytes of name and
// lasting as many seconds as its place, from 1.
func sent(size int, n int) []*tracepb.ResourceSpans {
	out := make([]*tracepb.Span, n)
	for i := range out {
		out[i] = &tracepb.Span{
			Name: strings.Repeat("x", size), SpanId: []byte{byte(i + 1)},
			StartTimeUnixNano: 1, EndTimeUnixNano: 1 + uint64(time.Duration(i+1)*time.Second), //nolint:gosec // small
		}
	}
	return []*tracepb.ResourceSpans{{Resource: &resourcepb.Resource{}, ScopeSpans: []*tracepb.ScopeSpans{{Spans: out}}}}
}

func TestUnitSpanLimit(t *testing.T) {
	s := newSpans(t.Context(), "", "", time.Now)
	s.begin(wire.WorkerStatePLANNING)
	s.beginHook("before_plan 1", "true")
	s.endHook("")
	s.received(sent(1000, 10))
	const limit = 5000
	data, err := s.take(nil, strings.Clone, "", limit)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > limit {
		t.Errorf("the object is %d bytes, over %d", len(data), limit)
	}
	var got tracepb.TracesData
	if err := proto.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	own := got.GetResourceSpans()[0].GetScopeSpans()[0].GetSpans()
	names := make([]string, 0, len(own))
	var dropped int64
	for _, sp := range own {
		names = append(names, sp.GetName())
		for _, a := range sp.GetAttributes() {
			if a.GetKey() == kernel.SpansDroppedAttribute {
				dropped = a.GetValue().GetIntValue()
				if sp.GetName() != "PLANNING" {
					t.Errorf("%s says what was dropped", sp.GetName())
				}
			}
		}
	}
	if strings.Join(names, ", ") != "run, before_plan 1, PLANNING" {
		t.Errorf("the runner's spans are %q", names)
	}
	kept := got.GetResourceSpans()[1].GetScopeSpans()[0].GetSpans()
	if len(kept) == 0 || int64(len(kept))+dropped != 10 {
		t.Fatalf("%d of 10 spans are kept and %d counted as dropped", len(kept), dropped)
	}
	for _, sp := range kept {
		if int64(sp.GetSpanId()[0]) <= dropped {
			t.Errorf("a span of %d s is kept, and a longer one dropped", sp.GetSpanId()[0])
		}
	}

	if data, err = s.take(nil, strings.Clone, "", limit); err != nil || len(data) > 1000 {
		t.Errorf("the next take holds %d bytes of the last one's spans, %v", len(data), err)
	}
}

// A tool's span can come before the run masks a word in it.
func TestUnitSpansHideWhatIsMaskedLater(t *testing.T) {
	s := newSpans(t.Context(), "", "", time.Now)
	s.begin(wire.WorkerStatePLANNING)
	s.received([]*tracepb.ResourceSpans{{ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{{Name: "read m4sk-w0rd"}}}}}})
	masked := func(text string) string { return strings.ReplaceAll(text, "m4sk-w0rd", "*****") }
	data, err := s.take(nil, masked, "no m4sk-w0rd", MaxTrace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "m4sk-w0rd") || !strings.Contains(string(data), "read *****") || !strings.Contains(string(data), "no *****") {
		t.Errorf("the spans are kept as %q", data)
	}
}

func TestUnitSpansAreBoundedAsTheyCome(t *testing.T) {
	s := newSpans(t.Context(), "", "", time.Now)
	s.begin(wire.WorkerStatePLANNING)
	for range 3 {
		s.received(sent(1<<20, 50))
	}
	if s.size > 2*MaxTrace || s.dropped == 0 {
		t.Errorf("%d bytes are held and %d spans dropped", s.size, s.dropped)
	}
}
