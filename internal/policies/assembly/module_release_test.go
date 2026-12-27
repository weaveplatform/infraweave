package assembly

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// releaseWorld is a policies domain whose one module has the trigger
// policy body attached.
type releaseWorld struct {
	db       *pgxpool.Pool
	d        *Domain
	acct     kernel.AccountID
	registry *modules
}

func newReleaseWorld(t *testing.T, body string) releaseWorld {
	t.Helper()
	return newPolicyWorld(t, policyapi.Trigger, body)
}

// newPolicyWorld is a world whose module's one attached policy is of type
// kind, with body.
func newPolicyWorld(t *testing.T, kind policyapi.Type, body string) releaseWorld {
	t.Helper()
	db := sqltest.Open(t).Primary()
	acct, space, policy := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID()
	kinds := outbox.NewKinds()
	if err := errors.Join(RegisterEvents(kinds), internalerror.Register(kinds)); err != nil {
		t.Fatal(err)
	}
	runtime, err := rego.New(rego.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO policies (account_id, id, space_id, name, body, type,
		engine_type, created_at, updated_at)
		VALUES ($1, $2, $3, 'Roll out', $4, $5, 'REGO_V1', now(), now())`,
		acct, policy, space, "package infraweave\n\n"+body, string(kind)); err != nil {
		t.Fatal(err)
	}
	registry := &modules{
		module:   policyapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", Space: space},
		attached: []kernel.ULID{policy},
	}
	d := New(Deps{
		DB: db, Spaces: moduleSpaces{space: space}, Runtime: runtime,
		Events: outbox.New(db, queue.New(db), kinds), Now: time.Now,
	})
	d.BindModules(registry)
	return releaseWorld{db: db, d: d, acct: acct, registry: registry}
}

func fact[T any](v T) policyapi.Fact[T] { return policyapi.Fact[T]{Known: true, Value: &v} }

// release is the version 0.2.0 of the world's module, the module's latest,
// with two test runs and the consumers stacks.
func (w releaseWorld) release(stacks ...policyapi.TriggerStackFacts) policyapi.ModuleTriggerFacts {
	at := time.Unix(1795130000, 0).UTC()
	run := func(title string) policyapi.VersionTestRunFacts {
		return policyapi.VersionTestRunFacts{
			ID: kernel.NewULID().String(), Title: title, State: "FINISHED", CreatedAt: at, UpdatedAt: at,
		}
	}
	return policyapi.ModuleTriggerFacts{
		Account: w.acct,
		Module: policyapi.ModuleFacts{
			ID: "terraform-aws-vpc", Name: "vpc", Branch: "main", Namespace: "infra", Repository: "terraform-aws-vpc",
			Labels: []string{"network"}, TerraformProvider: "aws",
			Space: policyapi.SpaceFacts{ID: "top", Name: "Top", Labels: fact([]string{})},
		},
		Version: policyapi.VersionFacts{
			Commit: policyapi.CommitFacts{Author: "Alice", Branch: "main", Message: "Bump", At: at, Hash: fact("abc")},
			ID:     kernel.NewULID().String(), Number: "0.2.0", State: "ACTIVE", Latest: true, CreatedAt: at,
			TestRuns: []policyapi.VersionTestRunFacts{run("plain"), run("broken")},
		},
		Stacks: stacks,
	}
}

// evaluate evaluates the module's trigger policies on facts and answers
// the input they read too.
func (w releaseWorld) evaluate(t *testing.T, facts policyapi.ModuleTriggerFacts) (policyapi.Evaluation, json.RawMessage) {
	t.Helper()
	var raw json.RawMessage
	got, err := w.d.Evaluator().Evaluate(t.Context(), policyapi.EvaluationRequest{
		Account: w.acct, Type: policyapi.Trigger,
		Target: policyapi.Target{Kind: policyapi.ModuleTarget, ID: w.registry.module.ID},
		BuildInput: func(ctx context.Context) (json.RawMessage, error) {
			var err error
			raw, err = w.d.ModuleTriggerInputBuilder().BuildModuleTriggerInput(ctx, facts)
			return raw, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if raw != nil {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := publishedInput(t, w.d, "TriggerInput").Validate(doc); err != nil {
			t.Fatalf("the release's input breaks the published contract: %v\n%s", err, raw)
		}
	}
	return got, raw
}

// members are doc's keys, sorted.
func members(t *testing.T, doc json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatalf("%v: %s", err, doc)
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// TestAccTriggerPoliciesEvaluateOnAModuleRelease checks that a module's
// trigger policies read a release as module.version, with the stacks that
// consume its predecessor and neither a run nor a stack, and that a module
// with none attached has no decision.
//
// ref: report 15 § 8
func TestAccTriggerPoliciesEvaluateOnAModuleRelease(t *testing.T) {
	w := newReleaseWorld(t, `trigger contains "web" if input.module.version.latest

trigger contains "old" if input.module.version.number == "9.9.9"
`)
	got, raw := w.evaluate(t, w.release())
	if got.Outcome != policyapi.TriggerRuns || got.Trigger == nil || !slices.Equal(got.Trigger.Targets, []string{"web"}) {
		t.Fatalf("the release's decision is %+v, want a trigger of web", got)
	}
	var input struct {
		Module json.RawMessage   `json:"module"`
		Stacks []json.RawMessage `json:"stacks"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	if got, want := members(t, raw), []string{"module", "stacks"}; !slices.Equal(got, want) || len(input.Stacks) != 0 {
		t.Errorf("the input has %v and %d stacks, want %v and none", got, len(input.Stacks), want)
	}
	if got, want := members(t, input.Module), []string{
		"administrative", "branch", "id", "labels", "name", "namespace", "project_root", "repository", "space",
		"terraform_provider", "version", "worker_pool",
	}; !slices.Equal(got, want) {
		t.Errorf("module has %v, want %v", got, want)
	}
	var module struct {
		Version json.RawMessage `json:"version"`
	}
	if err := json.Unmarshal(input.Module, &module); err != nil {
		t.Fatal(err)
	}
	if got, want := members(t, module.Version), []string{
		"commit", "created_at", "id", "latest", "number", "state", "test_runs",
	}; !slices.Equal(got, want) {
		t.Errorf("version has %v, want %v", got, want)
	}

	w.registry.attached = nil
	if got, _ := w.evaluate(t, w.release()); got.Outcome != policyapi.NoPolicies {
		t.Errorf("with nothing attached the decision is %+v, want NO_POLICIES", got)
	}
}

// TestAccAModuleTriggerPolicyReadsItsStacksQueuedRuns checks that a
// release's stacks reach the policy with their queued runs, and that facts
// that do not hold make no input.
func TestAccAModuleTriggerPolicyReadsItsStacksQueuedRuns(t *testing.T) {
	w := newReleaseWorld(t, `trigger contains s.id if {
	some s in input.stacks
	s.queued_runs == 0
}
`)
	stack := func(slug string, queued int64) policyapi.TriggerStackFacts {
		return policyapi.TriggerStackFacts{
			Stack: policyapi.StackFacts{
				ID: kernel.NewULID(), Slug: slug, Name: slug, Branch: "main", Repository: "infra", State: kernel.StackStateNone,
				Labels: fact([]string{}), Space: fact(policyapi.SpaceFacts{ID: "top", Name: "Top", Labels: fact([]string{})}),
				Roles: fact([]policyapi.RoleFacts{}), Contexts: fact([]string{}), AdditionalProjectGlobs: fact([]string{}),
				TrackedCommit: fact(policyapi.CommitFacts{Author: "Alice", Branch: "main", Message: "m", At: time.Unix(1, 0), Hash: fact("abc")}),
			},
			QueuedRuns: fact(queued),
		}
	}
	got, _ := w.evaluate(t, w.release(stack("web", 2), stack("api", 0)))
	if got.Outcome != policyapi.TriggerRuns || !slices.Equal(got.Trigger.Targets, []string{"api"}) {
		t.Errorf("the decision is %+v, want a trigger of api", got)
	}

	build := w.d.ModuleTriggerInputBuilder().BuildModuleTriggerInput
	for name, change := range map[string]func(*policyapi.ModuleTriggerFacts){
		"no account":       func(f *policyapi.ModuleTriggerFacts) { f.Account = kernel.AccountID{} },
		"no module":        func(f *policyapi.ModuleTriggerFacts) { f.Module.ID = "" },
		"no version":       func(f *policyapi.ModuleTriggerFacts) { f.Version.ID = "" },
		"no version time":  func(f *policyapi.ModuleTriggerFacts) { f.Version.CreatedAt = time.Time{} },
		"no commit time":   func(f *policyapi.ModuleTriggerFacts) { f.Version.Commit.At = time.Time{} },
		"no test run time": func(f *policyapi.ModuleTriggerFacts) { f.Version.TestRuns[0].CreatedAt = time.Time{} },
		"a stack twice":    func(f *policyapi.ModuleTriggerFacts) { f.Stacks = append(f.Stacks, f.Stacks[0]) },
		"no queued runs":   func(f *policyapi.ModuleTriggerFacts) { f.Stacks[0].QueuedRuns = policyapi.Fact[int64]{} },
	} {
		facts := w.release(stack("web", 0))
		change(&facts)
		_, err := build(t.Context(), facts)
		if !errors.Is(err, policyapi.ErrInput) {
			t.Errorf("%s: %v, want ErrInput", name, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := build(ctx, w.release()); !errors.Is(err, context.Canceled) {
		t.Errorf("a canceled build = %v, want context.Canceled", err)
	}
}

// TestAccAnInternalErrorOfACallerIsRecorded checks that a caller's failure
// of a decision on a module is one event in the module's space, written in
// the caller's transaction and refused outside one, and that a module the
// account lacks or another kind of target is refused.
func TestAccAnInternalErrorOfACallerIsRecorded(t *testing.T) {
	w := newReleaseWorld(t, "trigger := []\n")
	ctx := t.Context()
	want := policyapi.InternalError{
		Evaluation: kernel.NewULID(), Type: policyapi.Trigger,
		Target:  policyapi.Target{Kind: policyapi.ModuleTarget, ID: w.registry.module.ID},
		Failure: policyapi.Failure{Code: "TARGET", Message: "A trigger target is unavailable."},
	}
	record := func(e policyapi.InternalError) error {
		return tx.Do(ctx, w.db, tx.Options{}, func(ctx context.Context) error {
			return w.d.InternalErrors().Record(ctx, w.acct, e)
		})
	}
	if err := w.d.InternalErrors().Record(ctx, w.acct, want); !errors.Is(err, outbox.ErrNoTransaction) {
		t.Errorf("Record outside a transaction = %v, want ErrNoTransaction", err)
	}
	if err := record(want); err != nil {
		t.Fatal(err)
	}
	var (
		n     int
		space string
		doc   []byte
	)
	if err := w.db.QueryRow(ctx, `SELECT count(*), max(space), max(document::text) FROM events
		WHERE account_id = $1 AND kind = $2`, w.acct, internalerror.Kind).Scan(&n, &space, &doc); err != nil {
		t.Fatal(err)
	}
	var got internalerror.Document
	if err := json.Unmarshal(doc, &got); err != nil {
		t.Fatal(err)
	}
	if n != 1 || space != w.registry.module.Space.String() || got.Message != want.Failure.Message || got.Cause != internalerror.Policy ||
		got.Component != (internalerror.Component{Kind: internalerror.Module, ID: want.Target.ID}) || got.Evaluation == nil || *got.Evaluation != want.Evaluation {
		t.Errorf("%d events, the last in space %s: %+v, want one in %s: %+v", n, space, got, w.registry.module.Space, want)
	}
	other := want
	other.Target.Kind = policyapi.SpaceTarget
	if err := record(other); !errors.Is(err, policyapi.ErrTarget) {
		t.Errorf("a failure on a space = %v, want ErrTarget", err)
	}
	other = want
	other.Target.ID = kernel.NewULID()
	if err := record(other); !errors.Is(err, policyapi.ErrNoModule) {
		t.Errorf("a failure on a module the account lacks = %v, want ErrNoModule", err)
	}
}
