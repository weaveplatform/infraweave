package assembly

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// modulePolicies is the policies domain with one policy attached to a
// module, of the type kind, which decides decision.
type modulePolicies struct {
	kind     policyapi.Type
	decision policyapi.Evaluation
	// policy is the attached policy.
	policy kernel.ULID
	// requests are the evaluations asked for kind, and facts what each
	// input was built from.
	requests []policyapi.EvaluationRequest
	facts    []policyapi.RunInputFacts
}

func (p *modulePolicies) Evaluate(ctx context.Context, r policyapi.EvaluationRequest) (policyapi.Evaluation, error) {
	if r.Type != p.kind || p.decision.Outcome == policyapi.NoPolicies {
		return policyapi.Evaluation{Type: r.Type, Outcome: policyapi.NoPolicies}, nil
	}
	p.requests = append(p.requests, r)
	if p.kind != policyapi.Plan {
		// A plan's input needs the plan a worker uploads.
		if _, err := r.BuildInput(ctx); err != nil {
			return policyapi.Evaluation{}, err
		}
	}
	out := p.decision
	out.Type, out.HasPolicies = p.kind, true
	decision := map[string][]string{"deny": {}, "warn": {}, "info": {}}
	if out.Plan != nil {
		decision["deny"], decision["warn"] = append([]string{}, out.Plan.Deny...), append([]string{}, out.Plan.Warn...)
	}
	raw, err := json.Marshal(decision)
	out.Receipts = []policyapi.Receipt{{
		ID: kernel.NewULID(), Policy: p.policy, PolicyName: "Module policy", PolicyVersion: 1, Type: p.kind, Engine: "REGO_V1",
		Outcome: out.Outcome, Decision: raw, CreatedAt: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
	}}
	return out, err
}

func (p *modulePolicies) BuildRunInput(_ context.Context, f policyapi.RunInputFacts) (json.RawMessage, error) {
	p.facts = append(p.facts, f)
	return json.RawMessage(`{}`), nil
}

func (*modulePolicies) PolicySpace(_ context.Context, _ kernel.AccountID, id kernel.ULID) (accessapi.PolicySpace, error) {
	return accessapi.PolicySpace{ID: id, Slug: "team", Name: "Team"}, nil
}

func (*modulePolicies) PoolMetadata(_ context.Context, _ kernel.AccountID, id kernel.ULID) (workersapi.PoolMetadata, error) {
	return workersapi.PoolMetadata{ID: id, Name: "private"}, nil
}

// newPolicedTestRuns is a world whose module has p attached.
func newPolicedTestRuns(t *testing.T, p *modulePolicies) *testRuns {
	t.Helper()
	p.policy = kernel.NewULID()
	w := newTestRuns(t, func(d *Deps) {
		d.Objects = &memObjects{data: map[string][]byte{}}
		d.PolicyEvaluator, d.PolicyInputs, d.PolicySpaces, d.PolicyPools = p, p, p, p
	})
	w.module.Labels, w.module.WorkflowTool = []string{"network"}, "OPEN_TOFU"
	w.module.TrackedCommit = runsapi.Commit{Hash: "head", Branch: "main", Message: "newer", AuthorName: "Alice", Timestamp: w.clock()}
	return w
}

// judged checks that every evaluation p was asked for named w's module and
// run.
func (p *modulePolicies) judged(t *testing.T, w *testRuns, run kernel.ULID) {
	t.Helper()
	if len(p.requests) == 0 {
		t.Fatalf("no %s evaluation was asked for", p.kind)
	}
	for _, r := range p.requests {
		if r.Target != (policyapi.Target{Kind: policyapi.ModuleTarget, ID: w.module.ID}) || r.Run == nil || *r.Run != run {
			t.Errorf("the evaluation was on %+v for the run %v, want the module %s and the run %s", r.Target, r.Run, w.module.ID, run)
		}
	}
	for _, f := range p.facts {
		if f.Module == nil || f.Module.ID != w.module.Slug || !f.Stack.ID.IsZero() || f.Module.Space.ID != "team" ||
			f.Module.WorkerPool == nil || *f.Module.WorkerPool.Name.Value != "private" || !slices.Equal(f.Module.Labels, w.module.Labels) {
			t.Errorf("the input is built from the module %+v and the stack %+v, want the run's module alone", f.Module, f.Stack)
		}
		if f.Run.Type != kernel.RunTypeTesting || f.Run.Command.Value == nil || *f.Run.Command.Value != "" {
			t.Errorf("the input's run is %+v, want TESTING with an empty command", f.Run)
		}
	}
}

// warnings are the plan warnings run's receipts record.
func (w *testRuns) warnings(t *testing.T, run kernel.ULID) []string {
	t.Helper()
	outcomes, err := w.domain.store.PlanOutcomes(t.Context(), w.acct, []kernel.ULID{run})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, o := range outcomes[run] {
		out = append(out, o.Warn...)
	}
	return out
}

// needsApproval is whether run's view says it waits for an approval.
func (w *testRuns) needsApproval(t *testing.T, run kernel.ULID) bool {
	t.Helper()
	gates, err := w.domain.store.Approvals(t.Context(), w.acct, []kernel.ULID{run})
	if err != nil {
		t.Fatal(err)
	}
	return gates[run].Waiting()
}

// offered reports whether the scheduler offers a worker of the module's
// pool a run.
func (w *testRuns) offered(t *testing.T) bool {
	t.Helper()
	var ok bool
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		_, ok, err = w.domain.Scheduler().Claim(ctx, workersapi.Claim{
			Account: w.acct, Pool: *w.module.WorkerPool, Worker: kernel.NewULID(), Preparing: 5 * time.Minute,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return ok
}

// TestAccADeniedPlanFailsAModulesTestRun checks that a module's plan
// policies judge the plan of its test run: a deny fails the run in
// PLANNING, and a warning is recorded and holds nothing.
//
// ref: Spacelift as observed, 2026-12-19: a denied TESTING run is PLANNING>FAILED, "denied by plan policy"; a warning goes on to APPLYING
func TestAccADeniedPlanFailsAModulesTestRun(t *testing.T) {
	planned := func(t *testing.T, w *testRuns) (kernel.ULID, workersapi.Step) {
		t.Helper()
		run, _, s := w.planning(t)
		s, err := w.report(t, run, workersapi.Report{
			StateVersion: s.StateVersion, State: kernel.RunStatePlanning, Event: workersapi.ReportSucceeded,
			Delta: &kernel.PlanDelta{Add: 1, Resources: 1},
		})
		if err != nil {
			t.Fatal(err)
		}
		return run, s
	}
	t.Run("deny", func(t *testing.T) {
		p := &modulePolicies{kind: policyapi.Plan, decision: policyapi.Evaluation{Outcome: policyapi.Deny, Plan: &policyapi.PlanDecision{Deny: []string{"no"}}}}
		w := newPolicedTestRuns(t, p)
		run, s := planned(t, w)
		p.judged(t, w, run)
		if s.State != kernel.RunStateFailed || w.note(run, kernel.RunStateFailed) != "denied by plan policy" {
			t.Errorf("the run is %s, noted %q, want FAILED, denied by plan policy", s.State, w.note(run, kernel.RunStateFailed))
		}
	})
	t.Run("warn", func(t *testing.T) {
		p := &modulePolicies{kind: policyapi.Plan, decision: policyapi.Evaluation{Outcome: policyapi.Allow, Plan: &policyapi.PlanDecision{Warn: []string{"careful"}}}}
		w := newPolicedTestRuns(t, p)
		run, s := planned(t, w)
		p.judged(t, w, run)
		if h := w.history(t, run, s.StateVersion); s.State != kernel.RunStateApplying || slices.Contains(h, kernel.RunStateUnconfirmed) {
			t.Errorf("the run is %s after %v, want APPLYING with no confirmation", s.State, h)
		}
		if got := w.warnings(t, run); !slices.Equal(got, []string{"careful"}) {
			t.Errorf("the run's receipts warn %v, want careful", got)
		}
	})
}

// TestAccADeniedInitializationFailsAModulesTestRun checks that a denying
// initialization policy of a module fails its READY test run before a
// worker takes it.
//
// ref: Spacelift as observed, 2026-12-19: QUEUED>READY>FAILED, "job assignment failed: denied by 1 initialization policy"
func TestAccADeniedInitializationFailsAModulesTestRun(t *testing.T) {
	p := &modulePolicies{kind: policyapi.Initialization, decision: policyapi.Evaluation{Outcome: policyapi.Deny}}
	w := newPolicedTestRuns(t, p)
	run := w.create(t)
	w.walk(t)
	if w.offered(t) {
		t.Error("the denied run was handed to a worker")
	}
	p.judged(t, w, run)
	if got, want := w.note(run, kernel.RunStateFailed), "job assignment failed: denied by 1 initialization policy"; got != want {
		t.Errorf("the note into FAILED is %q, want %q", got, want)
	}
	want := []kernel.RunState{kernel.RunStateQueued, kernel.RunStateReady, kernel.RunStateFailed}
	if got := w.history(t, run, 3); !slices.Equal(got, want) {
		t.Errorf("the history is %v, want %v", got, want)
	}
}

// TestAccAModulesTestRunWaitsForApproval checks that a module's approval
// policies hold its test run in QUEUED until they approve it, and that a
// rejection fails it, still needing an approval.
//
// ref: Spacelift as observed, 2026-12-19: APPROVAL at QUEUED on a TESTING run
func TestAccAModulesTestRunWaitsForApproval(t *testing.T) {
	p := &modulePolicies{kind: policyapi.Approval, decision: policyapi.Evaluation{Outcome: policyapi.Undecided}}
	w := newPolicedTestRuns(t, p)
	run := w.create(t)
	w.walk(t)
	p.judged(t, w, run)
	if f := p.facts[0]; f.ModuleTrackedCommit.Value == nil || *f.ModuleTrackedCommit.Value.Hash.Value != "head" ||
		f.ModuleWorkflowTool.Value == nil || *f.ModuleWorkflowTool.Value != "OPEN_TOFU" {
		t.Errorf("the input's tracked commit is %+v and tool %+v, want the head and OPEN_TOFU", f.ModuleTrackedCommit, f.ModuleWorkflowTool)
	}
	if !w.needsApproval(t, run) || w.offered(t) {
		t.Error("the undecided run is offered to a worker or needs no approval")
	}

	// changed tells the domain a policy changed and works the jobs that
	// follow.
	changed := func() {
		t.Helper()
		doc, err := json.Marshal(policyapi.Changed{Policy: p.policy, Change: policyapi.ChangeUpdated})
		if err != nil {
			t.Fatal(err)
		}
		reconciler := w.domain.approvalReconciler
		if err := w.in(t, func(ctx context.Context) error {
			_, err := w.jobs.EnqueueTx(ctx, queue.Kind{Name: "test.change", Queue: queue.Default, Policy: queue.Coalesce}, nil, queue.UniqueKey("change"))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct {
			kind   string
			handle queue.Handler
		}{
			{"test.change", func(ctx context.Context, j queue.Job) error {
				return reconciler.Changed(ctx, outbox.Event{Account: w.acct.ULID, Kind: policyapi.ChangedKind, Document: doc}, j)
			}},
			{"run.approval.scan", reconciler.Scan},
			{"run.approval.reevaluate", reconciler.Reevaluate},
		} {
			jobs, err := w.jobs.Claim(t.Context(), queue.Default, []string{step.kind}, 10, time.Minute, "test")
			if err != nil || len(jobs) != 1 {
				t.Fatalf("claimed %d %s jobs, %v; want 1", len(jobs), step.kind, err)
			}
			if err := step.handle(t.Context(), jobs[0]); err != nil {
				t.Fatalf("%s = %v", step.kind, err)
			}
		}
	}

	p.decision.Outcome = policyapi.Approve
	changed()
	p.judged(t, w, run)
	if !w.offered(t) || w.needsApproval(t, run) {
		t.Error("the approved run is not offered to a worker, or needs an approval")
	}

	p.requests, p.facts = nil, nil
	p.decision.Outcome = policyapi.Reject
	rejected := w.create(t)
	w.walk(t)
	p.judged(t, w, rejected)
	if got, want := w.note(rejected, kernel.RunStateFailed), "Run rejected by approval policies"; got != want {
		t.Errorf("the note into FAILED is %q, want %q", got, want)
	}
	if !w.needsApproval(t, rejected) {
		t.Error("the rejected run needs no approval, want it to")
	}

	p.decision.Outcome = policyapi.NoPolicies
	free := w.create(t)
	w.walk(t)
	if w.needsApproval(t, free) || !w.offered(t) {
		t.Error("with no approval policy the run was held")
	}
}
