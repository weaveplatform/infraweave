package cloud

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// integrationSteps are deployedGrantSteps over a server that creates
// stacks, contexts and the Azure integration of integrationApp, holding
// two relying parties no step grants: one of each path an Azure
// integration signs in on.
func integrationSteps(t *testing.T, m *modelledClouds, f *deployment.FederationAzure) *relyingPartySteps {
	t.Helper()
	r := deployedGrantSteps(t, m, f)
	api := chi.NewRouter()
	created := func(w http.ResponseWriter, _ *http.Request) {
		writeAnswer(w, http.StatusCreated, map[string]string{"id": "created", "applicationId": integrationApp})
	}
	api.Post("/api/v1/stacks", created)
	api.Post("/api/v1/contexts", created)
	api.Post("/api/v1/azure-integrations", created)
	api.Put("/api/v1/stacks/{stack}/azure-integrations/{id}", func(w http.ResponseWriter, _ *http.Request) {
		writeAnswer(w, http.StatusOK, map[string]string{})
	})
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	r.w.Servers = append(r.w.Servers, &harness.Server{URL: srv.URL})
	r.w.Tokens[relyingPartyToken], r.w.IDs["infra.source"] = "token", `"repository":"infra"`
	r.pools, r.stacks = map[string]string{"p": "aws"}, map[string]string{}
	for i, name := range []string{"server-ungranted", "worker-ungranted"} {
		r.parties["azure"] = append(r.parties["azure"], deployment.RelyingParty{
			Cloud: "azure", Name: name, Grant: deployment.GrantNever, Expect: deployment.ExpectRefused,
			CredentialIssuingPath: deployment.CredentialIssuingPaths[i+1], Stack: strings.ReplaceAll(t.TempDir(), string(filepath.Separator), "-") + name,
		})
	}
	return r
}

// A customer consents to an integration's application before a run can
// sign in as it, whatever it is then granted, so an application no step
// grants still has its service principal: Entra ID refuses the sign-in of
// one without, before Azure Storage is asked anything.
func TestUnitADeployedAzureIntegrationIsConsentedToWhetherOrNotItIsGranted(t *testing.T) {
	for name, how := range map[string]string{"server-ungranted": "server holds the secret of", "worker-ungranted": "worker signs in as"} {
		m := newModelledClouds(t)
		r := integrationSteps(t, m, azureFederation())
		r.grants.settle = 20 * time.Millisecond
		started := time.Now()
		if err := r.azureIntegration(t.Context(), "s", "p", "deploy", how, name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if how == "worker signs in as" && time.Since(started) < r.grants.settle {
			t.Errorf("%s: the step ended before a federated credential had time to propagate", name)
		}
		calls := m.recorded()
		if len(calls) != 1 || calls[0].Method != http.MethodPost || calls[0].Path != "/v1.0/servicePrincipals" {
			t.Fatalf("%s: the step sent %+v, want the consent alone", name, calls)
		}
		var consent map[string]string
		if err := json.Unmarshal(calls[0].Body, &consent); err != nil || consent["appId"] != integrationApp {
			t.Errorf("%s: the consent was %s", name, calls[0].Body)
		}
	}

	m := newModelledClouds(t)
	r := integrationSteps(t, m, &deployment.FederationAzure{TenantID: grantTenant, SubscriptionID: grantSubscription, OperatorClientID: grantOperator})
	if err := r.azureIntegration(t.Context(), "s", "p", "deploy", "worker signs in as", "worker-ungranted"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("a manifest without a grant principal: %v", err)
	}
}

// The grant assigns the role to the service principal the integration's
// step created, without asking Graph, whose replicas may not know it yet.
func TestUnitTheAzureGrantAssignsToTheServicePrincipalTheConsentCreated(t *testing.T) {
	m := newModelledClouds(t)
	r := integrationSteps(t, m, azureFederation())
	r.grants.settle = time.Millisecond
	r.parties["azure"][0].Stack, r.parties["azure"][0].CredentialIssuingPath = t.Name(), deployment.CredentialIssuingPaths[1]
	if err := r.azureIntegration(t.Context(), "s", "p", "deploy", "server holds the secret of", "server"); err != nil {
		t.Fatal(err)
	}
	if err := r.azureGrant(t.Context(), "deploy", "server"); err != nil {
		t.Fatal(err)
	}
	calls := m.recorded()
	methods := make([]string, 0, len(calls))
	for _, c := range calls {
		methods = append(methods, c.Method)
	}
	if want := []string{http.MethodPost, http.MethodPut}; !slices.Equal(methods, want) {
		t.Errorf("the steps sent %v, want one consent and one role assignment", methods)
	}
}

// A refused sign-in is no proof that a relying party no step grants
// refuses the read: the run must have signed in first.
func TestUnitAnUngrantedRelyingPartysRefusalFollowsASignIn(t *testing.T) {
	never := deployment.RelyingParty{Name: "worker-ungranted", Cloud: "azure", Grant: deployment.GrantNever, Principal: map[string]string{"client_id": integrationApp}}
	if _, err := logVerdict(never, deployment.ExpectRefused, "federation: refused AADSTS7000229\n"); !errors.Is(err, harness.ErrStep) ||
		!strings.Contains(err.Error(), "AADSTS7000229") {
		t.Errorf("a refused sign-in: %v", err)
	}
	if _, err := logVerdict(never, deployment.ExpectRefused, "federation: admitted "+integrationApp+"\nfederation: refused AuthorizationPermissionMismatch\n"); err != nil {
		t.Errorf("a refused read: %v", err)
	}
	untrusted := deployment.RelyingParty{Name: "token-other-stack", Cloud: "azure", Grant: deployment.GrantDirect}
	if _, err := logVerdict(untrusted, deployment.ExpectRefused, "federation: refused AADSTS700213\n"); err != nil {
		t.Errorf("a token the relying party does not trust: %v", err)
	}
}
