package assembly

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// testRunFacts are the facts of a TESTING run of a module evaluated by
// policies of type kind.
func testRunFacts(acct kernel.AccountID, kind policyapi.Type, state kernel.RunState) policyapi.RunInputFacts {
	at := time.Unix(1795140000, 0).UTC()
	return policyapi.RunInputFacts{
		Account: acct, Type: kind, At: at,
		Run: policyapi.RunFacts{
			ID: kernel.NewULID(), Type: kernel.RunTypeTesting, State: state, CreatedAt: at, UpdatedAt: at,
			TriggeredBy: fact("alice"), Branch: fact("main"), Command: fact(""),
			Commit: fact(policyapi.CommitFacts{
				Author: "Alice", Branch: "main", Message: "Bump", At: at,
				Hash: fact("older"), Tag: fact(""), URL: fact("https://git.example/commit/older"),
			}),
			Flags: fact([]string{}), BasedOnLocalWorkspace: fact(false), DriftDetection: fact(false), ForceApplyMode: fact("DISABLED"),
		},
		Module: &policyapi.ModuleFacts{
			Administrative: true, ID: "terraform-aws-vpc", Name: "vpc", Branch: "main", Namespace: "infra", ProjectRoot: "network",
			Repository: "terraform-aws-vpc", Labels: []string{"network"}, TerraformProvider: "aws",
			Space:      policyapi.SpaceFacts{ID: "top", Name: "Top", Labels: fact([]string{})},
			WorkerPool: &policyapi.WorkerPoolFacts{ID: fact("pool"), Name: fact("private"), Labels: fact([]string{})},
		},
		ModuleTrackedCommit: fact(policyapi.CommitFacts{
			Author: "Alice", Branch: "main", Message: "Head", At: at,
			Hash: fact("head"), Tag: fact(""), URL: fact("https://git.example/commit/head"),
		}),
		ModuleWorkflowTool: fact("OPEN_TOFU"),
	}
}

// TestAccRunPoliciesEvaluateOnAModule checks that the plan, the
// initialization and the approval policies attached to a module judge its
// test runs: the first two read the module as module and no stack, the
// approval reads it as its stack.
//
// ref: report 09 § 4.3; report 15 § 8
// ref: Spacelift as observed, 2026-12-19: the inputs of a TESTING run's three policy types
func TestAccRunPoliciesEvaluateOnAModule(t *testing.T) {
	moduleMembers := []string{
		"administrative", "branch", "id", "labels", "name", "namespace", "project_root", "repository", "space",
		"terraform_provider", "worker_pool",
	}
	// evaluate evaluates body, a policy attached to the module, on facts,
	// and answers the decision and the input it read.
	evaluate := func(t *testing.T, kind policyapi.Type, def, body string, facts func(kernel.AccountID) policyapi.RunInputFacts) (policyapi.Evaluation, map[string]json.RawMessage) {
		t.Helper()
		w := newPolicyWorld(t, kind, body)
		var raw json.RawMessage
		run := func() policyapi.Evaluation {
			t.Helper()
			got, err := w.d.Evaluator().Evaluate(t.Context(), policyapi.EvaluationRequest{
				Account: w.acct, Type: kind, Target: policyapi.Target{Kind: policyapi.ModuleTarget, ID: w.registry.module.ID},
				BuildInput: func(ctx context.Context) (json.RawMessage, error) {
					in, err := w.d.RunInputBuilder().BuildRunInput(ctx, facts(w.acct))
					raw = in
					return in, err
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		got := run()
		if len(got.Failures) != 0 {
			t.Fatalf("the evaluation failed: %+v", got.Failures)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := publishedInput(t, w.d, def).Validate(doc); err != nil {
			t.Fatalf("the module's input breaks the published contract: %v\n%s", err, raw)
		}
		w.registry.attached = nil
		if none := run(); none.Outcome != policyapi.NoPolicies {
			t.Errorf("with nothing attached the outcome is %s, want NO_POLICIES", none.Outcome)
		}
		var input map[string]json.RawMessage
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Fatal(err)
		}
		return got, input
	}
	runType := func(t *testing.T, raw json.RawMessage) (string, json.RawMessage) {
		t.Helper()
		var run struct {
			Type    string          `json:"type"`
			Command json.RawMessage `json:"command"`
		}
		if err := json.Unmarshal(raw, &run); err != nil {
			t.Fatal(err)
		}
		return run.Type, run.Command
	}

	t.Run("plan", func(t *testing.T) {
		got, input := evaluate(t, policyapi.Plan, "PlanInput", `deny contains "no null resources" if {
	some r in input.terraform.resource_changes
	r.type == "null_resource"
}

sample := input.infraweave.module.id != ""
`, func(acct kernel.AccountID) policyapi.RunInputFacts {
			f := testRunFacts(acct, policyapi.Plan, kernel.RunStatePlanning)
			f.PreviousRun = policyapi.Fact[policyapi.RunFacts]{Known: true}
			f.Plan = &policyapi.SanitizedPlan{Vendor: "terraform", Document: json.RawMessage(
				`{"format_version":"1.2","terraform_version":"1.5.7","resource_changes":[{"address":"null_resource.x","mode":"managed","type":"null_resource","name":"x","provider_name":"registry.terraform.io/hashicorp/null","change":{"actions":["create"],"before":null,"after":{},"after_unknown":{},"before_sensitive":false,"after_sensitive":{}}}]}`,
			)}
			return f
		})
		if got.Outcome != policyapi.Deny || got.Plan == nil || !slices.Equal(got.Plan.Deny, []string{"no null resources"}) {
			t.Errorf("the decision is %+v, want a deny of null resources", got)
		}
		if len(got.Samples) != 1 {
			t.Errorf("the evaluation asks for %d samples, want 1", len(got.Samples))
		}
		var context map[string]json.RawMessage
		if err := json.Unmarshal(input["infraweave"], &context); err != nil {
			t.Fatal(err)
		}
		if _, ok := context["stack"]; ok {
			t.Errorf("a module's plan input has a stack: %s", input["infraweave"])
		}
		if got := members(t, context["module"]); !slices.Equal(got, moduleMembers) {
			t.Errorf("infraweave.module has %v, want %v", got, moduleMembers)
		}
		if kind, _ := runType(t, context["run"]); kind != "TESTING" {
			t.Errorf("infraweave.run.type is %q, want TESTING", kind)
		}
	})

	t.Run("initialization", func(t *testing.T) {
		got, input := evaluate(t, policyapi.Initialization, "InitializationInput", `deny contains "no" if input.module.id != ""
`, func(acct kernel.AccountID) policyapi.RunInputFacts {
			return testRunFacts(acct, policyapi.Initialization, kernel.RunStateReady)
		})
		if got.Outcome != policyapi.Deny {
			t.Errorf("the decision is %+v, want a deny", got)
		}
		names := make([]string, 0, len(input))
		for k := range input {
			names = append(names, k)
		}
		slices.Sort(names)
		if want := []string{"commit", "module", "request", "run"}; !slices.Equal(names, want) {
			t.Errorf("the input has %v, want %v", names, want)
		}
		if got := members(t, input["module"]); !slices.Equal(got, moduleMembers) {
			t.Errorf("module has %v, want %v", got, moduleMembers)
		}
	})

	t.Run("approval", func(t *testing.T) {
		got, input := evaluate(t, policyapi.Approval, "ApprovalInput", `approve if input.stack.state == "NONE"

reject if count(input.reviews.current.rejections) > 0
`, func(acct kernel.AccountID) policyapi.RunInputFacts {
			f := testRunFacts(acct, policyapi.Approval, kernel.RunStateQueued)
			none := policyapi.ReviewGroupFacts{Approvals: []policyapi.ReviewFacts{}, Rejections: []policyapi.ReviewFacts{}}
			f.Reviews = fact(policyapi.ReviewsFacts{Current: none, Older: none})
			return f
		})
		if got.Outcome != policyapi.Approve {
			t.Errorf("the decision is %+v, want an approval", got)
		}
		names := make([]string, 0, len(input))
		for k := range input {
			names = append(names, k)
		}
		slices.Sort(names)
		if want := []string{"reviews", "run", "stack"}; !slices.Equal(names, want) {
			t.Errorf("the input has %v, want %v", names, want)
		}
		if kind, command := runType(t, input["run"]); kind != "TESTING" || string(command) != `""` {
			t.Errorf("the run is of type %q with command %s, want TESTING with an empty one", kind, command)
		}
		var stack map[string]json.RawMessage
		if err := json.Unmarshal(input["stack"], &stack); err != nil {
			t.Fatal(err)
		}
		for member, want := range map[string]string{
			"id": `"terraform-aws-vpc"`, "name": `"vpc"`, "state": `"NONE"`, "autodeploy": `false`, "terraform_version": `null`,
			"locked_by": `null`, "roles": `[]`, "terraform_workflow_tool": `"OPEN_TOFU"`, "administrative": `true`,
			"branch": `"main"`, "namespace": `"infra"`, "project_root": `"network"`, "repository": `"terraform-aws-vpc"`,
			"labels": `["network"]`,
		} {
			if got := string(stack[member]); got != want {
				t.Errorf("stack.%s is %s, want %s", member, got, want)
			}
		}
		// ref: capture C384
		for member, want := range map[string][2]string{"worker_pool": {"id", `"pool"`}, "tracked_commit": {"hash", `"head"`}} {
			var nested map[string]json.RawMessage
			if err := json.Unmarshal(stack[member], &nested); err != nil {
				t.Fatal(err)
			}
			if got := string(nested[want[0]]); got != want[1] {
				t.Errorf("stack.%s.%s is %s, want %s", member, want[0], got, want[1])
			}
		}
	})
}
