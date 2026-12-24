package report_test

import (
	"context"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// policyWorld is a tracked run in PLANNING whose plan policies answer out.
func policyWorld(out policyapi.Evaluation) *world {
	w := newWorld(kernel.RunTypeTracked, kernel.RunStatePlanning)
	w.svc = report.New(report.Deps{
		DB: db{}, Store: w.s, Objects: w.o, Lifecycle: w.m, Stacks: w.st,
		Policies: controlledPlanEvaluation(func(context.Context, policyapi.EvaluationRequest) (policyapi.Evaluation, error) { return out, nil }),
	})
	return w
}

func TestUnitPlanningLogEndsWithWhatThePlanPoliciesSaid(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  policyapi.Evaluation
		want string
	}{
		{"no policy attached", policyapi.Evaluation{Type: policyapi.Plan, Outcome: policyapi.NoPolicies}, "No plan policies to evaluate\n"},
		{"one silent policy", policyapi.Evaluation{
			Type: policyapi.Plan, HasPolicies: true, Outcome: policyapi.Allow,
			Plan: &policyapi.PlanDecision{}, Receipts: make([]policyapi.Receipt, 1),
		}, "Evaluated 1 plan policy\n"},
		{"every kind of message", policyapi.Evaluation{
			Type: policyapi.Plan, HasPolicies: true, Outcome: policyapi.Deny, Receipts: make([]policyapi.Receipt, 2),
			Plan: &policyapi.PlanDecision{Deny: []string{"no"}, Warn: []string{"careful"}, Info: []string{"hello", "again"}},
		}, "Evaluated 2 plan policies\nPlan policy info: hello\nPlan policy info: again\nPlan policy warning: careful\nDenied by policy: no\nFailing the run as per plan policy\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := policyWorld(tc.out)
			cut := int64(3)
			if _, err := w.send(
				t,
				workersapi.Report{StateVersion: 2, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded, Delta: &kernel.PlanDelta{Add: 1}, LogChunks: &cut},
			); err != nil {
				t.Fatal(err)
			}
			chunk, written := w.s.chunks[cut]
			if !written {
				t.Fatalf("chunks %+v, want lines %q", w.s.chunks, tc.want)
			}
			if got := w.o.contents["run-logs/"+chunk.Key]; got != tc.want || chunk.Bytes != int64(len(tc.want)) {
				t.Errorf("log %q (%d bytes), want %q", got, chunk.Bytes, tc.want)
			}
			if chunk.State != kernel.RunStatePlanning || chunk.Version != 2 || w.s.counts[2] != cut+1 {
				t.Errorf("chunk %+v of %d", chunk, w.s.counts[2])
			}
		})
	}
}

func TestUnitPlanDecisionWaitsForItsPolicyLog(t *testing.T) {
	for _, fault := range []string{"NextChunk", "IndexChunk", "CountChunks", "Put", "Commit"} {
		t.Run(fault, func(t *testing.T) {
			w := policyWorld(policyapi.Evaluation{
				Type: policyapi.Plan, HasPolicies: true, Outcome: policyapi.Allow,
				Plan: &policyapi.PlanDecision{Info: []string{"hello"}}, Receipts: make([]policyapi.Receipt, 1),
			})
			w.s.fail, w.o.fail = fault, fault
			_, err := w.send(t, workersapi.Report{StateVersion: 2, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded, Delta: &kernel.PlanDelta{Add: 1}})
			if !errors.Is(err, errDown) || len(w.m.reqs) != 0 {
				t.Errorf("report = %v after %d moves", err, len(w.m.reqs))
			}
		})
	}
}
