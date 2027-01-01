package client

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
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
	d := Doer{Dependency: GitHub, Next: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		sent = r
		if status == 0 {
			return nil, errRefused
		}
		w := httptest.NewRecorder()
		w.WriteHeader(status)
		return w.Result(), nil
	})}}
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
	resp, err := Transport{Dependency: GitHub}.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusTeapot {
		t.Errorf("answered %d", resp.StatusCode)
	}
}
