package http

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// TestUnitRunWorkerFindings renders no outcome before a run ends, one
// without a category when the run has no metrics, and every finding beside
// the category when it has.
func TestUnitRunWorkerFindings(t *testing.T) {
	view := read.View{Run: lifecycle.Run{State: kernel.RunStatePlanning}, Metrics: read.TracesProcessing}
	if got := findingsOf(view); got != nil {
		t.Errorf("a run on a worker = %+v", got)
	}
	view.Run.State = kernel.RunStateFinished
	if got := findingsOf(view); got == nil || got.Outcome.Title != "Finished" || got.Outcome.Category != nil || got.Findings != nil {
		t.Errorf("a run without metrics = %+v", got)
	}
	view.Metrics = read.TracesAvailable
	view.Diagnosis = read.Diagnosis{Measured: true, Category: read.OutcomeSlow, Findings: []read.Finding{
		{Type: read.FindingSlowState, Severity: read.SeverityMajor, Title: "Slow applying", Description: "d"},
	}}
	got := findingsOf(view)
	if got.Outcome.Category == nil || *got.Outcome.Category != api.RunWorkerOutcomeCategory("Slow") || got.Findings == nil || len(*got.Findings) != 1 {
		t.Fatalf("a measured run = %+v", got)
	}
	f := (*got.Findings)[0]
	if !f.Type.Valid() || !f.Severity.Valid() || f.Title != "Slow applying" || f.Description == nil || f.Recommendation != nil {
		t.Errorf("finding = %+v", f)
	}
}

// TestUnitDiagnosisEnums holds the outcomes, findings and severities to
// what the API's types accept.
func TestUnitDiagnosisEnums(t *testing.T) {
	for _, c := range []read.OutcomeCategory{read.OutcomeHealthy, read.OutcomeFinished, read.OutcomeSlow, read.OutcomeInterrupted, read.OutcomeFailed} {
		if !api.RunWorkerOutcomeCategory(c).Valid() {
			t.Errorf("the API has no category %s", c)
		}
	}
	for _, f := range []read.FindingType{
		read.FindingProviderChange, read.FindingProviderConflict, read.FindingProviderDuplicate, read.FindingSlowInstall, read.FindingSlowState,
	} {
		if !api.RunWorkerFindingType(f).Valid() {
			t.Errorf("the API has no finding %s", f)
		}
	}
	for _, s := range []read.Severity{read.SeverityNone, read.SeverityMinor, read.SeverityMajor} {
		if !api.RunObservabilitySeverity(s).Valid() {
			t.Errorf("the API has no severity %s", s)
		}
	}
}
