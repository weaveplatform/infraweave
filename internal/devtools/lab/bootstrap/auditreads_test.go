package bootstrap_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// A credential federation run looks up its sign-ins in CloudTrail and in
// the federation project's audit logs. A CI identity that may not read
// one leaves every combination audit pending, which fails nothing.
func TestUnitTheCIIdentitiesReadTheAuditLogsOfAFederationRun(t *testing.T) {
	files := parseRoot(t, workersAWS)
	doc, ok := block(files, "data", "aws_iam_policy_document", "federation")
	if !ok {
		t.Fatalf("%s has no federation policy document", workersAWS)
	}
	granted := false
	for _, s := range doc.Body.Blocks {
		a, ok := s.Body.Attributes["actions"]
		if s.Type != "statement" || !ok || !strings.Contains(exprText(files, a.Expr), `"cloudtrail:LookupEvents"`) {
			continue
		}
		granted = true
		if got := exprText(files, a.Expr); got != `["cloudtrail:LookupEvents"]` {
			t.Errorf("the lookup's statement grants %s", got)
		}
		i := slices.IndexFunc(s.Body.Blocks, func(b *hclsyntax.Block) bool { return b.Type == "condition" })
		if i < 0 {
			t.Fatal("the lookup is open to every region")
		}
		values := exprText(files, s.Body.Blocks[i].Body.Attributes["values"].Expr)
		if !strings.Contains(values, "local.region.values") || !strings.Contains(values, `"us-east-1"`) {
			t.Errorf("the lookup reaches %s, want the lab's region and us-east-1", values)
		}
	}
	if !granted {
		t.Error("the AWS CI role may not look up CloudTrail events")
	}

	const workersGCP, landingGCP = "workers-identity/gcp", "landing-zone/gcp"
	files = parseRoot(t, workersGCP)
	roles, ok := block(files, "resource", "google_project_iam_member", "federation")
	if !ok || !strings.Contains(exprText(files, roles.Body.Attributes["for_each"].Expr), `"roles/logging.privateLogViewer"`) {
		t.Error("the Google Cloud CI account may not read the federation project's Data Access logs")
	}
	files = parseRoot(t, landingGCP)
	apis, ok := block(files, "resource", "google_project_service", "federation")
	if !ok || !strings.Contains(exprText(files, apis.Body.Attributes["for_each"].Expr), `"logging.googleapis.com"`) {
		t.Error("the federation project's Cloud Logging API is off")
	}
}
