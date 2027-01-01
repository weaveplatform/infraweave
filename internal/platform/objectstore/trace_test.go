package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// failing is a bucket whose every operation ends with err.
type failing struct {
	Bucket

	err error
}

func (f failing) Put(context.Context, string, io.Reader, int64) (Object, error) {
	return Object{}, f.err
}

func (f failing) Get(context.Context, string) (io.ReadCloser, error) { return nil, f.err }
func (f failing) Head(context.Context, string) (int64, error)        { return 0, f.err }
func (f failing) Delete(context.Context, string) error               { return f.err }

func TestUnitSpanAttributes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want sdktrace.Status
	}{
		{nil, sdktrace.Status{}},
		{ErrNotFound, sdktrace.Status{}},
		{errors.New("503 SlowDown"), sdktrace.Status{Code: codes.Error, Description: "503 SlowDown"}},
	} {
		recorded := tracetest.NewSpanRecorder()
		ctx, _ := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorded)).Tracer("test").Start(t.Context(), "parent")
		c := Defaults()
		c.Driver, c.S3.Bucket, c.Buckets.States = "s3", "shared", "apart"
		s, err := New(c, func(string) (Bucket, error) { return failing{err: tc.err}, nil })
		if err != nil {
			t.Fatal(err)
		}
		_, put := s.Put(ctx, States, "account/the-object", strings.NewReader("s3cret"), 6)
		_, get := s.Get(ctx, Modules, "account/the-object")
		_, head := s.Head(ctx, Modules, "account/the-object")
		gone := s.Delete(ctx, Modules, "account/the-object")
		if err := errors.Join(put, get, head, gone); !errors.Is(err, tc.err) {
			t.Fatalf("answered %v", err)
		}
		spans := tracetest.SpanStubsFromReadOnlySpans(recorded.Ended())
		for i, want := range []string{"PUT states apart", "GET modules shared", "HEAD modules shared", "DELETE modules shared"} {
			if i >= len(spans) {
				t.Fatalf("%d spans, want 4", len(spans))
			}
			bucket := ""
			for _, a := range spans[i].Attributes {
				if a.Key == "infraweave.objectstore.bucket" {
					bucket = a.Value.AsString()
				}
			}
			if got := spans[i].Name + " " + bucket; got != want || spans[i].Status != tc.want {
				t.Errorf("span %q with %+v, want %q with %+v", got, spans[i].Status, want, tc.want)
			}
			if text := fmt.Sprint(spans[i].Attributes); strings.Contains(text, "the-object") || strings.Contains(text, "s3cret") {
				t.Errorf("the span names or holds the object: %s", text)
			}
		}
	}
}
