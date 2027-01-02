package policy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputs"
)

func runUpdatedFacts() *policyapi.RunUpdatedFacts {
	facts := inputFacts()
	facts.Type = policyapi.Notification
	facts.Run.State = kernel.RunStateFinished
	return &policyapi.RunUpdatedFacts{
		Subject: facts,
		History: []policyapi.TransitionFacts{{State: kernel.RunStateQueued}, {State: kernel.RunStateFinished, Note: known("done"), Username: known("alice")}},
		Timing:  []policyapi.StateTimingFacts{{State: kernel.RunStateQueued, Duration: 90 * time.Second}},
		Receipts: []policyapi.ReceiptFacts{
			{Type: string(policyapi.Plan), Name: "guard", Outcome: string(policyapi.Warn), Flags: []string{"seen"}},
			{Type: string(policyapi.Approval), Name: "review", Outcome: string(policyapi.Approve)},
		},
		Plan: &policyapi.PlanDecision{Warn: []string{"careful"}},
		URL:  "https://weave.example/stack/infra/run/" + facts.Run.ID.String(),
	}
}

const (
	moduleVersion = `{"module":{"administrative":false,"branch":"main","id":"vpc","labels":[],"name":"vpc","namespace":"org","project_root":"","repository":"vpc","space":{"id":"root","name":"root","labels":[]},"terraform_provider":"aws","worker_pool":null},"version":{"commit":{"author":"a","branch":"main","created_at":1,"hash":"abc","message":"m"},"created_at":1,"id":"v","latest":true,"number":"1.0.0","state":"ACTIVE","test_runs":[]}}`
	workerUsage   = `{"severity":"WARNING","message":"m","contracted_limit":10,"contracted_percentile":95,"concurrency_at_contracted_percentile":6,"previous_concurrency_at_contracted_percentile":5,"limit_ratio":0.6,"previous_limit_ratio":0.5,"burst_budget_minutes":0,"burst_used_minutes":0,"burst_remaining_minutes":0,"burst_ratio":0,"previous_burst_used_minutes":0,"previous_burst_ratio":0,"cycle_start":1,"cycle_end":2}`
)

func TestUnitNotificationInputConformsToContract(t *testing.T) {
	module := runUpdatedFacts()
	module.Subject.Stack = policyapi.StackFacts{}
	module.Subject.Module = &policyapi.ModuleFacts{
		Branch:            "main",
		ID:                "vpc",
		Name:              "vpc",
		Namespace:         "org",
		Repository:        "vpc",
		TerraformProvider: "aws",
		Space:             policyapi.SpaceFacts{ID: "root", Name: "root", Labels: known([]string{})},
	}
	module.Subject.ModuleTrackedCommit, module.Subject.ModuleWorkflowTool = policyapi.Fact[policyapi.CommitFacts]{Known: true}, known("TERRAFORM_FOSS")
	module.Plan, module.Timing = nil, nil
	for name, set := range map[string]func(*policyapi.NotificationFacts){
		"run_updated":           func(f *policyapi.NotificationFacts) { f.Run = runUpdatedFacts() },
		"run_updated on module": func(f *policyapi.NotificationFacts) { f.Run = module },
		"module_version":        func(f *policyapi.NotificationFacts) { f.ModuleVersion = json.RawMessage(moduleVersion) },
		"worker_usage":          func(f *policyapi.NotificationFacts) { f.WorkerUsage = json.RawMessage(workerUsage) },
		"internal_error": func(f *policyapi.NotificationFacts) {
			f.InternalError = &policyapi.InternalErrorFacts{Error: "It failed.", Message: "HTTP 500", Severity: "ERROR"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			facts := policyapi.NotificationFacts{AccountName: "account-a", Webhooks: []policyapi.WebhookFacts{{ID: "pager", Labels: nil}}}
			set(&facts)
			raw, err := (*Service)(nil).BuildNotificationInput(t.Context(), facts)
			if err != nil {
				t.Fatal(err)
			}
			if err := inputs.Validate(string(policyapi.Notification), raw); err != nil {
				t.Error(err)
			}
			var got struct {
				Account  struct{ Name string }
				Webhooks []json.RawMessage `json:"webhook_endpoints"` //nolint:tagliatelle // the contract's spelling
			}
			if err := json.Unmarshal(raw, &got); err != nil || //nolint:musttag // Account.Name matches name
				got.Account.Name != "account-a" || len(got.Webhooks) != 1 {
				t.Errorf("%s: %v", raw, err)
			}
		})
	}
}

// TestUnitRunUpdatedInputMatchesTheObservedShape holds the document to the
// members Spacelift's own has, wherever infraweave knows the fact.
func TestUnitRunUpdatedInputMatchesTheObservedShape(t *testing.T) {
	raw, err := (*Service)(nil).BuildNotificationInput(t.Context(), policyapi.NotificationFacts{AccountName: "a", Run: runUpdatedFacts()})
	if err != nil {
		t.Fatal(err)
	}
	observed, err := repofiles.Read(t, "test/fixtures/policy-inputs/notification-finished.json")
	if err != nil {
		t.Fatal(err)
	}
	type document struct {
		RunUpdated map[string]json.RawMessage `json:"run_updated"` //nolint:tagliatelle // the contract's spelling
	}
	var got, want document
	if json.Unmarshal(raw, &got) != nil || json.Unmarshal(observed, &want) != nil {
		t.Fatal("undecodable document")
	}
	for name := range want.RunUpdated {
		if _, ok := got.RunUpdated[name]; !ok {
			t.Errorf("run_updated has no %s", name)
		}
	}
	for name, exact := range map[string]string{
		"state": `"FINISHED"`, "note": `""`, "username": `""`,
		"timing":               `[{"duration":90000000000,"state":"QUEUED"}]`,
		"plan_policy_decision": `{"deny":[],"info":[],"warn":["careful"]}`,
		"policy_receipts":      `[{"type":"PLAN","name":"guard","outcome":"warn","flags":["seen"]},{"type":"APPROVAL","name":"review","outcome":"approve","flags":[]}]`,
	} {
		if string(got.RunUpdated[name]) != exact {
			t.Errorf("%s = %s, want %s", name, got.RunUpdated[name], exact)
		}
	}
	var run struct {
		History []map[string]string `json:"states_history"` //nolint:tagliatelle // the contract's spelling
	}
	if err := json.Unmarshal(got.RunUpdated["run"], &run); err != nil || !slices.EqualFunc(run.History, []map[string]string{
		{"new_state": "QUEUED"}, {"new_state": "FINISHED", "note": "done", "username": "alice"},
	}, func(a, b map[string]string) bool {
		return len(a) == len(b) && a["new_state"] == b["new_state"] && a["note"] == b["note"]
	}) {
		t.Errorf("states_history %v, %v", run.History, err)
	}
}

func TestUnitNotificationInputRefusesWhatIsNotOneEvent(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (*Service)(nil).BuildNotificationInput(ended, policyapi.NotificationFacts{}); !errors.Is(err, context.Canceled) {
		t.Errorf("ended context: %v", err)
	}
	noOwner := runUpdatedFacts()
	noOwner.Subject.Stack = policyapi.StackFacts{}
	noRun := runUpdatedFacts()
	noRun.Subject.Run = policyapi.RunFacts{}
	for name, facts := range map[string]policyapi.NotificationFacts{
		"no event":           {AccountName: "a"},
		"two events":         {AccountName: "a", Run: runUpdatedFacts(), InternalError: &policyapi.InternalErrorFacts{}},
		"no account":         {Run: runUpdatedFacts()},
		"a run of nothing":   {AccountName: "a", Run: noOwner},
		"no run":             {AccountName: "a", Run: noRun},
		"an unknown member":  {AccountName: "a", WorkerUsage: json.RawMessage(`{"surprise":1}`)},
		"an incomplete body": {AccountName: "a", ModuleVersion: json.RawMessage(`{}`)},
	} {
		if raw, err := (*Service)(nil).BuildNotificationInput(t.Context(), facts); !errors.Is(err, policyapi.ErrInput) {
			t.Errorf("%s: %s, %v", name, raw, err)
		}
	}
}
