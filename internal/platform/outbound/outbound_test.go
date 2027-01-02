package outbound

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

var errRefused = errors.New("connection refused")

// send sends one request with credentials everywhere one can hide, through
// Doer and so through Transport, below a sampled span, and answers its span
// and what the system was sent.
func send(t *testing.T, status int) (tracetest.SpanStub, *http.Request) {
	t.Helper()
	recorded := tracetest.NewSpanRecorder()
	ctx, parent := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorded)).Tracer("test").Start(t.Context(), "parent")
	var sent *http.Request
	d := Wrap(GitHub, &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		sent = r
		if status == 0 {
			return nil, errRefused
		}
		w := httptest.NewRecorder()
		w.WriteHeader(status)
		return w.Result(), nil
	})})
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://user:s3cret@api.example/s3cret?token=s3cret", strings.NewReader("s3cret"))
	r.RequestURI = ""
	r.Header.Set("Authorization", "Bearer s3cret")
	resp, err := d.Do(r)
	if status == 0 != errors.Is(err, errRefused) {
		t.Fatalf("answered %v", err)
	}
	if resp != nil {
		_ = resp.Body.Close()
	}
	ended := tracetest.SpanStubsFromReadOnlySpans(recorded.Ended())
	if len(ended) != 1 || ended[0].Parent.SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("recorded %+v, want one span below the caller's", ended)
	}
	return ended[0], sent
}

func TestUnitSpanAttributes(t *testing.T) {
	t.Parallel()
	for status, want := range map[int]codes.Code{200: codes.Unset, 302: codes.Unset, 404: codes.Error, 503: codes.Error, 0: codes.Error} {
		span, sent := send(t, status)
		got := map[string]string{}
		for _, a := range span.Attributes {
			got[string(a.Key)] = a.Value.String()
		}
		expected := map[string]string{
			"infraweave.dependency": "vcs.github", "http.request.method": "GET", "server.address": "api.example",
		}
		if status != 0 {
			expected["http.response.status_code"] = fmt.Sprint(status)
		}
		if fmt.Sprint(got) != fmt.Sprint(expected) || span.Status.Code != want {
			t.Errorf("%d: the span has %v and %v, want %v and %v", status, got, span.Status, expected, want)
		}
		if status == 0 && !strings.Contains(span.Status.Description, "connection refused") {
			t.Errorf("the span does not say why: %+v", span.Status)
		}
		if sent.Header.Get("Traceparent") != "" {
			t.Error("the system is sent the trace context")
		}
	}
}

func TestUnitARequestOutsideATraceIsSent(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	t.Cleanup(srv.Close)
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := Transport(GitHub, nil).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusTeapot {
		t.Errorf("answered %d", resp.StatusCode)
	}
}

// TestUnitCallsAreCounted makes each outcome and reads what the meter holds.
func TestUnitCallsAreCounted(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	if err := Measure(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { instruments.Store(nil) })
	want := map[string]int64{}
	for status, outcome := range map[int]string{
		200: "ok", 204: "ok", 304: "ok", 401: "unauthorized", 403: "unauthorized", 429: "throttled",
		400: "client_error", 404: "client_error", 500: "server_error", 503: "server_error", 0: "unreachable",
	} {
		send(t, status)
		want[outcome]++
	}
	var all metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &all); err != nil {
		t.Fatal(err)
	}
	got, timed := map[string]int64{}, uint64(0)
	for _, m := range all.ScopeMetrics[0].Metrics {
		switch data := m.Data.(type) {
		case metricdata.Sum[int64]:
			if m.Name != "infraweave.dependency.requests" {
				t.Errorf("counted in %s", m.Name)
			}
			for _, p := range data.DataPoints {
				outcome, _ := p.Attributes.Value("outcome")
				got[outcome.AsString()] += p.Value
				if !p.Attributes.Equals(new(attribute.NewSet(attribute.String("dependency", "vcs.github"), attribute.String("outcome", outcome.AsString())))) {
					t.Errorf("labelled %v", p.Attributes.ToSlice())
				}
			}
		case metricdata.Histogram[float64]:
			for _, p := range data.DataPoints {
				timed += p.Count
				if m.Name != "infraweave.dependency.duration" || m.Unit != "s" || p.Attributes.Len() != 1 {
					t.Errorf("timed in %s %s by %v", m.Name, m.Unit, p.Attributes.ToSlice())
				}
			}
		}
	}
	if !maps.Equal(got, want) || timed != 11 {
		t.Errorf("counted %v and timed %d, want %v", got, timed, want)
	}
}

func TestUnitAnUnlistedDependencyIsRefused(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("a transport was built for a name that is not listed")
		}
	}()
	Transport("vcs.sourceforge", nil)
}

// bypass is how code could make a client that the layer does not see. The
// short forms, such as http.Get, are noctx's to refuse.
var bypass = regexp.MustCompile(`http\.(?:Client\{|Transport\{|DefaultTransport\b|DefaultClient\b)`)

// TestUnitOutgoingClientsAreMeasured reads the server's sources for a client
// or a transport that is made outside this package.
func TestUnitOutgoingClientsAreMeasured(t *testing.T) {
	t.Parallel()
	root := repofiles.Root(t)
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		if d.IsDir() {
			switch name {
			case "internal/agent", "internal/devtools", "internal/platform/egress", "internal/platform/outbound":
				return fs.SkipDir
			}
			if strings.HasSuffix(name, "fake") || strings.HasSuffix(name, "test") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".gen.go") {
			return nil
		}
		source, err := repofiles.Read(t, path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(source), "\n") {
			code, _, _ := strings.Cut(line, "//")
			if found := bypass.FindString(code); found != "" {
				t.Errorf("%s:%d uses %s: build the client with the outbound package, which measures its calls", name, i+1, strings.TrimSuffix(found, "{"))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
