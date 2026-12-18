package cloud

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/gcpfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// grantSteps are relying-party steps on target holding an azure and a
// gcp relying party of each grant, whose values the fakes hold.
func grantSteps(t *testing.T, target harness.Target) *relyingPartySteps {
	t.Helper()
	w := harness.StepWorld(t, target, &deployment.Manifest{})
	w.IDs["entra.url"], w.IDs["gcp.url"] = "http://entra.test", "http://gcp.test"
	r := &relyingPartySteps{
		w: w, fed: &federationSteps{w: w, entra: entrafake.New(), gcp: gcpfake.New(gcpfake.Options{})},
		grantees: map[string]string{}, integrations: map[string]string{"deploy": "app-id", "gcp:s": "sa@p.iam.gserviceaccount.com"},
	}
	r.parties = map[string][]deployment.RelyingParty{}
	for _, p := range []deployment.RelyingParty{
		{Cloud: "azure", Name: "server", Grant: deployment.GrantGrantedAtRunTime, Value: deployment.RelyingPartyValue{Locator: "http://entra.test/blob/server/value"}},
		{Cloud: "azure", Name: "server-ungranted", Grant: deployment.GrantNever, Value: deployment.RelyingPartyValue{Locator: "http://entra.test/blob/server-ungranted/value"}},
		{Cloud: "gcp", Name: "server", Grant: deployment.GrantGrantedAtRunTime, Value: deployment.RelyingPartyValue{Locator: "http://gcp.test/storage/v1/b/server/o/value?alt=media"}},
		{Cloud: "gcp", Name: "worker-aws", Grant: deployment.GrantDirect, Value: deployment.RelyingPartyValue{Locator: "http://gcp.test/storage/v1/b/worker-aws/o/value?alt=media"}},
	} {
		r.parties[p.Cloud] = append(r.parties[p.Cloud], p)
	}
	r.fed.entra.AddBlob("server", "value", []byte("v"))
	r.fed.entra.AddBlob("server-ungranted", "value", []byte("v"))
	r.fed.gcp.AddObject("server", "value", []byte("v"))
	r.fed.gcp.AddObject("worker-aws", "value", []byte("v"))
	return r
}

func TestUnitAGrantStepRefusesARelyingPartyThatIsNotGrantedAtRunTime(t *testing.T) {
	r := grantSteps(t, harness.Process)
	if err := r.azureGrant("deploy", "server-ungranted"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "granted never") {
		t.Errorf("the Azure grant of a relying party never granted: %v", err)
	}
	if err := r.gcpGrant("s", "worker-aws"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "granted direct") {
		t.Errorf("the Google Cloud grant of a relying party granted directly: %v", err)
	}
	if len(r.grantees) != 0 {
		t.Fatalf("a refused grant granted %v", r.grantees)
	}
	if err := r.azureGrant("deploy", "server"); err != nil {
		t.Fatal(err)
	}
	if err := r.gcpGrant("s", "server"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"azure/server": "app-id", "gcp/server": "sa@p.iam.gserviceaccount.com"}
	if len(r.grantees) != len(want) || r.grantees["azure/server"] != want["azure/server"] || r.grantees["gcp/server"] != want["gcp/server"] {
		t.Errorf("the two grants granted %v, want %v", r.grantees, want)
	}
	if err := r.azureGrant("other", "server"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("the grant to an integration the steps never made: %v", err)
	}
}

func TestUnitAGrantStepOnADeployedTargetFailsNamingTheRelyingParty(t *testing.T) {
	r := grantSteps(t, &harness.Deployed{})
	for name, grant := range map[string]func(string, string) error{"azure": r.azureGrant, "gcp": r.gcpGrant} {
		key := map[string]string{"azure": "deploy", "gcp": "s"}[name]
		err := grant(key, "server")
		if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "relying party server of "+name) ||
			!strings.Contains(err.Error(), grantNotBuiltOnClouds) {
			t.Errorf("the %s grant on a deployed target: %v", name, err)
		}
	}
	if len(r.grantees) != 0 {
		t.Errorf("a deployed target's grant step granted %v", r.grantees)
	}
}

func TestUnitAFixtureRelyingPartyWithNoStackIsRefused(t *testing.T) {
	r := grantSteps(t, harness.Process)
	_, err := r.hold(relyingPartyFixture{RelyingParty: deployment.RelyingParty{Cloud: "aws", Name: "worker-untrusted"}})
	if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "worker-untrusted names no stack") {
		t.Errorf("hold of a relying party with no stack: %v", err)
	}
}
