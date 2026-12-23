package assembly

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// releaseWorld is a runs domain beside every domain a release's trigger
// reads: two stacks, web in the space of the module's policy and api in a
// space that does not inherit from it, a released version and a trigger
// policy that names targets.
type releaseWorld struct {
	*testRuns
	stacksapi.Stacks
	web, api *stacksapi.Settings
	version  kernel.ULID
	policy   kernel.ULID
	targets  []string

	gone      bool
	consumers []kernel.ULID
	receipt   kernel.ULID
	requests  []policyapi.EvaluationRequest
	inputs    []policyapi.ModuleTriggerFacts
	errors    []policyapi.InternalError
}

func newReleaseWorld(t *testing.T) *releaseWorld {
	t.Helper()
	w := &releaseWorld{testRuns: newTestRuns(t), version: kernel.NewULID(), policy: kernel.NewULID(), targets: []string{"web"}}
	settings := func(slug string, space kernel.ULID) *stacksapi.Settings {
		return &stacksapi.Settings{
			Stack:  stacksapi.Stack{ID: kernel.NewULID(), Account: w.acct, Slug: slug, Name: slug, Space: space},
			Branch: "main", Vendor: "opentofu", WorkerPool: w.module.WorkerPool,
			TrackedCommit: &stacksapi.Commit{Hash: slug + "-head", Message: "m", AuthorName: "Alice", Timestamp: w.clock()},
		}
	}
	w.web, w.api = settings("web", w.module.Space), settings("api", kernel.NewULID())
	w.domain = New(Deps{
		DB: w.db, Keys: w.keys, Spaces: releaseSpaces{w: w}, Stacks: w, PolicyStacks: w, PolicySpaces: w, PolicyRoles: w, PolicyContexts: w,
		PolicyPools: w, PolicyIdentities: w, PolicyEvaluator: w, PolicyReleaseInputs: w, PolicyErrors: w,
		Events: w.updates, Jobs: w.jobs, Now: w.clock, Settings: DefaultSettings(),
	})
	w.domain.BindModuleReleases(w)
	return w
}

func (w *releaseWorld) Release(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (policyapi.ModuleRelease, error) {
	if w.gone {
		return policyapi.ModuleRelease{}, policyapi.ErrReleaseGone
	}
	return policyapi.ModuleRelease{
		Module: policyapi.ModuleFacts{ID: w.module.Slug, Name: "vpc"}, Space: w.module.Space,
		Version: policyapi.VersionFacts{ID: w.version.String(), Number: "0.2.0", State: "ACTIVE"}, Consumers: w.consumers,
	}, nil
}

func (w *releaseWorld) BuildModuleTriggerInput(_ context.Context, f policyapi.ModuleTriggerFacts) (json.RawMessage, error) {
	w.inputs = append(w.inputs, f)
	return json.RawMessage(`{}`), nil
}

func (w *releaseWorld) Record(_ context.Context, _ kernel.AccountID, e policyapi.InternalError) error {
	w.errors = append(w.errors, e)
	return nil
}

func (w *releaseWorld) Evaluate(ctx context.Context, r policyapi.EvaluationRequest) (policyapi.Evaluation, error) {
	if r.Type != policyapi.Trigger {
		return policyapi.Evaluation{Type: r.Type, Outcome: policyapi.NoPolicies}, nil
	}
	w.requests = append(w.requests, r)
	if _, err := r.BuildInput(ctx); err != nil {
		return policyapi.Evaluation{}, err
	}
	decision, err := json.Marshal(map[string][]string{"trigger": w.targets})
	w.receipt = kernel.NewULID()
	return policyapi.Evaluation{
		Type: r.Type, HasPolicies: true, Outcome: policyapi.TriggerRuns,
		Trigger: &policyapi.TriggerDecision{Targets: w.targets, Priority: "normal"},
		Receipts: []policyapi.Receipt{{
			ID: w.receipt, Policy: w.policy, PolicyVersion: 1, Type: r.Type, Outcome: policyapi.TriggerRuns,
			Decision: decision, CreatedAt: w.clock(),
		}},
	}, err
}

func (w *releaseWorld) Identities(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]policyapi.PolicyIdentity, error) {
	return map[kernel.ULID]policyapi.PolicyIdentity{
		w.policy: {ID: w.policy, Space: w.module.Space, Type: policyapi.Trigger, Version: 1},
	}, nil
}

// releaseSpaces is the access domain's spaces, the module's and api's,
// neither under the other.
type releaseSpaces struct {
	heldSpaces
	w *releaseWorld
}

func (s releaseSpaces) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return []accessapi.SpaceNode{{ID: s.w.module.Space}, {ID: s.w.api.Space}}, nil
}

func (w *releaseWorld) InSpaces(context.Context, kernel.AccountID, []kernel.ULID) ([]stacksapi.Stack, error) {
	return []stacksapi.Stack{w.web.Stack, w.api.Stack}, nil
}

func (w *releaseWorld) Settings(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	if id == w.api.ID {
		return *w.api, nil
	}
	return *w.web, nil
}

func (w *releaseWorld) LockForRun(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	return w.Settings(ctx, acct, id)
}

func (w *releaseWorld) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	s, err := w.Settings(ctx, acct, id)
	return s.Stack, err
}

func (*releaseWorld) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (*releaseWorld) SetRunState(context.Context, kernel.AccountID, kernel.ULID, kernel.StackState, bool) error {
	return nil
}

func (w *releaseWorld) PolicySnapshot(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.PolicySnapshot, error) {
	s, err := w.Settings(ctx, acct, id)
	return stacksapi.PolicySnapshot{Settings: s}, err
}

func (*releaseWorld) PolicySpace(_ context.Context, _ kernel.AccountID, id kernel.ULID) (accessapi.PolicySpace, error) {
	return accessapi.PolicySpace{ID: id, Slug: "team", Name: "Team"}, nil
}

func (*releaseWorld) StackRoles(context.Context, kernel.AccountID, kernel.ULID) ([]accessapi.PolicyRole, error) {
	return nil, nil
}

func (*releaseWorld) PolicyContextSlugs(context.Context, kernel.AccountID, kernel.ULID) ([]string, error) {
	return nil, nil
}

func (w *releaseWorld) PoolMetadata(context.Context, kernel.AccountID, kernel.ULID) (workersapi.PoolMetadata, error) {
	return workersapi.PoolMetadata{ID: *w.module.WorkerPool, Name: "private"}, nil
}

// release asks for the version's trigger policies and handles the job.
func (w *releaseWorld) release(t *testing.T) queue.Job {
	t.Helper()
	if err := w.in(t, func(ctx context.Context) error {
		return w.domain.ReleaseTriggers().Enqueue(ctx, w.acct, w.module.ID, w.version)
	}); err != nil {
		t.Fatal(err)
	}
	jobs, err := w.jobs.Claim(t.Context(), queue.Default, []string{"policy.trigger"}, 1, time.Minute, "server")
	if err != nil || len(jobs) != 1 {
		t.Fatalf("claimed %d trigger jobs, %v; want 1", len(jobs), err)
	}
	if err := w.domain.policyTrigger.Handle(t.Context(), jobs[0]); err != nil {
		t.Fatalf("the trigger job = %v", err)
	}
	return jobs[0]
}

type startedRun struct {
	Stack            kernel.ULID
	Type, Commit, By string
}

// started are the tracked runs of the world's stacks a policy started.
func (w *releaseWorld) started(t *testing.T) []startedRun {
	t.Helper()
	rows, err := w.db.Query(t.Context(), `SELECT stack_id, type, commit->>'hash', triggered_by FROM runs
		WHERE account_id = $1 AND triggered_by LIKE 'policy/%' ORDER BY id`, w.acct)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []startedRun
	for rows.Next() {
		var r startedRun
		if err := rows.Scan(&r.Stack, &r.Type, &r.Commit, &r.By); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAccAModuleReleaseTriggersTheStacksItsPolicyNames checks that a
// release starts one tracked run on each stack its module's trigger
// policies name, once, and none, with the failure recorded, when a policy
// cannot reach one.
//
// ref: decision 0009 § "Evaluation points"
func TestAccAModuleReleaseTriggersTheStacksItsPolicyNames(t *testing.T) {
	t.Run("a stack in reach", func(t *testing.T) {
		w := newReleaseWorld(t)
		job := w.release(t)
		want := []startedRun{{w.web.ID, "TRACKED", "web-head", "policy/terraform-aws-vpc/" + w.version.String()}}
		if got := w.started(t); !slices.Equal(got, want) {
			t.Fatalf("the release started %+v, want %+v", got, want)
		}
		if r := w.requests[0]; r.Target != (policyapi.Target{Kind: policyapi.ModuleTarget, ID: w.module.ID}) || r.Run != nil {
			t.Errorf("the policies were evaluated on %+v for the run %v", r.Target, r.Run)
		}
		if err := w.domain.policyTrigger.Handle(t.Context(), job); !errors.Is(err, queue.ErrLeaseLost) {
			t.Errorf("a second delivery = %v, want ErrLeaseLost", err)
		}
		if got := w.started(t); len(got) != 1 || len(w.errors) != 0 {
			t.Errorf("a second delivery left %+v and the errors %+v", got, w.errors)
		}
	})
	for name, change := range map[string]func(*releaseWorld){
		"a stack out of reach": func(w *releaseWorld) { w.targets = []string{"web", "api"} },
		"a locked stack":       func(w *releaseWorld) { w.web.Lock = &stacksapi.Lock{Holder: "alice"} },
		"a disabled stack":     func(w *releaseWorld) { w.web.Disabled = true },
	} {
		t.Run(name, func(t *testing.T) {
			w := newReleaseWorld(t)
			change(w)
			w.release(t)
			if got := w.started(t); len(got) != 0 {
				t.Errorf("the release started %+v, want nothing", got)
			}
			if len(w.errors) != 1 {
				t.Fatalf("recorded %+v, want one internal error", w.errors)
			}
			e := w.errors[0]
			if e.Evaluation != w.receipt || e.Type != policyapi.Trigger || e.Run != nil || e.Failure.Code != "TARGET" ||
				e.Target != (policyapi.Target{Kind: policyapi.ModuleTarget, ID: w.module.ID}) {
				t.Errorf("recorded %+v", e)
			}
		})
	}
	t.Run("a deleted version", func(t *testing.T) {
		w := newReleaseWorld(t)
		w.gone = true
		w.release(t)
		if got := w.started(t); len(got) != 0 || len(w.requests) != 0 {
			t.Errorf("a deleted version started %+v after %d evaluations", got, len(w.requests))
		}
	})
}

// TestAccAModuleReleaseInputListsItsConsumersQueuedRuns checks the stacks
// a release's input lists: the consumers, by ID, each with its queued
// runs, whatever the policy reaches, and not one the account lacks.
//
// ref: report 15 § 8; report 09 § 3.8
func TestAccAModuleReleaseInputListsItsConsumersQueuedRuns(t *testing.T) {
	w := newReleaseWorld(t)
	w.targets = []string{}
	w.consumers = []kernel.ULID{w.web.ID, w.api.ID}
	slices.SortFunc(w.consumers, func(a, b kernel.ULID) int { return strings.Compare(a.String(), b.String()) })
	want := slices.Clone(w.consumers)
	w.consumers = append(w.consumers, kernel.NewULID())
	for range 2 {
		if err := w.in(t, func(ctx context.Context) error {
			_, err := w.domain.Creator().Create(ctx, runsapi.CreateRequest{
				Account: w.acct, Stack: w.web.ID, Type: kernel.RunTypeTracked, TriggeredBy: "alice", Mode: runsapi.None,
				Commit: runsapi.Commit{Hash: "abc", Message: "m", AuthorName: "Alice", Timestamp: w.clock()},
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	w.release(t)
	if len(w.inputs) != 1 {
		t.Fatalf("built %d inputs, want 1", len(w.inputs))
	}
	in := w.inputs[0]
	got := make([]kernel.ULID, 0, len(in.Stacks))
	queued := map[string]int64{}
	for _, s := range in.Stacks {
		got = append(got, s.Stack.ID)
		queued[s.Stack.Slug] = *s.QueuedRuns.Value
		if s.Stack.Branch != "main" || s.Stack.Space.Value == nil || s.Stack.Space.Value.ID != "team" {
			t.Errorf("the input's stack is %+v", s.Stack)
		}
	}
	if !slices.Equal(got, want) || queued["web"] != 2 || queued["api"] != 0 {
		t.Errorf("the input lists %v with the queued runs %v, want %v with 2 of web", got, queued, want)
	}
	if in.Account != w.acct || in.Module.ID != w.module.Slug || in.Version.ID != w.version.String() {
		t.Errorf("the input is of %+v", in)
	}
}
