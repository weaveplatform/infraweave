package assembly

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// publishedInput compiles the input def of the contract the domain
// publishes on its route.
func publishedInput(t *testing.T, d *Domain, def string) *jsonschema.Schema {
	t.Helper()
	r := chi.NewRouter()
	d.Routes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, ContractPattern, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("contract: %d %s", rec.Code, rec.Body)
	}
	doc, err := jsonschema.UnmarshalJSON(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("https://infraweave.test/policy-contract.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("https://infraweave.test/policy-contract.json#/$defs/" + def)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAccPushPoliciesEvaluateOnAModule(t *testing.T) {
	ctx := t.Context()
	db := sqltest.Open(t).Primary()
	acct, space := kernel.AccountID{ULID: kernel.NewULID()}, kernel.NewULID()
	kinds := outbox.NewKinds()
	if err := RegisterEvents(kinds); err != nil {
		t.Fatal(err)
	}
	runtime, err := rego.New(rego.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	policy := kernel.NewULID()
	if _, err := db.Exec(ctx, `INSERT INTO policies (account_id, id, space_id, name, body, type,
		engine_type, created_at, updated_at)
		VALUES ($1, $2, $3, 'Release', $4, 'GIT_PUSH', 'REGO_V1', now(), now())`,
		acct, policy, space, "package infraweave\n\ntrack := input.module.current_version == \"0.0.0\"\n\nmodule_version := \"1.2.3\"\n"); err != nil {
		t.Fatal(err)
	}
	registry := &modules{module: policyapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", Space: space}}
	d := New(Deps{
		DB: db, Spaces: moduleSpaces{space: space}, Runtime: runtime,
		Events: outbox.New(db, queue.New(db), kinds), Now: time.Now,
	})
	d.BindModules(registry)
	at := time.Unix(1795130000, 0).UTC()
	facts := policyapi.PushInputFacts{
		Account: acct,
		Module: &policyapi.ModuleFacts{
			ID: "terraform-aws-vpc", Name: "vpc", Branch: "main", Namespace: "infra", ProjectRoot: "",
			Repository: "terraform-aws-vpc", Labels: []string{"network"}, TerraformProvider: "aws",
			Space: policyapi.SpaceFacts{ID: "top", Name: "Top", Labels: policyapi.Fact[[]string]{Known: true, Value: &[]string{}}},
		},
		ModuleCurrentVersion: "0.0.0",
		Push: policyapi.Fact[policyapi.PushFacts]{Known: true, Value: &policyapi.PushFacts{
			Author: "Alice", Branch: "main", Hash: "head", Message: "Bump", At: at,
			AffectedFiles: []string{"main.tf"}, Tag: policyapi.Fact[string]{Known: true, Value: new("")},
		}},
		PullRequest: policyapi.Fact[policyapi.PullRequestFacts]{Known: true},
	}
	raw, err := d.PushInputBuilder().BuildPushInput(ctx, facts)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := publishedInput(t, d, "PushInput").Validate(doc); err != nil {
		t.Fatalf("the module's push input breaks the published contract: %v\n%s", err, raw)
	}
	var input map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	if _, ok := input["stack"]; ok {
		t.Errorf("a module's push input has a stack: %s", raw)
	}
	members := make([]string, 0, len(input["module"]))
	for k := range input["module"] {
		members = append(members, k)
	}
	slices.Sort(members)
	want := []string{
		"administrative", "branch", "current_version", "id", "labels", "name", "namespace",
		"project_root", "repository", "space", "terraform_provider", "worker_pool",
	}
	if !slices.Equal(members, want) {
		t.Errorf("module members %v, want %v", members, want)
	}

	target := policyapi.Target{Kind: policyapi.ModuleTarget, ID: registry.module.ID}
	evaluate := func() policyapi.Evaluation {
		t.Helper()
		got, err := d.Evaluator().Evaluate(ctx, policyapi.EvaluationRequest{
			Account: acct, Type: policyapi.Push, Target: target,
			BuildInput: func(ctx context.Context) (json.RawMessage, error) {
				return d.PushInputBuilder().BuildPushInput(ctx, facts)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	events := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM events WHERE account_id=$1`, acct).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	registry.attached = []kernel.ULID{policy}
	got := evaluate()
	if got.Push == nil || !got.Push.Track || got.Push.ModuleVersion != "1.2.3" || len(got.Receipts) != 1 {
		t.Fatalf("a module's push decision: %+v, want track with module_version 1.2.3 and one receipt", got)
	}
	registry.attached = nil
	before := events()
	if got := evaluate(); got.Outcome != policyapi.NoPolicies || len(got.Receipts) != 0 || events() != before {
		t.Fatalf("nothing attached: %+v and %d new events, want NO_POLICIES and none", got, events()-before)
	}
}
