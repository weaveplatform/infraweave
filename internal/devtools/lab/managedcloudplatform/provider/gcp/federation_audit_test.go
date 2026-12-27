package gcp_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

const federationProject = "iw-lab-test-federation"

// The federation project's Data Access entries whose caller names a run
// asked for are its audit records: a token exchange by its principal
// subject, an object read by its principal email.
func TestUnitGCPPassesTheFederationContract(t *testing.T) {
	refused := false
	c := &cloudRun{answer: func(args []string, _ int) (string, string, int) {
		if args[0] != "logging" || args[1] != "read" {
			return "", "", 2
		}
		if refused {
			return "", "ERROR: (gcloud.logging.read) PERMISSION_DENIED", 1
		}
		entry := func(method, subject, email string) map[string]any {
			return map[string]any{"timestamp": "2026-12-17T09:05:00Z", "protoPayload": map[string]any{
				"methodName": method, "authenticationInfo": map[string]any{"principalSubject": subject, "principalEmail": email},
			}}
		}
		raw, _ := json.Marshal([]any{
			entry("google.identity.sts.v1.SecurityTokenService.ExchangeToken", "principal://iam.googleapis.com/projects/1/subject/run:"+providertest.AuditRun, ""),
			entry("storage.objects.get", "", "iwfed-x-worker@"+federationProject+".iam.gserviceaccount.com"),
			entry("storage.objects.get", "", providertest.OtherAuditRun+"@"+federationProject+".iam.gserviceaccount.com"),
			entry("storage.objects.get", "", providertest.StrayAuditRun+"@"+federationProject+".iam.gserviceaccount.com"),
		})
		return string(raw), "", 0
	}}
	fed := provider.Identifiers{gcp.FederationProjectIDKey: federationProject, gcp.FederationProjectNumberKey: "123456789012"}
	providertest.RunFederation(t, providertest.FederationSubject{
		Provider: coverageAdapter(c), Identifiers: fed, Arrange: func(_ *testing.T, r bool) { refused = r },
	})
	filter := `logName="projects/` + federationProject + `/logs/cloudaudit.googleapis.com%2Fdata_access" AND ` +
		`protoPayload.serviceName=("sts.googleapis.com" OR "iamcredentials.googleapis.com" OR "storage.googleapis.com") AND ` +
		`timestamp>="2026-12-17T09:00:00Z"`
	if args := c.calls[0]; !slices.Equal(args[:3], []string{"logging", "read", filter}) || !slices.Contains(args, federationProject) {
		t.Errorf("gcloud %q", args)
	}
}

func TestUnitGCPAuditRecordsNeedTheFederationProject(t *testing.T) {
	c := &cloudRun{answer: func([]string, int) (string, string, int) { return "[]", "", 0 }}
	_, err := coverageAdapter(c).AuditRecords(t.Context(), ids, providertest.AuditSince, []string{providertest.AuditRun})
	if !errors.Is(err, provider.ErrIdentifiers) || !strings.Contains(err.Error(), gcp.FederationProjectIDKey) || len(c.calls) != 0 {
		t.Errorf("AuditRecords without a federation project = %v after %v", err, c.calls)
	}
}

// A refused call names the same caller as a granted one and proves
// nothing.
func TestUnitGCPARefusedCallIsNoAuditRecord(t *testing.T) {
	c := &cloudRun{answer: func([]string, int) (string, string, int) {
		return `[{"timestamp":"2026-12-17T09:05:00Z","protoPayload":{"methodName":"storage.objects.get","status":{"code":7,"message":"denied"},` +
			`"authenticationInfo":{"principalEmail":"` + providertest.AuditRun + `@p.iam.gserviceaccount.com"}}}]`, "", 0
	}}
	fed := provider.Identifiers{gcp.FederationProjectIDKey: federationProject}
	if got, err := coverageAdapter(c).AuditRecords(t.Context(), fed, providertest.AuditSince, []string{providertest.AuditRun}); err != nil || len(got) != 0 {
		t.Errorf("AuditRecords = %+v, %v; want none", got, err)
	}
}
