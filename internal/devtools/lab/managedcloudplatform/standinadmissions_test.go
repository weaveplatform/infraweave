package managedcloudplatform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// standInFeature is a credential federation feature with one granted and one
// refused gherkin feature scenario, and one that names no verdict.
const standInFeature = `Feature: f

  @credential-issuing-path:infraweave-issued-oidc-token @worker-pool-cloud:aws @run-deploys-into-cloud:gcp
  Scenario Outline: granted
    Then the relying party "<party>" of "gcp" <verdict> the run "run"

    Examples:
      | party        | verdict  |
      | token-direct | admitted |
      | token-other  | refused  |

  Scenario: no verdict
    Given nothing
`

// The stand-in records a granted admission with the relying party's hash
// and a refused one without, for the combination the tags name, and
// skips a scenario that names no verdict.
func TestUnitTheStandInRecordsEachVerdictOfTheFeature(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f.feature")
	if err := os.WriteFile(file, []byte(standInFeature), 0o600); err != nil {
		t.Fatal(err)
	}
	parties := []deployment.RelyingParty{
		{Cloud: "gcp", Name: "token-direct", Value: deployment.RelyingPartyValue{SHA256: "hash"}},
		{Cloud: "gcp", Name: "token-other", Value: deployment.RelyingPartyValue{SHA256: "other"}},
	}
	got, err := standInAdmissions(file, parties)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].RelyingParty != "token-direct" || got[0].Expect != deployment.ExpectGranted || got[0].ValueSHA256 != "hash" ||
		got[0].WorkerPoolCloud != "aws" || got[0].RunDeploysIntoCloud != "gcp" || got[0].CredentialIssuingPath != "infraweave-issued-oidc-token" ||
		got[1].Expect != deployment.ExpectRefused || got[1].ValueSHA256 != "" || got[0].Run == got[1].Run {
		t.Fatalf("admissions = %+v", got)
	}
	if _, err := standInAdmissions(file, parties[:1]); !errors.Is(err, errStandIn) {
		t.Errorf("a relying party the manifest lacks: %v", err)
	}
	if _, err := standInAdmissions(filepath.Join(t.TempDir(), "none.feature"), parties); !errors.Is(err, errStandIn) {
		t.Errorf("no feature: %v", err)
	}
	if err := os.WriteFile(file, []byte("Feature: f\n  Scenario: s\n    Given x\n      | a |\n      | b | c |\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := standInAdmissions(file, parties); !errors.Is(err, errStandIn) {
		t.Errorf("a feature that does not parse: %v", err)
	}
}
