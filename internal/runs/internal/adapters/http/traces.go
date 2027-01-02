package http

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
)

// WithTraces returns s serving runs' spans from t.
func (s Server) WithTraces(t *traces.Service) Server {
	s.traces = t
	return s
}

// traced is v as the API answers one run, with where its trace downloads from.
func (s Server) traced(ctx context.Context, v read.View) (api.Run, error) {
	out := runOf(v)
	d, err := s.traces.JaegerFile(ctx, v.Run, v.Traces)
	if err != nil || d == nil {
		return out, err //nolint:wrapcheck // traces names the object
	}
	body := downloadOf(*d)
	out.OtelTraceForJaegerDownloadURL = &body
	return out, nil
}

// RunTraceSpans answers a page of the spans of one run of the caller's
// account. The route has decided SPACE_READ on the run's space.
func (s Server) RunTraceSpans(ctx context.Context, req api.RunTraceSpansRequestObject) (api.RunTraceSpansResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var f traces.Filter
	if in := req.Params.Input; in != nil {
		f = traces.Filter{
			TraceID: deref(in.TraceId), ParentSpanID: deref(in.ParentSpanId), NameContains: deref(in.NameContains),
			Type: string(deref(in.SpanType)), State: kernel.RunState(deref(in.State)),
			MinDuration: time.Duration(float64(deref(in.MinDurationSeconds)) * float64(time.Second)),
			ErrorsOnly:  deref(in.ErrorsOnly), Token: deref(in.Token),
		}
	}
	page, err := s.traces.Spans(ctx, p, req.RunId, f)
	if errors.Is(err, traces.ErrToken) {
		return nil, problem.InvalidCursor.Error("The token is not one that a page of spans answered.") //nolint:wrapcheck // public HTTP problem
	}
	if err != nil {
		return nil, runError(err, "", req.RunId)
	}
	out := api.RunTraceSpansResult{
		HasMore: page.Next != "", NextToken: optional(page.Next), Spans: make([]api.RunTraceSpan, len(page.Spans)),
		TotalCount: int32(page.Total), //nolint:gosec // a run's stored spans are far fewer
	}
	for i, sp := range page.Spans {
		out.Spans[i] = api.RunTraceSpan{
			TraceId: sp.TraceID, SpanId: sp.SpanID, ParentSpanId: optional(sp.ParentSpanID),
			Name: sp.Name, Scope: sp.Scope, State: api.RunState(sp.State), Status: api.RunTraceSpanStatusUNSET,
			StartTime: unix(sp.Start.Unix()), DurationSeconds: float32(sp.Duration.Seconds()),
			Attributes: sp.Attributes, Events: sp.Events,
			ChildCount: int32(sp.Children), //nolint:gosec // as above
		}
		if sp.Type != "" {
			kind := api.RunTraceSpanType(sp.Type)
			out.Spans[i].Type = &kind
		}
		switch {
		case sp.Failed:
			out.Spans[i].Status, out.Spans[i].StatusMessage = api.RunTraceSpanStatusERROR, optional(sp.Message)
		case sp.OK:
			out.Spans[i].Status = api.RunTraceSpanStatusOK
		}
	}
	return api.RunTraceSpans200JSONResponse{Body: out}, nil
}
