package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/oauth2"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The made-up identifiers of a deployed target's run-time grants.
const (
	grantTenant       = "33333333-3333-3333-3333-333333333333"
	grantSubscription = "22222222-2222-2222-2222-222222222222"
	grantClient       = "66666666-6666-6666-6666-666666666666"
	grantOperator     = "55555555-5555-5555-5555-555555555555"
	grantAssertion    = "github-token"
	integrationApp    = "77777777-7777-7777-7777-777777777777"
	integrationSP     = "88888888-8888-8888-8888-888888888888"
	partyScope        = "/subscriptions/" + grantSubscription + "/resourceGroups/workers/providers/Microsoft.Storage/storageAccounts/iwfed/blobServices/default/containers/server"
	grantBucket       = "iwfed-server"
	grantEmail        = "stack@integrations.iam.gserviceaccount.com"
)

// cloudCall is one request the modelled clouds answered.
type cloudCall struct {
	Method, Path, Query, Auth string
	Body                      []byte
}

// modelledClouds serve, on one chi router over TLS, Entra ID's discovery
// and token endpoints from entrafake, which knows the grant principal and
// the operator application by the same assertion, and model Graph's
// servicePrincipals, Azure Resource Manager's role assignments and Cloud
// Storage's bucket IAM routes, recording every call.
type modelledClouds struct {
	entra *entrafake.Fake
	srv   *httptest.Server
	mu    sync.Mutex
	calls []cloudCall
	// spExists makes the service principal's creation answer that the
	// tenant holds it; principalLag is how many role assignments answer
	// PrincipalNotFound first; policy is the bucket's policy, and
	// staleWrites how many writes answer 412 first; applicationLag is how
	// many consents answer first that the application has no backing
	// object, as Graph does until it has replicated one just created.
	spExists       bool
	principalLag   int
	applicationLag int
	policy         bucketPolicy
	staleWrites    int
	// accountLag is how many policy writes answer first that the new
	// service account does not exist, as Cloud Storage does until IAM has
	// propagated it.
	accountLag int
	// deletedLag is how many policy writes answer after those that a
	// member the policy shows as deleted is not, as Cloud Storage does
	// while IAM propagates a service account just created.
	deletedLag int
}

func newModelledClouds(t *testing.T) *modelledClouds {
	t.Helper()
	m := &modelledClouds{entra: entrafake.New()}
	m.entra.AddAssertion(grantTenant, grantClient, grantAssertion)
	m.entra.AddAssertion(grantTenant, grantOperator, grantAssertion)
	r := chi.NewRouter()
	r.Get("/{tenant}/v2.0/.well-known/openid-configuration", m.entra.ServeHTTP)
	r.Post("/{tenant}/oauth2/v2.0/token", m.entra.ServeHTTP)
	r.Post("/v1.0/servicePrincipals", func(w http.ResponseWriter, req *http.Request) {
		m.record(req)
		m.mu.Lock()
		lag := m.applicationLag > 0
		m.applicationLag--
		m.mu.Unlock()
		if lag {
			writeAnswer(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
				"code": "Request_BadRequest", "details": []map[string]string{{"code": noBackingApplication, "target": "appId"}},
			}})
			return
		}
		if m.spExists {
			writeAnswer(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": sameKeyValue}})
			return
		}
		writeAnswer(w, http.StatusCreated, map[string]string{"id": integrationSP, "appId": integrationApp})
	})
	r.Get("/v1.0/servicePrincipals", func(w http.ResponseWriter, req *http.Request) {
		m.record(req)
		writeAnswer(w, http.StatusOK, map[string]any{"value": []map[string]string{{"id": integrationSP}}})
	})
	r.Put("/subscriptions/*", func(w http.ResponseWriter, req *http.Request) {
		m.record(req)
		m.mu.Lock()
		lag := m.principalLag > 0
		m.principalLag--
		m.mu.Unlock()
		if lag {
			writeAnswer(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "PrincipalNotFound"}})
			return
		}
		writeAnswer(w, http.StatusCreated, map[string]any{"id": req.URL.Path})
	})
	r.Get("/storage/v1/b/{bucket}/iam", func(w http.ResponseWriter, req *http.Request) {
		m.record(req)
		m.mu.Lock()
		defer m.mu.Unlock()
		writeAnswer(w, http.StatusOK, m.policy)
	})
	r.Put("/storage/v1/b/{bucket}/iam", func(w http.ResponseWriter, req *http.Request) {
		body := m.record(req)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.accountLag > 0 {
			m.accountLag--
			writeAnswer(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
				"code": 400, "message": "Service account " + grantEmail + " does not exist.",
			}})
			return
		}
		if m.deletedLag > 0 {
			m.deletedLag--
			writeAnswer(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
				"code": 400, "message": "Deleted member 'earlier@integrations.iam.gserviceaccount.com?uid=1' is not deleted.",
			}})
			return
		}
		var got bucketPolicy
		if json.Unmarshal(body, &got) != nil || got.Etag != m.policy.Etag || m.staleWrites > 0 {
			m.staleWrites--
			m.policy.Etag += "x"
			writeAnswer(w, http.StatusPreconditionFailed, map[string]any{"error": map[string]any{"code": 412}})
			return
		}
		got.Etag += "x"
		m.policy = got
		writeAnswer(w, http.StatusOK, got)
	})
	m.srv = httptest.NewTLSServer(r)
	t.Cleanup(m.srv.Close)
	return m
}

func writeAnswer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // a test's answer
}

func (m *modelledClouds) record(req *http.Request) []byte {
	body, _ := io.ReadAll(req.Body)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, cloudCall{Method: req.Method, Path: req.URL.Path, Query: req.URL.RawQuery, Auth: req.Header.Get("Authorization"), Body: body})
	return body
}

func (m *modelledClouds) recorded() []cloudCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// grants are the modelled clouds' endpoints, with the run's Google Cloud
// identity a static token.
func (m *modelledClouds) grants() cloudGrants {
	return cloudGrants{
		authority: m.srv.URL + "/", graph: m.srv.URL, arm: m.srv.URL, storage: m.srv.URL, client: m.srv.Client(),
		gcpTokens: func(context.Context) (oauth2.TokenSource, error) {
			return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "run-gcp-token"}), nil
		},
		wait: time.Millisecond,
	}
}

// deployedGrantSteps are relying-party steps on a deployed target whose
// manifest names the federation identifiers, holding an azure and a gcp
// relying party granted at run time, with GitHub's token in the file
// AZURE_FEDERATED_TOKEN_FILE names.
func deployedGrantSteps(t *testing.T, m *modelledClouds, federation *deployment.FederationAzure) *relyingPartySteps {
	t.Helper()
	token := filepath.Join(t.TempDir(), "federated-token")
	if err := os.WriteFile(token, []byte(grantAssertion+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(federatedTokenFile, token)
	w := harness.StepWorld(t, &harness.Deployed{}, &deployment.Manifest{Federation: &deployment.Federation{Azure: federation}})
	r := &relyingPartySteps{
		w: w, grants: m.grants(), grantees: map[string]string{},
		integrations: map[string]string{"deploy": integrationApp, "gcp:s": grantEmail},
		parties: map[string][]deployment.RelyingParty{
			"azure": {{Cloud: "azure", Name: "server", Grant: deployment.GrantGrantedAtRunTime, Principal: map[string]string{"scope": partyScope}}},
			"gcp": {{
				Cloud: "gcp", Name: "server", Grant: deployment.GrantGrantedAtRunTime,
				Value: deployment.RelyingPartyValue{Locator: "https://storage.googleapis.com/storage/v1/b/" + grantBucket + "/o/value?alt=media"},
			}},
		},
	}
	return r
}

// azureFederation is the manifest's azure federation section.
func azureFederation() *deployment.FederationAzure {
	return &deployment.FederationAzure{TenantID: grantTenant, SubscriptionID: grantSubscription, OperatorClientID: grantOperator, GrantClientID: grantClient}
}

func TestUnitTheAzureGrantSignsInAsTheGrantPrincipalNeverTheOwner(t *testing.T) {
	m := newModelledClouds(t)
	r := deployedGrantSteps(t, m, azureFederation())
	if err := r.azureGrant(t.Context(), "deploy", "server"); err != nil {
		t.Fatal(err)
	}
	var scopes []string
	for _, c := range m.entra.Calls() {
		if !strings.HasSuffix(c.Path, "/oauth2/v2.0/token") {
			continue
		}
		if c.Client != grantClient || c.Tenant != grantTenant || c.Status != http.StatusOK {
			t.Errorf("a token was asked for as %s in %s, answering %d; want the grant principal", c.Client, c.Tenant, c.Status)
		}
		scopes = append(scopes, strings.Fields(c.Scope)[0])
	}
	slices.Sort(scopes)
	if want := []string{graphScope, armScope}; !slices.Equal(slices.Compact(scopes), want) {
		t.Errorf("the grant principal asked for %v, want tokens for %v", scopes, want)
	}
	for _, c := range m.recorded() {
		if !strings.HasPrefix(c.Auth, "Bearer ") || len(c.Auth) <= len("Bearer ") {
			t.Errorf("%s %s carries no bearer token", c.Method, c.Path)
		}
	}
	if r.grantees["azure/server"] != integrationApp {
		t.Errorf("the grant records %v", r.grantees)
	}

	for name, f := range map[string]*deployment.FederationAzure{
		"no grant principal":                  {TenantID: grantTenant, SubscriptionID: grantSubscription, OperatorClientID: grantOperator},
		"the operator application as grantor": {TenantID: grantTenant, SubscriptionID: grantSubscription, OperatorClientID: grantOperator, GrantClientID: grantOperator},
		"a scope outside the subscription":    {TenantID: grantTenant, SubscriptionID: "99999999-9999-9999-9999-999999999999", OperatorClientID: grantOperator, GrantClientID: grantClient},
	} {
		m := newModelledClouds(t)
		r := deployedGrantSteps(t, m, f)
		if err := r.azureGrant(t.Context(), "deploy", "server"); !errors.Is(err, harness.ErrStep) {
			t.Errorf("%s: %v", name, err)
		}
		if calls := m.entra.Calls(); len(calls) > 0 || len(m.recorded()) > 0 || len(r.grantees) > 0 {
			t.Errorf("%s: the refused grant called %+v and %+v and granted %v", name, calls, m.recorded(), r.grantees)
		}
	}
}

func TestUnitTheAzureGrantCreatesTheServicePrincipalThenAssignsTheReaderRole(t *testing.T) {
	for name, c := range map[string]struct {
		exists bool
		lag    int
		want   []string
	}{
		"a new service principal that reaches Resource Manager late": {lag: 2, want: []string{"POST", "PUT", "PUT", "PUT"}},
		"a service principal the tenant holds":                       {exists: true, want: []string{"POST", "GET", "PUT"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newModelledClouds(t)
			m.spExists, m.principalLag = c.exists, c.lag
			r := deployedGrantSteps(t, m, azureFederation())
			if err := r.azureGrant(t.Context(), "deploy", "server"); err != nil {
				t.Fatal(err)
			}
			calls := m.recorded()
			methods := make([]string, 0, len(calls))
			for _, call := range calls {
				methods = append(methods, call.Method)
			}
			if !slices.Equal(methods, c.want) {
				t.Fatalf("the grant sent %v, want %v", methods, c.want)
			}
			var consent map[string]string
			if err := json.Unmarshal(calls[0].Body, &consent); err != nil || calls[0].Path != "/v1.0/servicePrincipals" ||
				len(consent) != 1 || consent["appId"] != integrationApp {
				t.Errorf("the consent was %s %s", calls[0].Path, calls[0].Body)
			}
			if c.exists && calls[1].Query != "$filter=appId%20eq%20%27"+integrationApp+"%27" {
				t.Errorf("the service principal was read back with %q", calls[1].Query)
			}
			last := calls[len(calls)-1]
			prefix := partyScope + "/providers/Microsoft.Authorization/roleAssignments/"
			if !strings.HasPrefix(last.Path, prefix) || strings.Contains(strings.TrimPrefix(last.Path, prefix), "/") ||
				last.Query != "api-version="+roleAssignmentsAPI {
				t.Errorf("the role assignment was put at %s?%s", last.Path, last.Query)
			}
			for _, put := range calls[len(calls)-c.lag-1:] {
				if put.Path != last.Path {
					t.Errorf("a retry put another assignment: %s", put.Path)
				}
			}
			var assignment struct {
				Properties map[string]string `json:"properties"`
			}
			want := map[string]string{
				"roleDefinitionId": "/subscriptions/" + grantSubscription + "/providers/Microsoft.Authorization/roleDefinitions/" + blobDataReaderRole,
				"principalId":      integrationSP, "principalType": "ServicePrincipal",
			}
			if err := json.Unmarshal(last.Body, &assignment); err != nil || len(assignment.Properties) != len(want) {
				t.Fatalf("the assignment was %s", last.Body)
			}
			for k, v := range want {
				if assignment.Properties[k] != v {
					t.Errorf("the assignment's %s is %q, want %q", k, assignment.Properties[k], v)
				}
			}
		})
	}
	m := newModelledClouds(t)
	m.principalLag = 100
	r := deployedGrantSteps(t, m, azureFederation())
	r.grants.retries = 3
	if err := r.azureGrant(t.Context(), "deploy", "server"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "PrincipalNotFound") {
		t.Errorf("a service principal that never reaches Resource Manager: %v", err)
	}
	if len(r.grantees) > 0 {
		t.Errorf("a failed grant recorded %v", r.grantees)
	}
}

func TestUnitTheGCPGrantAddsOnlyTheObjectViewerBinding(t *testing.T) {
	member := "serviceAccount:" + grantEmail
	condition := json.RawMessage(`{"title":"later","expression":"resource.name.startsWith(\"projects/_/buckets/b\")"}`)
	initial := func() bucketPolicy {
		return bucketPolicy{Kind: "storage#policy", ResourceID: "projects/_/buckets/" + grantBucket, Version: 3, Etag: "CAE=", Bindings: []bucketBinding{
			{Role: "roles/storage.legacyBucketOwner", Members: []string{"projectOwner:federation"}},
			{Role: objectViewerRole, Members: []string{"serviceAccount:other@p.iam.gserviceaccount.com"}, Condition: condition},
		}}
	}
	for name, c := range map[string]struct {
		stale int
		puts  int
	}{
		"a policy no one else writes":           {puts: 1},
		"a policy another writer changes first": {stale: 1, puts: 2},
	} {
		t.Run(name, func(t *testing.T) {
			m := newModelledClouds(t)
			m.policy, m.staleWrites = initial(), c.stale
			r := deployedGrantSteps(t, m, azureFederation())
			if err := r.gcpGrant(t.Context(), "s", "server"); err != nil {
				t.Fatal(err)
			}
			puts := 0
			for _, call := range m.recorded() {
				if call.Auth != "Bearer run-gcp-token" || call.Path != "/storage/v1/b/"+grantBucket+"/iam" {
					t.Errorf("%s %s as %q", call.Method, call.Path, call.Auth)
				}
				if call.Method == http.MethodGet && call.Query != "optionsRequestedPolicyVersion=3" {
					t.Errorf("the policy was read with %q", call.Query)
				}
				if call.Method == http.MethodPut {
					puts++
				}
			}
			if puts != c.puts {
				t.Errorf("the grant wrote the policy %d times, want %d", puts, c.puts)
			}
			want := initial()
			want.Bindings = append(want.Bindings, bucketBinding{Role: objectViewerRole, Members: []string{member}})
			got := m.policy
			if len(got.Bindings) != len(want.Bindings) || got.Version != 3 {
				t.Fatalf("the policy is %+v, want %+v", got, want)
			}
			for i, b := range want.Bindings {
				if got.Bindings[i].Role != b.Role || !slices.Equal(got.Bindings[i].Members, b.Members) || string(got.Bindings[i].Condition) != string(b.Condition) {
					t.Errorf("binding %d is %+v, want %+v", i, got.Bindings[i], b)
				}
			}
			if r.grantees["gcp/server"] != grantEmail {
				t.Errorf("the grant records %v", r.grantees)
			}
		})
	}
	m := newModelledClouds(t)
	m.policy = initial()
	m.policy.Bindings = append(m.policy.Bindings, bucketBinding{Role: objectViewerRole, Members: []string{member}})
	r := deployedGrantSteps(t, m, azureFederation())
	if err := r.gcpGrant(t.Context(), "s", "server"); err != nil {
		t.Fatal(err)
	}
	for _, call := range m.recorded() {
		if call.Method != http.MethodGet {
			t.Errorf("a binding the policy holds was written again: %s", call.Method)
		}
	}
	m.staleWrites = 100
	m.policy = initial()
	r.grants.retries = 2
	if err := r.gcpGrant(t.Context(), "s", "server"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "412") {
		t.Errorf("a policy that changes under every write: %v", err)
	}
}

func TestUnitTheAzureGrantWaitsForGraphToReplicateTheIntegrationsApplication(t *testing.T) {
	m := newModelledClouds(t)
	m.applicationLag = 2
	r := deployedGrantSteps(t, m, azureFederation())
	if err := r.azureGrant(t.Context(), "deploy", "server"); err != nil {
		t.Fatalf("a consent Graph answers once it has replicated the application: %v", err)
	}
	calls := m.recorded()
	methods := make([]string, 0, len(calls))
	for _, call := range calls {
		methods = append(methods, call.Method+" "+call.Path[:min(len(call.Path), len("/v1.0/servicePrincipals"))])
	}
	if want := []string{"POST /v1.0/servicePrincipals", "POST /v1.0/servicePrincipals", "POST /v1.0/servicePrincipals"}; len(methods) != 4 || !slices.Equal(methods[:3], want) {
		t.Errorf("the grant sent %v, want three consents and the role assignment", methods)
	}

	m = newModelledClouds(t)
	m.applicationLag = 5
	r = deployedGrantSteps(t, m, azureFederation())
	r.grants.retries = 2
	err := r.azureGrant(t.Context(), "deploy", "server")
	if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), noBackingApplication) {
		t.Errorf("a consent Graph never replicates the application for: %v", err)
	}
	if n := len(m.recorded()); n != 2 {
		t.Errorf("%d calls, want the 2 consents the retries bound", n)
	}
}

func TestUnitTheGCPGrantWaitsForIAMToPropagateTheNewServiceAccount(t *testing.T) {
	m := newModelledClouds(t)
	m.policy, m.accountLag, m.deletedLag = bucketPolicy{Etag: "CAE="}, 2, 2
	r := deployedGrantSteps(t, m, azureFederation())
	if err := r.gcpGrant(t.Context(), "s", "server"); err != nil {
		t.Fatalf("a grant Cloud Storage takes once the service account exists: %v", err)
	}
	if len(m.policy.Bindings) != 1 || !slices.Equal(m.policy.Bindings[0].Members, []string{"serviceAccount:" + grantEmail}) {
		t.Errorf("the policy is %+v", m.policy)
	}

	m.policy, m.accountLag = bucketPolicy{Etag: "CAE="}, 100
	r.grants.retries = 3
	err := r.gcpGrant(t.Context(), "s", "server")
	if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "does not exist") || m.accountLag != 97 {
		t.Errorf("a service account that never propagates: %v, after %d writes; want Google's answer after 3", err, 100-m.accountLag)
	}

	// Another account that does not exist is a fault no wait repairs.
	m.accountLag = 100
	r.integrations["gcp:s"] = "other@integrations.iam.gserviceaccount.com"
	if err := r.gcpGrant(t.Context(), "s", "server"); !errors.Is(err, harness.ErrStep) || m.accountLag != 99 {
		t.Errorf("a refusal naming another service account: %v, after %d writes; want one", err, 100-m.accountLag)
	}
}
