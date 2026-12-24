package evidence_test

import (
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// Terraform cuts a long resource ID short, which leaves most of a
// subscription or an account in a log that never holds it whole.
func TestUnitATruncatedIdentifierIsRedacted(t *testing.T) {
	r := redactor()
	for text, want := range map[string]string{
		"[id=/subscriptions/22222222-2222-2222-2222-...]": "[id=/subscriptions/[subscription_id]...]",
		"[id=/subscriptions/22222222-2222-2222-2222-22…]": "[id=/subscriptions/[subscription_id]…]",
		"[id=/subscriptions/2222...]":                     "[id=/subscriptions/[subscription_id]...]",
		"rg-22222222-2222 left":                           "rg-[subscription_id] left",
		"arn:aws:iam::12345...":                           "arn:aws:iam::[account_id]...",
		"arn:aws:iam::12345678901":                        "arn:aws:iam::[account_id]",
		"projects/iw-lab-pr...":                           "projects/[project_id]...",
		"tenant 11111111-1111-1111-1111-111111111111":     "tenant [tenant_id]",
		"port 1234 of iw-lab-other":                       "port 1234 of iw-lab-other",
	} {
		if got := r.Redact(text); got != want {
			t.Errorf("Redact(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestUnitIdentifiersInReadsEveryPlaceAConfigurationNamesAnAccount(t *testing.T) {
	got := evidence.IdentifiersIn(`arn:aws:iam::123456789012:role/ci
{
  "tenant_id": "11111111-1111-1111-1111-111111111111",
  "region": "eu-west-1", "integration_project_id": "iw-lab-integration", "launcher_client_id": "33333333-3333-3333-3333-333333333333",
  "scope": "/subscriptions/22222222-2222-2222-2222-222222222222/resourceGroups/rg"
}
44444444-4444-4444-4444-444444444444
projects/987654321/locations/global/workloadIdentityPools/ci/providers/github
projects/iw-lab-keys/locations/global/keyRings/ci
ci@iw-lab-project.iam.gserviceaccount.com
ci-2@iw-lab-project.iam.gserviceaccount.com
210987654321
eu-west-1`)
	want := []evidence.Identifier{
		{Key: "tenant_id", Value: "11111111-1111-1111-1111-111111111111"},
		{Key: "project_id", Value: "iw-lab-integration"},
		{Key: "account_id", Value: "123456789012"},
		{Key: "subscription_id", Value: "22222222-2222-2222-2222-222222222222"},
		{Key: "tenant_or_subscription_id", Value: "44444444-4444-4444-4444-444444444444"},
		{Key: "account_id", Value: "210987654321"},
		{Key: "project_number", Value: "987654321"},
		{Key: "project_id", Value: "iw-lab-keys"},
		{Key: "project_id", Value: "iw-lab-project"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("IdentifiersIn = %+v, want %+v", got, want)
	}
}

func TestUnitAnIdentifierUnderALongerKeyIsRedacted(t *testing.T) {
	r := &evidence.Redactor{}
	r.Identifiers(map[string]string{"project_id": "iw-lab-project", "integration_project_id": "iw-lab-integration", "lab_zone_id": "Z123"})
	if got := r.Redact("iw-lab-project iw-lab-integration Z123"); got != "[project_id] [integration_project_id] Z123" {
		t.Errorf("Redact = %q", got)
	}
}
