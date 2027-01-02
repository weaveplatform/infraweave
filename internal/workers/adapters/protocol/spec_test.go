package protocol_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	gen "github.com/weaveplatform/infraweave/internal/platform/gen/worker"
	"github.com/weaveplatform/infraweave/internal/platform/seal"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// get sends GET path with token as its bearer, when set, and answers the
// status and the decoded body.
func (f *fixture) get(t *testing.T, path, token string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	out := map[string]any{}
	if raw, _ := io.ReadAll(w.Body); len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s answered %q", path, raw)
		}
	}
	return w.Code, out
}

// TestUnitProtocolRunSpec checks that a run's specification answers each
// part of the handover, its state backend among them, a write-only
// variable and file by name alone, and sealed, which the pool's private
// key opens to the handover's secrets for the run's state version.
func TestUnitProtocolRunSpec(t *testing.T) {
	f := newFixture(t)
	f.store.pool.Certificate = f.cert.Raw
	run := kernel.NewULID()
	stackID, integration := kernel.NewULID(), kernel.NewULID()
	at := time.Unix(1_800_000_000, 0)
	root, image, login, value, mode := "infra", "ghcr.io/acme/runner", "alice", "eu", "600"
	refusal := "stacks.infra.before_plan: must be a list"
	doc := []byte(`{"environment":{"TOKEN":"s3cret"},"files":{"key.pem":"AP9BCgA="}}`)
	f.svc.BindScheduler(&scheduler{handover: workersapi.Handover{
		Account: f.store.pool.Account, Pool: f.store.pool.ID, Secrets: crypt.NewValue(doc),
		Spec: workersapi.Spec{
			Notices: []string{"unknown key stacks.infra.befor_plan"}, Refusal: &refusal,
			Run: workersapi.SpecRun{
				Account:      f.store.pool.Account,
				ID:           run,
				Type:         kernel.RunTypeTracked,
				State:        kernel.RunStatePreparing,
				StateVersion: 3,
				TriggeredBy:  "alice",
				Priority:     kernel.RunPriorityNormal,
				CreatedAt:    at,
			},
			Stack: workersapi.SpecStack{
				ID:   stackID,
				Slug: "infra", Name: "Infra", Space: "legacy", Repository: "infra",
				Branch: "main", ProjectRoot: &root, Vendor: "terraform",
				VendorConfig:                 json.RawMessage(`{"version":"1.9"}`),
				EnableWellKnownSecretMasking: true,
				EnableSensitiveOutputUpload:  true,
			},
			Commit: workersapi.SpecCommit{
				Branch: "feature/source",
				Hash:   "abc", URL: "https://example.com/abc", Message: "Fix", AuthorName: "Alice",
				AuthorLogin: &login, Timestamp: at,
			},
			RuntimeConfig: json.RawMessage(`{"projectRoot":"infra"}`),
			RunnerImage:   &image,
			RegistryHost:  "infraweave.example.test",
			StateBackend:  &workersapi.StateBackend{Path: "/state/v1/stacks/" + run.String()},
			Source: workersapi.SpecSource{
				Kind: workersapi.SourceArchive, URL: "https://store.example.com/sources/a",
				SparsePaths: []string{"infra", "modules"},
			},
			Tool: &workersapi.SpecTool{
				Name: "tofu", Version: "1.11.2", Download: true, CPUProfiling: true,
				ConcisePlan: true, ConciseApply: true, LockfileReadonly: true,
			},
			Terragrunt: &workersapi.SpecTerragrunt{Version: "0.93.3", Download: true, RunAll: true},
			Task:       &kernel.Task{Command: "make check", SkipInitialization: true},
			Targets:    []string{"aws_instance.web", `module.app["a"]`},
			Hooks:      map[string][]string{"beforeInit": {"echo hi"}},
			Environment: []workersapi.Variable{
				{Name: "REGION", Value: &value}, {Name: "TOKEN", WriteOnly: true},
			},
			Files: []workersapi.File{
				{Path: "a.tf", Checksum: "x", Content: []byte("terraform {}")},
				{Path: "key.pem", Mode: &mode, Checksum: "y", WriteOnly: true},
				{Path: "binary.bin", Checksum: "z", Content: []byte{0, 0xff, 'A', '\n', 0}},
			},
			CloudAssumptions: []workersapi.CloudAssumption{
				{
					Integration: integration, IntegrationName: "Deploy", RoleARN: "arn:aws:iam::222222222222:role/deploy",
					AssumeWith: "WORKER_CREDENTIALS",
					ExternalID: "ours", SessionName: run.String() + "@infra@acme", DurationSeconds: 7200,
					Region: "eu-west-1", Tags: map[string]string{"run": run.String()},
				},
				{
					Integration: integration, IntegrationName: "Plain", RoleARN: "arn:aws:iam::222222222222:role/plain",
					AssumeWith: "RUN_TOKEN",
					ExternalID: "acme@x@infra@read", SessionName: "s", DurationSeconds: 900,
				},
			},
			AzureExchange: &workersapi.AzureExchange{
				Integration: integration, IntegrationName: "Azure", TenantID: "9a9b9c9d-0000-1111-2222-333344445555",
				ClientID: "5a5b5c5d-6666-7777-8888-999900001111", Provider: workersapi.IdentityGCPServiceAccount,
			},
			GCPExchange: &workersapi.GCPExchange{
				Integration: stackID, IntegrationName: "gcp:infra",
				Audience:       "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/workers/providers/azure-hosts",
				ServiceAccount: "deploy@customer.iam.gserviceaccount.com", Scopes: []string{"https://www.googleapis.com/auth/compute"},
				LifetimeSeconds: 3600, TokenAudience: "api://infraweave-gcp", Provider: workersapi.IdentityAzureManaged,
			},
		},
	}})
	code, body := f.get(t, "/runs/"+run.String()+"/spec", "run."+run.String())
	if code != http.StatusOK {
		t.Fatalf("spec = %d %v", code, body)
	}
	raw, _ := body["sealed"].(string)
	sealed, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := f.key.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := seal.OpenEnvelope(priv, run.String(), 3, sealed); err != nil ||
		string(plain) != string(doc) {
		t.Errorf("opened %q, %v", plain, err)
	}
	delete(body, "sealed")
	want := map[string]any{
		"planSanitization": "DEFAULT",
		"notices":          []any{"unknown key stacks.infra.befor_plan"}, "refusal": refusal,
		"run": map[string]any{
			"account":        f.store.pool.Account.String(),
			"id":             run.String(),
			"type":           "TRACKED",
			"state":          "PREPARING",
			"stateVersion":   3.0,
			"triggeredBy":    "alice",
			"priority":       "normal",
			"driftDetection": false,
			"createdAt":      1.8e9,
		},
		"stack": map[string]any{
			"ulid": stackID.String(), "id": "infra", "name": "Infra", "space": "legacy", "labels": []any{},
			"repository": "infra", "branch": "main", "projectRoot": "infra",
			"vendor": "terraform", "vendorConfig": map[string]any{"version": "1.9"},
			"enableWellKnownSecretMasking": true,
			"enableSensitiveOutputUpload":  true,
		},
		"commit": map[string]any{
			"branch": "feature/source", "hash": "abc", "url": "https://example.com/abc", "message": "Fix",
			"authorName": "Alice", "authorLogin": "alice", "timestamp": 1.8e9,
		},
		"runtimeConfig": map[string]any{"projectRoot": "infra"},
		"runnerImage":   "ghcr.io/acme/runner",
		"registryHost":  "infraweave.example.test",
		"stateBackend":  map[string]any{"path": "/state/v1/stacks/" + run.String()},
		"source": map[string]any{
			"kind": "archive", "url": "https://store.example.com/sources/a",
			"sparsePaths": []any{"infra", "modules"},
		},
		"tool": map[string]any{
			"name": "tofu", "version": "1.11.2", "download": true, "enableCPUProfiling": true,
			"concisePlan": true, "conciseApply": true, "lockfileReadonly": true,
		},
		"terragrunt": map[string]any{"version": "0.93.3", "download": true, "runAll": true},
		"task":       map[string]any{"command": "make check", "skipInitialization": true},
		"targets":    []any{"aws_instance.web", `module.app["a"]`},
		"hooks":      map[string]any{"beforeInit": []any{"echo hi"}},
		"environment": []any{
			map[string]any{"name": "REGION", "value": "eu", "writeOnly": false},
			map[string]any{"name": "TOKEN", "writeOnly": true},
		},
		"files": []any{
			map[string]any{
				"path": "a.tf", "checksum": "x", "writeOnly": false,
				"content": base64.StdEncoding.EncodeToString([]byte("terraform {}")),
			},
			map[string]any{
				"path":      "key.pem",
				"fileMode":  "600",
				"checksum":  "y",
				"writeOnly": true,
			},
			map[string]any{
				"path": "binary.bin", "checksum": "z", "writeOnly": false, "content": "AP9BCgA=",
			},
		},
		"cloudAssumptions": []any{
			map[string]any{
				"integrationId": integration.String(), "integration": "Deploy", "assumeWith": "WORKER_CREDENTIALS",
				"roleArn": "arn:aws:iam::222222222222:role/deploy", "externalId": "ours",
				"sessionName": run.String() + "@infra@acme", "durationSeconds": 7200.0,
				"region": "eu-west-1", "tags": map[string]any{"run": run.String()},
			},
			map[string]any{
				"integrationId": integration.String(), "integration": "Plain", "assumeWith": "RUN_TOKEN",
				"roleArn": "arn:aws:iam::222222222222:role/plain", "externalId": "acme@x@infra@read",
				"sessionName": "s", "durationSeconds": 900.0, "tags": map[string]any{},
			},
		},
		"azureExchange": map[string]any{
			"integrationId": integration.String(), "integration": "Azure",
			"tenantId": "9a9b9c9d-0000-1111-2222-333344445555", "clientId": "5a5b5c5d-6666-7777-8888-999900001111",
			"identityProvider": "GCP_SERVICE_ACCOUNT",
		},
		"gcpExchange": map[string]any{
			"integrationId": stackID.String(), "integration": "gcp:infra",
			"audience":       "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/workers/providers/azure-hosts",
			"serviceAccount": "deploy@customer.iam.gserviceaccount.com", "scopes": []any{"https://www.googleapis.com/auth/compute"},
			"lifetimeSeconds": 3600.0, "tokenAudience": "api://infraweave-gcp", "identityProvider": "AZURE_MANAGED_IDENTITY",
		},
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("spec = %v\nwant %v", body, want)
	}
}

// TestUnitProtocolRunSpecRefused checks that the specification refuses
// no token, another run's token and a malformed run ID with 401, a run
// not on a worker with 409 invalid-state, and a template that fails to
// render with 422; and that a handover with nothing optional answers
// empty hooks, environment and files rather than null, and no state
// backend, tool or Terragrunt.
func TestUnitProtocolRunSpecRefused(t *testing.T) {
	f := newFixture(t)
	f.store.pool.Certificate = f.cert.Raw
	run := kernel.NewULID()
	sch := &scheduler{handover: workersapi.Handover{
		Pool: f.store.pool.ID, Secrets: crypt.NewValue([]byte(`{}`)),
		Spec: workersapi.Spec{Run: workersapi.SpecRun{ID: run}},
	}}
	f.svc.BindScheduler(sch)
	path := "/runs/" + run.String() + "/spec"
	for name, tc := range map[string]struct{ path, token string }{
		"no token":          {path, ""},
		"another run's":     {path, "run." + kernel.NewULID().String()},
		"a malformed run":   {"/runs/nope/spec", "run." + run.String()},
		"a session token's": {path, "session." + kernel.NewULID().String()},
	} {
		if code, body := f.get(t, tc.path, tc.token); code != http.StatusUnauthorized ||
			body["type"] != "urn:infraweave:problem:unauthenticated" {
			t.Errorf("%s = %d %v", name, code, body)
		}
	}
	code, body := f.get(t, path, "run."+run.String())
	if code != http.StatusOK || !reflect.DeepEqual(body["hooks"], map[string]any{}) ||
		!reflect.DeepEqual(body["environment"], []any{}) ||
		!reflect.DeepEqual(body["files"], []any{}) || body["runtimeConfig"] != nil ||
		body["stateBackend"] != nil || body["tool"] != nil || body["terragrunt"] != nil {
		t.Errorf("a bare handover = %d %v", code, body)
	}
	sch.err = workersapi.ErrNotOnWorker
	if code, body := f.get(t, path, "run."+run.String()); code != http.StatusConflict ||
		body["type"] != "urn:infraweave:problem:invalid-state" {
		t.Errorf("not on a worker = %d %v", code, body)
	}
	sch.err = &kernel.Invalid{Detail: "The variable URL's template does not render."}
	if code, body := f.get(t, path, "run."+run.String()); code != http.StatusUnprocessableEntity ||
		body["type"] != "urn:infraweave:problem:validation-failed" {
		t.Errorf("a template that fails = %d %v", code, body)
	}
}

// TestUnitProtocolTargetsBounds holds RunSpec.targets' bounds to the 1 to
// kernel.MaxTargets addresses of 1 to kernel.MaxTarget characters a
// targeted replan holds.
func TestUnitProtocolTargetsBounds(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	targets := spec.Components.Schemas["RunSpec"].Value.Properties["targets"].Value
	if targets.MinItems != 1 || targets.MaxItems == nil || *targets.MaxItems != kernel.MaxTargets {
		t.Errorf("targets holds %d to %v addresses, want 1 to %d", targets.MinItems,
			targets.MaxItems, kernel.MaxTargets)
	}
	item := targets.Items.Value
	if item.MinLength != 1 || item.MaxLength == nil || *item.MaxLength != kernel.MaxTarget {
		t.Errorf("an address is %d to %v characters, want 1 to %d", item.MinLength,
			item.MaxLength, kernel.MaxTarget)
	}
}
