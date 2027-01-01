package http

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/diagnostics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// WithDiagnostics returns s serving runs' worker metrics from d.
func (s Server) WithDiagnostics(d *diagnostics.Service) Server {
	s.diagnostics = d
	return s
}

// RunWorkerMetrics answers what one run of the caller's account measured
// beside its stack's recent runs. The route has decided SPACE_READ on the
// run's space.
func (s Server) RunWorkerMetrics(ctx context.Context, req api.RunWorkerMetricsRequestObject) (api.RunWorkerMetricsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var days *int32
	if in := req.Params.Input; in != nil {
		days = in.ComparisonWindowDays
	}
	m, err := s.diagnostics.Metrics(ctx, p, req.RunId, days)
	if errors.Is(err, diagnostics.ErrNoMetrics) {
		return nil, problem.NotFound.Error("The run has no worker metrics; its observabilityStatus says why.") //nolint:wrapcheck // public HTTP problem
	}
	if err != nil {
		return nil, runError(err, "", req.RunId)
	}
	return api.RunWorkerMetrics200JSONResponse{Body: metricsOf(m)}, nil
}

// count is n as the API's int32 fields carry it.
func count(n int) int32 { return int32(n) } //nolint:gosec // runs, days and resources are far fewer

func metricsOf(m diagnostics.Metrics) api.RunWorkerMetrics {
	out := api.RunWorkerMetrics{
		Comparison: api.RunWorkerMetricsComparison{
			RequiredRunCount: diagnostics.RequiredRuns, RunCount: count(m.Comparison.Runs), WindowDays: count(m.Comparison.Days),
		},
		Duration:         durationOf(m.Duration),
		FailedResources:  api.RunWorkerMetricsFailedResources{Breakdown: make([]api.RunWorkerMetricsFailedResourceGroup, len(m.Failed))},
		SlowestModules:   make([]api.RunWorkerMetricsModule, len(m.Modules)),
		SlowestProviders: make([]api.RunWorkerMetricsProvider, len(m.Providers)),
		States:           make([]api.RunWorkerMetricsState, len(m.States)),
	}
	for i, f := range m.Failed {
		out.FailedResources.Count += count(f.Count)
		out.FailedResources.Breakdown[i] = api.RunWorkerMetricsFailedResourceGroup{Count: count(f.Count), ResourceType: f.Type, RunState: api.RunState(f.State)}
	}
	for i, v := range m.Modules {
		out.SlowestModules[i] = api.RunWorkerMetricsModule{InstallDurationSeconds: float32(v.Seconds), Local: v.Local(), Source: v.Source}
	}
	for i, v := range m.Providers {
		out.SlowestProviders[i] = api.RunWorkerMetricsProvider{Address: v.Address, InstallDurationSeconds: float32(v.Seconds)}
	}
	for i, v := range m.States {
		out.States[i] = stateMetricsOf(v)
	}
	return out
}

func durationOf(d diagnostics.Duration) api.RunWorkerMetricsDuration {
	out := api.RunWorkerMetricsDuration{Seconds: float32Of(d.Seconds), P95Seconds: float32Of(d.P95), P95Ratio: float32Of(d.Ratio)}
	if d.Severity != "" {
		severity := api.RunObservabilitySeverity(d.Severity)
		out.P95Severity = &severity
	}
	return out
}

func float32Of(v *float64) *float32 {
	if v == nil {
		return nil
	}
	out := float32(*v)
	return &out
}

func stateMetricsOf(m diagnostics.Measurement) api.RunWorkerMetricsState {
	hooks := make([]api.RunWorkerMetricsHook, len(m.Hooks))
	for i, h := range m.Hooks {
		hooks[i] = api.RunWorkerMetricsHook{Command: h.Command, DurationSeconds: float32(h.Seconds), Phase: h.Phase}
	}
	failures := []api.RunWorkerMetricsStateError{}
	if m.FailedRun {
		for _, e := range m.Errors {
			failures = append(failures, api.RunWorkerMetricsStateError{Message: e.Message, ResourceAddress: optional(e.Resource)})
		}
	}
	out := api.RunWorkerMetricsState{
		RunState: api.RunState(m.State.State), Duration: durationOf(m.Duration), Failed: m.FailedRun, Errors: &failures, SlowestHooks: &hooks,
	}
	if m.Resources() {
		resources := make([]api.RunWorkerMetricsResource, len(m.State.Resources))
		for i, r := range m.State.Resources {
			resources[i] = api.RunWorkerMetricsResource{Address: r.Address, DurationSeconds: float32(r.Seconds), Failed: r.Failed, ResourceType: r.Type}
		}
		out.SlowestResources = &resources
	}
	return out
}

// findingsOf is how a run went, nil until it ends. Its category and findings
// are left out without worker metrics to judge it by.
func findingsOf(v read.View) *api.RunWorkerFindings {
	if !v.Run.State.Terminal() {
		return nil
	}
	title, note := v.Outcome()
	out := &api.RunWorkerFindings{Outcome: &api.RunWorkerOutcome{Title: title, Description: note}}
	if v.Metrics != read.TracesAvailable {
		return out
	}
	category := api.RunWorkerOutcomeCategory(v.Diagnosis.Category)
	out.Outcome.Category = &category
	findings := make([]api.RunWorkerFinding, len(v.Diagnosis.Findings))
	for i, f := range v.Diagnosis.Findings {
		findings[i] = api.RunWorkerFinding{
			Type: api.RunWorkerFindingType(f.Type), Severity: api.RunObservabilitySeverity(f.Severity), Title: f.Title,
			Description: optional(f.Description), Recommendation: optional(f.Recommendation),
		}
	}
	out.Findings = &findings
	return out
}
