package bootstrap_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// passes reports whether a statement of the CI role's identities policy
// lets it pass role to service.
func passes(t *testing.T, files []rootFile, ctx *hcl.EvalContext, role, service string) bool {
	t.Helper()
	doc, ok := block(files, "data", "aws_iam_policy_document", "identities")
	if !ok {
		t.Fatalf("%s has no identities policy document", workersAWS)
	}
	for _, s := range doc.Body.Blocks {
		actions, ok := s.Body.Attributes["actions"]
		if s.Type != "statement" || !ok || !slices.ContainsFunc(stringsOf(t, ctx, actions.Expr), func(a string) bool { return allowsAction(a, "iam:PassRole") }) {
			continue
		}
		if !slices.ContainsFunc(stringsOf(t, ctx, s.Body.Attributes["resources"].Expr), func(r string) bool { return iamGlob(r).MatchString(role) }) {
			continue
		}
		allowed := true
		for _, c := range s.Body.Blocks {
			if c.Type == "condition" && exprText(files, c.Body.Attributes["variable"].Expr) == `"iam:PassedToService"` {
				allowed = slices.Contains(stringsOf(t, ctx, c.Body.Attributes["values"].Expr), service)
			}
		}
		if allowed {
			return true
		}
	}
	return false
}

// The EKS Auto Mode cluster deploy/terraform/modules/workers/aws/cluster
// creates takes a cluster role EKS assumes and a node role EC2 assumes:
// the CI role may pass each to its service, and no other stage role to
// EC2.
func TestUnitTheAWSWorkersRolePassesTheClusterRoleToEKSAndTheNodeRoleToEC2(t *testing.T) {
	files := parseRoot(t, workersAWS)
	iamPath := defaultOf(t, files, workersAWS, "iam_path").AsString()
	prefix := defaultOf(t, files, workersAWS, "name_prefix").AsString()
	vars := map[string]cty.Value{"iam_path": cty.StringVal(iamPath), "name_prefix": cty.StringVal(prefix)}
	stageRoles := evaluate(t, files, workersAWS, "stage_roles", vars, map[string]cty.Value{"iam": cty.StringVal(launcherIAM)})
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{
		"var":   cty.ObjectVal(vars),
		"local": cty.ObjectVal(map[string]cty.Value{"iam": cty.StringVal(launcherIAM), "stage_roles": stageRoles}),
	}}
	role := func(suffix string) string { return launcherIAM + ":role" + iamPath + prefix + "0123456789" + suffix }
	for _, tc := range []struct {
		role, service string
		want          bool
	}{
		{role("-cluster"), "eks.amazonaws.com", true},
		{role("-node"), "ec2.amazonaws.com", true},
		{role("-cluster"), "ec2.amazonaws.com", false},
		{role("-controller"), "ec2.amazonaws.com", false},
	} {
		if got := passes(t, files, ctx, tc.role, tc.service); got != tc.want {
			name := tc.role[strings.LastIndex(tc.role, "/")+1:]
			t.Errorf("the CI role may pass %s to %s: %t, want %t", name, tc.service, got, tc.want)
		}
	}
}
