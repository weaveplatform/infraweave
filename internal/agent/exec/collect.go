package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	collectorpb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

var errCollector = errors.New("the collector refused the trace")

const (
	tracesPath  = "/v1/traces"
	otlpContent = "application/x-protobuf"
	// exportTimeout bounds one export to the operator's collector, and so
	// how long the runner waits for its last ones once the run ended.
	exportTimeout = 10 * time.Second
)

// collector takes the spans the run's tool sends, on a loopback port that
// only the run's own container reaches.
type collector struct {
	server *http.Server
	url    string
}

// collect starts a collector that masks each span and passes it to take.
//
// It always answers success: OpenTofu 1.10.0 panics when an export fails,
// which would fail the run for the sake of its trace.
func collect(ctx context.Context, masked func(string) string, take func([]*tracepb.ResourceSpans), note func(error)) (*collector, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the tool's spans: %w", err)
	}
	ok, _ := proto.Marshal(&collectorpb.ExportTraceServiceResponse{})
	routes := chi.NewRouter()
	routes.Post(tracesPath, func(w http.ResponseWriter, req *http.Request) {
		var in collectorpb.ExportTraceServiceRequest
		body, err := io.ReadAll(io.LimitReader(req.Body, MaxTrace))
		if err == nil {
			err = proto.Unmarshal(body, &in)
		}
		if err != nil {
			note(err)
		} else {
			hide(in.GetResourceSpans(), masked)
			take(in.GetResourceSpans())
		}
		w.Header().Set("Content-Type", otlpContent)
		_, _ = w.Write(ok)
	})
	c := &collector{
		server: &http.Server{Handler: routes, ReadHeaderTimeout: exportTimeout},
		url:    "http://" + l.Addr().String() + tracesPath,
	}
	go func() { _ = c.server.Serve(l) }()
	return c, nil
}

func (c *collector) close() { _ = c.server.Close() }

// hide masks every text of spans.
func hide(spans []*tracepb.ResourceSpans, masked func(string) string) {
	for _, r := range spans {
		hideAll(r.GetResource().GetAttributes(), masked)
		for _, sc := range r.GetScopeSpans() {
			for _, s := range sc.GetSpans() {
				s.Name = masked(s.GetName())
				if s.GetStatus() != nil {
					s.Status.Message = masked(s.GetStatus().GetMessage())
				}
				hideAll(s.GetAttributes(), masked)
				for _, e := range s.GetEvents() {
					e.Name = masked(e.GetName())
					hideAll(e.GetAttributes(), masked)
				}
				for _, l := range s.GetLinks() {
					hideAll(l.GetAttributes(), masked)
				}
			}
		}
	}
}

func hideAll(attributes []*commonpb.KeyValue, masked func(string) string) {
	for _, a := range attributes {
		hideValue(a.GetValue(), masked)
	}
}

func hideValue(v *commonpb.AnyValue, masked func(string) string) {
	switch v := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		v.StringValue = masked(v.StringValue)
	case *commonpb.AnyValue_BytesValue:
		v.BytesValue = []byte(masked(string(v.BytesValue)))
	case *commonpb.AnyValue_ArrayValue:
		for _, e := range v.ArrayValue.GetValues() {
			hideValue(e, masked)
		}
	case *commonpb.AnyValue_KvlistValue:
		hideAll(v.KvlistValue.GetValues(), masked)
	}
}

// export sends a sampled trace's spans to the operator's collector, in the
// background, so that a slow one holds no run up.
func (r *run) export(ctx context.Context, data []byte) {
	if r.h.TracesEndpoint == "" || !r.spans.context.IsSampled() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	r.exports.Go(func() {
		if err := r.post(ctx, data); err != nil {
			r.d.Log.WarnContext(ctx, "trace not exported", "run", r.h.Run, "error", err)
		}
	})
}

func (r *run) post(ctx context.Context, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, exportTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.h.TracesEndpoint+tracesPath, bytes.NewReader(data))
	if err != nil {
		return err //nolint:wrapcheck // names the endpoint
	}
	req.Header.Set("Content-Type", otlpContent)
	client := r.d.Exports
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return err //nolint:wrapcheck // names the endpoint
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		why, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("%w: %s: %s", errCollector, res.Status, why)
	}
	return nil
}
