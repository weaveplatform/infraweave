package cloud

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/cloudauth"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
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
	if err := r.azureGrant(t.Context(), "deploy", "server-ungranted"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "granted never") {
		t.Errorf("the Azure grant of a relying party never granted: %v", err)
	}
	if err := r.gcpGrant(t.Context(), "s", "worker-aws"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "granted direct") {
		t.Errorf("the Google Cloud grant of a relying party granted directly: %v", err)
	}
	if len(r.grantees) != 0 {
		t.Fatalf("a refused grant granted %v", r.grantees)
	}
	if err := r.azureGrant(t.Context(), "deploy", "server"); err != nil {
		t.Fatal(err)
	}
	if err := r.gcpGrant(t.Context(), "s", "server"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"azure/server": "app-id", "gcp/server": "sa@p.iam.gserviceaccount.com"}
	if len(r.grantees) != len(want) || r.grantees["azure/server"] != want["azure/server"] || r.grantees["gcp/server"] != want["gcp/server"] {
		t.Errorf("the two grants granted %v, want %v", r.grantees, want)
	}
	if err := r.azureGrant(t.Context(), "other", "server"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("the grant to an integration the steps never made: %v", err)
	}
}

func TestUnitAFixtureRelyingPartyWithNoStackIsRefused(t *testing.T) {
	r := grantSteps(t, harness.Process)
	_, err := r.hold(relyingPartyFixture{RelyingParty: deployment.RelyingParty{Cloud: "aws", Name: "worker-untrusted"}})
	if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "worker-untrusted names no stack") {
		t.Errorf("hold of a relying party with no stack: %v", err)
	}
}

// note is a run transition's note.
func note(text string) *string { return &text }

// A launcher whose host identity cannot assume the launcher's own AWS
// role fails every run's preparation with a note that names the run's
// integration, though the relying party's role was never asked. That is
// no refusal by the relying party, so it proves nothing about its trust.
func TestUnitARefusalOfTheLaunchersOwnRoleIsNoRefusalByTheRelyingParty(t *testing.T) {
	const label = "fed-aws-worker-untrusted"
	role := "arn:aws:iam::000000000000:role/" + label
	refused := &cloudauth.Failed{Integration: label, Role: role, Code: "AccessDenied", Reason: "AccessDenied: " + cloudauth.TrustDetail + "."}
	host := &cloudauth.HostRefused{Holder: cloudauth.AzureHolder, Role: "arn:aws:iam::000000000000:role/launcher", Code: "InvalidIdentityToken"}
	hosted := &cloudauth.Failed{Integration: label, Role: role, Code: host.Code, Reason: host.Error() + "."}
	preparing := transition{State: "PREPARING"}
	for name, c := range map[string]struct {
		history []transition
		want    string
	}{
		"the relying party's role refuses": {[]transition{preparing, {State: preparationStateFailed, Note: note(refused.Error())}}, ""},
		"the launcher's own role refuses":  {[]transition{preparing, {State: preparationStateFailed, Note: note(hosted.Error())}}, "the launcher's own role"},
		"another integration is named":     {[]transition{preparing, {State: preparationStateFailed, Note: note("AWS integration other could not assume role r: AccessDenied.")}}, "did not fail in preparation naming"},
		"no note":                          {[]transition{preparing, {State: preparationStateFailed}}, "did not fail in preparation naming"},
		"the run failed while it planned":  {[]transition{{State: "PLANNING"}, {State: preparationStateFailed, Note: note(refused.Error())}}, "did not fail in preparation naming"},
		"one transition":                   {[]transition{{State: preparationStateFailed, Note: note(refused.Error())}}, "no run's history"},
	} {
		err := refusedByIntegration(c.history, label)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (!errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v; want a step failure saying %q", name, err, c.want)
		}
	}
}
