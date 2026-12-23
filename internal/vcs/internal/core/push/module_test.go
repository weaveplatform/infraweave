package push

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/intake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// pushModules is one module of the registry, which records each push it
// is handed.
type pushModules struct {
	registryapi.Modules
	src                       registryapi.ModuleSource
	facts                     registryapi.PushFacts
	srcErr, factsErr, pushErr error
	pushed                    []registryapi.Push
}

func (m *pushModules) Source(context.Context, kernel.AccountID, kernel.ULID) (registryapi.ModuleSource, error) {
	return m.src, m.srcErr
}

func (m *pushModules) PushFacts(context.Context, kernel.AccountID, kernel.ULID) (registryapi.PushFacts, error) {
	return m.facts, m.factsErr
}

func (m *pushModules) Pushed(_ context.Context, p registryapi.Push) error {
	m.pushed = append(m.pushed, p)
	return m.pushErr
}

// moduleReporter records the refused module pushes it reports.
type moduleReporter struct {
	PolicyReporter
	reported []port.ModulePushFeedback
	err      error
}

func (r *moduleReporter) ReportModulePush(_ context.Context, f port.ModulePushFeedback) error {
	r.reported = append(r.reported, f)
	return r.err
}

// modulePolicies builds the push input, as the evaluator does, and
// answers out, or err.
type modulePolicies struct {
	out policyapi.Evaluation
	err error
}

func (p modulePolicies) Evaluate(ctx context.Context, r policyapi.EvaluationRequest) (policyapi.Evaluation, error) {
	if r.Target.Kind != policyapi.ModuleTarget {
		return policyapi.Evaluation{}, errors.New("the policies were not evaluated for a module")
	}
	if _, err := r.BuildInput(ctx); err != nil {
		return policyapi.Evaluation{}, err
	}
	return p.out, p.err
}

// moduleWorld is an evaluation of one push to a module's tracked branch.
type moduleWorld struct {
	*evaluationWorld
	modules *pushModules
	owners  *inputOwners
	checks  *moduleReporter
	push    string
}

func newModuleWorld(t *testing.T) *moduleWorld {
	t.Helper()
	w := &moduleWorld{evaluationWorld: newEvaluation(t), push: strings.Repeat("1", 40), checks: &moduleReporter{}}
	w.input.Stack, w.input.Module = kernel.ULID{}, kernel.NewULID()
	payload, err := json.Marshal(w.input)
	if err != nil {
		t.Fatal(err)
	}
	w.job.Payload = payload
	integration, pool := w.meta.Integration, kernel.NewULID()
	w.modules = &pushModules{
		src: registryapi.ModuleSource{
			Provider: "GITLAB", Namespace: "acme", Repository: "infra", Branch: "main", Space: w.input.Account.ULID, Integration: &integration,
		},
		facts: registryapi.PushFacts{ID: w.input.Module, Slug: "vpc", Name: "vpc", Space: w.input.Account.ULID, WorkerPool: &pool, CurrentVersion: "1.2.0"},
	}
	_, w.owners, _, _, _ = newInputOwners(t)
	w.s.d.Modules, w.s.d.PolicyChecks = w.modules, w.checks
	w.s.d.PolicyInputs, w.s.d.PolicySpaces, w.s.d.PolicyPools, w.s.d.PolicyIntegrations = w.owners, w.owners, w.owners, w.owners
	event := w.evaluationWorld.push("main", w.push, "main.tf")
	event.AffectedStacksCount = new(int64(0))
	w.events = []Prepared{event}
	return w
}

// decided makes the module's push policies decide d.
func (w *moduleWorld) decided(d *policyapi.PushDecision, failures ...policyapi.Failure) {
	w.s.d.Policies = modulePolicies{out: policyapi.Evaluation{HasPolicies: true, Push: d, Failures: failures}}
}

// TestUnitModulePushDecisions checks what a module is handed of a push:
// the default rule's outcome with no policy attached or allowed, and the
// attached policies' otherwise, whose version number reaches the module
// only with a tracking push.
func TestUnitModulePushDecisions(t *testing.T) {
	for name, tc := range map[string]struct {
		setup   func(w *moduleWorld)
		outcome registryapi.PushOutcome
		number  string
	}{
		"no policy, the tracked branch": {func(*moduleWorld) {}, registryapi.PushTrack, ""},
		"no policy, another branch": {func(w *moduleWorld) {
			w.events[0].Event.Branch = "feature"
		}, registryapi.PushPropose, ""},
		"policies the account has no right to": {func(w *moduleWorld) {
			w.decided(&policyapi.PushDecision{Ignore: true})
			w.s.d.PolicyAllowed = func(context.Context, kernel.AccountID) (bool, error) { return false, nil }
		}, registryapi.PushTrack, ""},
		"tracked with a number": {func(w *moduleWorld) {
			w.decided(&policyapi.PushDecision{Track: true, ModuleVersion: "2.0.0"})
		}, registryapi.PushTrack, "2.0.0"},
		"proposed with a number": {func(w *moduleWorld) {
			w.decided(&policyapi.PushDecision{Propose: true, ModuleVersion: "2.0.0"})
		}, registryapi.PushPropose, ""},
		"tracked without a trigger": {func(w *moduleWorld) {
			w.decided(&policyapi.PushDecision{Track: true, NoTrigger: true})
		}, registryapi.PushIgnore, ""},
		"ignored": {func(w *moduleWorld) {
			w.decided(&policyapi.PushDecision{Track: true, Ignore: true})
		}, registryapi.PushIgnore, ""},
		"a policy that failed": {func(w *moduleWorld) {
			w.decided(&policyapi.PushDecision{Track: true}, policyapi.Failure{})
		}, registryapi.PushIgnore, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newModuleWorld(t)
			tc.setup(w)
			if err := w.s.Evaluated(t.Context(), w.job); err != nil || w.complete != 1 || len(w.modules.pushed) != 1 {
				t.Fatalf("Evaluated = %v, completed %d times, handed %v", err, w.complete, w.modules.pushed)
			}
			if p := w.modules.pushed[0]; p.Outcome != tc.outcome || p.ModuleVersion != tc.number || p.Commit != w.push || p.Module != w.input.Module {
				t.Errorf("the module was handed %+v, want outcome %s and number %q", p, tc.outcome, tc.number)
			}
		})
	}
}

// TestUnitModulePushInput checks the module, its pool and its current
// version in the input its push policies read, and that a module on the
// public pool names none.
func TestUnitModulePushInput(t *testing.T) {
	w := newModuleWorld(t)
	w.decided(&policyapi.PushDecision{Track: true})
	if err := w.s.Evaluated(t.Context(), w.job); err != nil {
		t.Fatal(err)
	}
	in := w.owners.input
	if !in.Stack.ID.IsZero() || in.Module == nil || in.Module.ID != "vpc" || in.Module.WorkerPool == nil || in.ModuleCurrentVersion != "1.2.0" || !in.PullRequest.Known {
		t.Errorf("the push input = %+v", in)
	}
	w = newModuleWorld(t)
	w.decided(&policyapi.PushDecision{Track: true})
	w.modules.facts.WorkerPool = nil
	if err := w.s.Evaluated(t.Context(), w.job); err != nil {
		t.Fatal(err)
	}
	if w.owners.input.Module.WorkerPool != nil || slices.Contains(w.owners.reads, "pool") {
		t.Errorf("a module on the public pool names the pool %+v", w.owners.input.Module.WorkerPool)
	}
}

// TestUnitModulePushExpires checks that a push a module can no longer
// take completes its job and hands the module nothing it would release.
func TestUnitModulePushExpires(t *testing.T) {
	other := kernel.NewULID()
	for name, tc := range map[string]struct {
		setup  func(w *moduleWorld)
		handed int
	}{
		"the delivery is gone":            {func(w *moduleWorld) { w.found = false }, 0},
		"the delivery is not dispatched":  {func(w *moduleWorld) { w.meta.State = intake.Received }, 0},
		"the integration is gone":         {func(w *moduleWorld) { w.s.d.Integrations = eventUse{} }, 0},
		"the module is gone":              {func(w *moduleWorld) { w.modules.srcErr = registryapi.ErrNotFound }, 0},
		"the module is detached":          {func(w *moduleWorld) { w.modules.src.Detached = true }, 0},
		"the module binds another":        {func(w *moduleWorld) { w.modules.src.Integration = &other }, 0},
		"the module's default is another": {func(w *moduleWorld) { w.modules.src.Integration = nil }, 0},
		"the space is gone":               {func(w *moduleWorld) { w.ownerErr = accessapi.ErrNoSpace }, 0},
		"the account is gone":             {func(w *moduleWorld) { w.ownerErr = accessapi.ErrNoAccount }, 0},
		"the push is another repository's": {func(w *moduleWorld) {
			w.events[0].Event.Repository.Name = "other"
		}, 0},
		"the event is a pull request": {func(w *moduleWorld) { w.events[0].Event.Type = "pull_request" }, 0},
		"the module goes as it is handed the push": {func(w *moduleWorld) {
			w.modules.pushErr = registryapi.ErrNotFound
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newModuleWorld(t)
			tc.setup(w)
			if err := w.s.Evaluated(t.Context(), w.job); err != nil || w.complete != 1 || len(w.modules.pushed) != tc.handed {
				t.Errorf("Evaluated = %v, completed %d times, handed %v", err, w.complete, w.modules.pushed)
			}
		})
	}
	w := newModuleWorld(t)
	w.modules.src.Integration = nil
	w.s.d.Integrations = eventUse{use: stacksapi.Use{Integration: w.meta.Integration, Provider: "GITLAB", Default: true}, found: true}
	if err := w.s.Evaluated(t.Context(), w.job); err != nil || len(w.modules.pushed) != 1 {
		t.Errorf("a push through the provider's default = %v, handed %v; want it handed", err, w.modules.pushed)
	}
}

// TestUnitModulePushFailures checks that each owner that is unbound or
// fails keeps the job for a retry, and that no push is taken as ignored
// or released meanwhile.
func TestUnitModulePushFailures(t *testing.T) {
	cause := errors.New("boundary unavailable")
	attach := func(change func(w *moduleWorld)) func(w *moduleWorld) {
		return func(w *moduleWorld) {
			w.decided(&policyapi.PushDecision{Track: true})
			w.owners.cause = cause
			change(w)
		}
	}
	for name, tc := range map[string]struct {
		setup func(w *moduleWorld)
		want  error
	}{
		"no registry":               {func(w *moduleWorld) { w.s.d.Modules = nil }, kernel.ErrUnavailable},
		"the delivery is unread":    {func(w *moduleWorld) { w.metaErr = cause }, cause},
		"the pushes are unread":     {func(w *moduleWorld) { w.readErr = cause }, cause},
		"the integration is unread": {func(w *moduleWorld) { w.s.d.Integrations = eventUse{err: cause} }, cause},
		"the source is unread":      {func(w *moduleWorld) { w.modules.srcErr = cause }, cause},
		"the space is not held":     {func(w *moduleWorld) { w.ownerErr = cause }, cause},
		"no evaluator":              {func(w *moduleWorld) { w.s.d.Policies = nil }, kernel.ErrUnavailable},
		"the entitlement is unread": {func(w *moduleWorld) {
			w.s.d.PolicyAllowed = func(context.Context, kernel.AccountID) (bool, error) { return false, cause }
		}, cause},
		"the evaluation decides nil": {func(w *moduleWorld) { w.decided(nil) }, kernel.ErrUnavailable},
		"no input owners":            {attach(func(w *moduleWorld) { w.s.d.PolicyInputs = nil }), kernel.ErrUnavailable},
		"no pool owner":              {attach(func(w *moduleWorld) { w.s.d.PolicyPools = nil }), kernel.ErrUnavailable},
		"no affected count":          {attach(func(w *moduleWorld) { w.events[0].AffectedStacksCount = nil }), policyapi.ErrInput},
		"the facts are unread":       {attach(func(w *moduleWorld) { w.modules.factsErr = cause }), cause},
		"the space facts are unread": {attach(func(w *moduleWorld) { w.owners.fault = "space" }), cause},
		"the pool is unread":         {attach(func(w *moduleWorld) { w.owners.fault = "pool" }), cause},
		"the integration facts are unread": {attach(func(w *moduleWorld) {
			w.owners.fault = "integration"
		}), cause},
		"the input is not built": {attach(func(w *moduleWorld) { w.owners.fault = "builder" }), cause},
	} {
		t.Run(name, func(t *testing.T) {
			w := newModuleWorld(t)
			tc.setup(w)
			if err := w.s.Evaluated(t.Context(), w.job); !errors.Is(err, tc.want) || w.complete != 0 || len(w.modules.pushed) != 0 {
				t.Errorf("Evaluated = %v, completed %d times, handed %v; want %v and the job kept", err, w.complete, w.modules.pushed, tc.want)
			}
		})
	}
	w := newModuleWorld(t)
	w.modules.pushErr = cause
	if err := w.s.Evaluated(t.Context(), w.job); !errors.Is(err, cause) || w.complete != 0 {
		t.Errorf("a push the module does not write = %v, completed %d times; want the job kept", err, w.complete)
	}
}

// TestUnitModulePushRefused checks that a push the module refuses reports
// its reason on the push's commit and completes the job, and that a
// refusal nothing can report keeps the job.
func TestUnitModulePushRefused(t *testing.T) {
	refused := &registryapi.PushRefused{Reason: "banana is no version"}
	w := newModuleWorld(t)
	w.modules.pushErr = refused
	if err := w.s.Evaluated(t.Context(), w.job); err != nil || w.complete != 1 {
		t.Fatalf("Evaluated = %v, completed %d times", err, w.complete)
	}
	want := port.ModulePushFeedback{
		Account: w.input.Account, Delivery: w.input.Delivery, Integration: w.meta.Integration, Module: w.input.Module,
		Commit: w.push, Reason: refused.Reason,
	}
	if !slices.Equal(w.checks.reported, []port.ModulePushFeedback{want}) {
		t.Errorf("reported %+v, want %+v", w.checks.reported, want)
	}
	w = newModuleWorld(t)
	w.modules.pushErr, w.checks.err = refused, errors.New("not reported")
	if err := w.s.Evaluated(t.Context(), w.job); !errors.Is(err, w.checks.err) || w.complete != 0 {
		t.Errorf("a refusal that is not reported = %v, completed %d times", err, w.complete)
	}
	w = newModuleWorld(t)
	w.modules.pushErr, w.s.d.PolicyChecks = refused, nil
	if err := w.s.Evaluated(t.Context(), w.job); !errors.Is(err, kernel.ErrUnavailable) || w.complete != 0 {
		t.Errorf("a refusal with no reporter = %v, completed %d times", err, w.complete)
	}
}
