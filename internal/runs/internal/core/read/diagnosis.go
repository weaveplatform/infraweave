package read

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// Severity says how much attention a measurement needs.
type Severity string

// The severities, from nothing to act on to worth acting on.
const (
	SeverityNone  Severity = "NONE"
	SeverityMinor Severity = "MINOR"
	SeverityMajor Severity = "MAJOR"
)

// OutcomeCategory is how a run went.
type OutcomeCategory string

// The categories, from best to worst.
const (
	OutcomeHealthy     OutcomeCategory = "Healthy"
	OutcomeFinished    OutcomeCategory = "Finished"
	OutcomeSlow        OutcomeCategory = "Slow"
	OutcomeInterrupted OutcomeCategory = "Interrupted"
	OutcomeFailed      OutcomeCategory = "Failed"
)

// FindingType is a kind of Finding.
type FindingType string

// The kinds of finding.
const (
	FindingProviderChange    FindingType = "ProviderVersionChange"
	FindingProviderConflict  FindingType = "ProviderVersionConflict"
	FindingProviderDuplicate FindingType = "ProviderRegistryDuplicate"
	FindingSlowInstall       FindingType = "SlowProviderInstallCacheDisabled"
	FindingSlowState         FindingType = "SlowState"
)

// Finding is one thing that stands out in a run.
type Finding struct {
	Type           FindingType `json:"type"`
	Severity       Severity    `json:"severity"`
	Title          string      `json:"title"`
	Description    string      `json:"description"`
	Recommendation string      `json:"recommendation"`
}

// Diagnosis is how a run that ended went, as its figures say. The rest is
// empty when it was not Measured: it had no spans.
type Diagnosis struct {
	Measured bool
	Category OutcomeCategory
	Findings []Finding
}

// MetricsNotEligibleTerraform is a run of Terraform, which records nothing.
const MetricsNotEligibleTerraform TraceStatus = "NOT_ELIGIBLE_TERRAFORM_VENDOR"

// measuring is how long after a run's end its figures are expected.
const measuring = time.Hour

// MetricsStatusOf is how complete the worker metrics of r are at now, whose
// transitions are history; d is its diagnosis, nil before it has one.
func MetricsStatusOf(r lifecycle.Run, history []lifecycle.Step, d *Diagnosis, now time.Time) TraceStatus {
	ended := r.State.Terminal()
	switch {
	case ended && !reachedWorker(history):
		return TracesNotEligible
	case r.ResolvedConfig.UsesTerraform():
		return MetricsNotEligibleTerraform
	case (ended || r.ResolvedConfig != nil) && !r.ResolvedConfig.RecordsSpans():
		return TracesNotEligible
	case !ended:
		return TracesProcessing
	case d != nil && d.Measured:
		return TracesAvailable
	case d != nil || r.LogsDeletedAt != nil || now.Sub(r.StateChangedAt) > measuring:
		return TracesUnavailable
	}
	return TracesProcessing
}

func reachedWorker(history []lifecycle.Step) bool {
	return slices.ContainsFunc(history, func(st lifecycle.Step) bool { return st.State == kernel.RunStatePreparing })
}

// FailedIn is the state r was in when it failed, empty when it didn't fail.
// A test run goes on to destroy its resources after the state it failed in.
func FailedIn(r lifecycle.Run, history []lifecycle.Step) kernel.RunState {
	if r.State != kernel.RunStateFailed || len(history) < 2 {
		return ""
	}
	if r.FailedIn != "" {
		return r.FailedIn
	}
	return history[len(history)-2].State
}

// Phase is what a run does in state, in words: "planning".
func Phase(state kernel.RunState) string {
	return strings.ToLower(strings.ReplaceAll(string(state), "_", " "))
}

// Outcome is how a run that ended did so, in a few words, and the note on
// its last transition.
func (v View) Outcome() (title string, note *string) {
	if n := len(v.History); n > 0 {
		note = v.History[n-1].Note
	}
	if in := FailedIn(v.Run, v.History); in.OnWorker() {
		return "Failed during " + Phase(in), note
	}
	title = Phase(v.Run.State)
	return strings.ToUpper(title[:1]) + title[1:], note
}

// diagnosed are the metrics status and the diagnosis of each of acct's runs.
func (s *Service) diagnosed(
	ctx context.Context,
	acct kernel.AccountID,
	runs []lifecycle.Run,
	histories map[kernel.ULID][]lifecycle.Step,
) (map[kernel.ULID]TraceStatus, map[kernel.ULID]Diagnosis, error) {
	var ended []kernel.ULID
	for _, r := range runs {
		if r.State.Terminal() && r.ResolvedConfig.RecordsSpans() {
			ended = append(ended, r.ID)
		}
	}
	found := map[kernel.ULID]Diagnosis{}
	if len(ended) > 0 {
		var err error
		if found, err = s.d.Store.Diagnoses(ctx, acct, ended); err != nil {
			return nil, nil, err //nolint:wrapcheck // the store names the read
		}
	}
	out := make(map[kernel.ULID]TraceStatus, len(runs))
	for _, r := range runs {
		var d *Diagnosis
		if v, ok := found[r.ID]; ok {
			d = &v
		}
		out[r.ID] = MetricsStatusOf(r, histories[r.ID], d, s.now())
	}
	return out, found, nil
}
