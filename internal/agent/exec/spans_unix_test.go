//go:build unix

package exec_test

import (
	"encoding/hex"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	collectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

const (
	askedTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	askedSpan  = "00f067aa0ba902b7"
)

// tracingTool is fakeTool as tofu, which also posts $SPANS to the traces
// endpoint it is given, as OpenTofu exports its spans, and refuses to start
// when it is given one and can't name its user.
var tracingTool = strings.Replace(fakeTool, `eval "exit`,
	`[ "${OTEL_TRACES_EXPORTER:-}" = otlp ] && [ -z "${USER:-}" ] && exit 1
[ "$1" = plan ] && [ -n "${OTEL_EXPORTER_OTLP_TRACES_ENDPOINT:-}" ] && curl -sf -o /dev/null --data-binary "@$SPANS" "$OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
eval "exit`, 1)

// tofu makes w's run an OpenTofu run whose plan sends the span "tool" with
// the status text message.
func (w *world) tofu(message string) {
	w.t.Helper()
	bin, _, _ := strings.Cut(strings.TrimPrefix(w.environ[0], "PATH="), ":")
	if err := os.WriteFile(filepath.Join(bin, "tofu"), []byte(tracingTool), 0o755); err != nil {
		w.t.Fatal(err)
	}
	body, err := proto.Marshal(&collectorpb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{{
			Name: "tool", SpanId: []byte("toolspan"), Status: &tracepb.Status{Message: message},
		}}}},
	}}})
	if err != nil {
		w.t.Fatal(err)
	}
	path := filepath.Join(w.t.TempDir(), "spans")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.h.Spec.Tool = &wire.RunSpecTool{Name: wire.Tofu, Version: "1.11.0"}
	w.environ = append(w.environ, "SPANS="+path)
}

// spans are the spans of the trace w's run uploaded for state, by name.
func (w *world) spans(state string) map[string]*tracepb.Span {
	w.t.Helper()
	data, ok := w.w.recorded["trace-"+state+".otlp"]
	if !ok {
		return nil
	}
	return named(w.t, data)
}

func named(t *testing.T, data []byte) map[string]*tracepb.Span {
	t.Helper()
	var in tracepb.TracesData
	if err := proto.Unmarshal(data, &in); err != nil {
		t.Fatal(err)
	}
	out := map[string]*tracepb.Span{}
	for _, r := range in.GetResourceSpans() {
		for _, sc := range r.GetScopeSpans() {
			for _, s := range sc.GetSpans() {
				out[s.GetName()] = s
			}
		}
	}
	return out
}

// TestUnitExecSpans follows the trace of the request that created a run
// through its states, its hooks and its tool.
func TestUnitExecSpans(t *testing.T) {
	w := newWorld(t)
	w.tofu("the token is s3cr3t-value")
	w.h.Spec.Environment = []wire.RunSpecVariable{{Name: "TOKEN", WriteOnly: true}}
	w.h.Secrets.Environment = map[string]string{"TOKEN": "s3cr3t-value"}
	parent := "00-" + askedTrace + "-" + askedSpan + "-00"
	w.h.Spec.Traceparent = &parent
	w.h.Spec.Hooks = map[string][]string{"before_plan": {hook("before_plan", "TRACEPARENT")}}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	got := w.spans("PLANNING")
	if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, []string{"PLANNING", "before_plan 1", "run", "tool"}) {
		t.Fatalf("PLANNING's trace holds %q", names)
	}
	for name, above := range map[string]string{
		"run": askedSpan, "PLANNING": hex.EncodeToString(got["run"].GetSpanId()),
		"before_plan 1": hex.EncodeToString(got["PLANNING"].GetSpanId()),
	} {
		s := got[name]
		if hex.EncodeToString(s.GetTraceId()) != askedTrace || hex.EncodeToString(s.GetParentSpanId()) != above {
			t.Errorf("%s is %x below %x, want %s below %s", name, s.GetTraceId(), s.GetParentSpanId(), askedTrace, above)
		}
	}
	if text := got["tool"].GetStatus().GetMessage(); text != "the token is *****" {
		t.Errorf("the tool's error is kept as %q", text)
	}
	if want := "before_plan 00-" + askedTrace + "-" + hex.EncodeToString(got["before_plan 1"].GetSpanId()) + "-00"; !slices.Contains(w.traced(), want) {
		t.Errorf("no %q in %q", want, w.traced())
	}
	if first := w.spans("INITIALIZING"); string(first["run"].GetSpanId()) != string(got["run"].GetSpanId()) {
		t.Errorf("the states' root spans are %x and %x", first["run"].GetSpanId(), got["run"].GetSpanId())
	}
}

// attribute is the text or the boolean of one of a span's attributes, nil
// when it has none.
func attribute(s *tracepb.Span, key string) any {
	for _, a := range s.GetAttributes() {
		if a.GetKey() != key {
			continue
		}
		if b, ok := a.GetValue().GetValue().(*commonpb.AnyValue_BoolValue); ok {
			return b.BoolValue
		}
		return a.GetValue().GetStringValue()
	}
	return nil
}

func TestUnitExecSpansNameHooksAndTheProviderCache(t *testing.T) {
	for _, c := range []struct {
		cache string
		want  any
	}{{"", false}, {"/cache", true}} {
		w := newWorld(t)
		w.tofu("")
		w.h.Spec.Environment = []wire.RunSpecVariable{{Name: "TOKEN", WriteOnly: true}, {Name: "TF_PLUGIN_CACHE_DIR", Value: &c.cache}}
		w.h.Secrets.Environment = map[string]string{"TOKEN": "s3cr3t-value"}
		w.h.Spec.Hooks = map[string][]string{"before_plan": {": s3cr3t-value", ": " + strings.Repeat("é", 300)}}
		if err := w.run(); err != nil {
			t.Fatal(err)
		}
		got := w.spans("PLANNING")
		if command := attribute(got["before_plan 1"], kernel.HookCommandAttribute); command != ": *****" {
			t.Errorf("the hook's command is kept as %q", command)
		}
		if command := attribute(got["before_plan 2"], kernel.HookCommandAttribute); command != ": "+strings.Repeat("é", 198)+"…" {
			t.Errorf("a long command is kept as %q", command)
		}
		if cached := attribute(got["PLANNING"], kernel.ProviderCacheAttribute); cached != c.want {
			t.Errorf("with the cache %q the span says %v", c.cache, cached)
		}
	}
	w := newWorld(t)
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if cached := attribute(w.spans("PLANNING")["PLANNING"], kernel.ProviderCacheAttribute); cached != nil {
		t.Errorf("a run of another tool says %v", cached)
	}
}

// A word that ::add-mask names is in the hooks that came before it took
// effect, and in the hook that names it.
func TestUnitExecSpansHideWhatARunMasks(t *testing.T) {
	w := newWorld(t)
	w.h.Spec.Hooks = map[string][]string{"before_plan": {
		": m4sk-w0rd", ": " + strings.Repeat("x", 195) + "m4sk-w0rd", "echo ::add-mask m4sk-w0rd",
	}}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	got := w.spans("PLANNING")
	for hook, want := range map[string]string{
		"before_plan 1": ": *****", "before_plan 2": ": " + strings.Repeat("x", 195) + "***…", "before_plan 3": "echo ::add-mask *****",
	} {
		if command := attribute(got[hook], kernel.HookCommandAttribute); command != want {
			t.Errorf("the command of %s is kept as %q", hook, command)
		}
	}
}

func TestUnitExecSpansOfAFailure(t *testing.T) {
	w := newWorld(t)
	w.h.Spec.Hooks = map[string][]string{"before_init": {"(exit 3)"}}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	got := w.spans("INITIALIZING")
	for _, name := range []string{"run", "INITIALIZING", "before_init 1"} {
		if s := got[name].GetStatus(); s.GetCode() != tracepb.Status_STATUS_CODE_ERROR || !strings.Contains(s.GetMessage(), "exit status 3") {
			t.Errorf("%s ended as %v", name, s)
		}
	}
	if len(got["run"].GetTraceId()) != 16 || len(got["run"].GetParentSpanId()) != 0 {
		t.Errorf("a run with no trace to continue begins %x below %x", got["run"].GetTraceId(), got["run"].GetParentSpanId())
	}
}

// TestUnitExecSpansSentElsewhere leaves a tool whose telemetry the run
// configures itself alone.
func TestUnitExecSpansSentElsewhere(t *testing.T) {
	w := newWorld(t)
	w.tofu("")
	none := "none"
	w.h.Spec.Environment = []wire.RunSpecVariable{{Name: "OTEL_TRACES_EXPORTER", Value: &none}}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if got := w.spans("PLANNING"); got["tool"] != nil || got["PLANNING"] == nil {
		t.Errorf("PLANNING's trace holds %v", got)
	}
}

func TestUnitExecSpansExported(t *testing.T) {
	for flags, sampled := range map[string]bool{"00": false, "01": true} {
		bodies := make(chan []byte, 10)
		operator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if r.URL.Path == "/v1/traces" {
				bodies <- b
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		w := newWorld(t)
		parent := "00-" + askedTrace + "-" + askedSpan + "-" + flags
		w.h.Spec.Traceparent, w.h.TracesEndpoint = &parent, operator.URL
		w.logs = &lockedBuffer{}
		if err := w.run(); err != nil {
			t.Fatal(err)
		}
		operator.Close()
		close(bodies)
		got := map[string]bool{}
		for b := range bodies {
			for name := range named(t, b) {
				got[name] = true
			}
		}
		if got["INITIALIZING"] != sampled || got["PLANNING"] != sampled || w.spans("PLANNING") == nil {
			t.Errorf("flags %s: exported %v, and uploaded %v", flags, got, w.spans("PLANNING"))
		}
		if refused := regexp.MustCompile("trace not exported.*503").MatchString(w.logs.String()); refused != sampled {
			t.Errorf("flags %s: the collector's refusal is logged: %v", flags, refused)
		}
	}
}
