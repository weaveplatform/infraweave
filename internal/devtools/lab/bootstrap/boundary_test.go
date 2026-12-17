package bootstrap_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// boundaryIAM is the IAM ARN prefix the boundary test evaluates the
// root's local.iam to: the commercial AWS ARN namespace and an account of no one.
const boundaryIAM = "arn:aws:iam::123456789012"

// allowsAction reports whether the IAM action pattern, which may hold *
// and ?, matches action. IAM compares actions case-insensitively.
func allowsAction(pattern, action string) bool {
	re := "(?i)^" + strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(pattern)) + "$"
	return regexp.MustCompile(re).MatchString(action)
}

// stringsOf is expr evaluated in ctx, which must be a list of strings.
func stringsOf(t *testing.T, ctx *hcl.EvalContext, expr hclsyntax.Expression) []string {
	t.Helper()
	v, diags := expr.Value(ctx)
	if diags.HasErrors() || !v.CanIterateElements() {
		t.Fatalf("%s: not a list of strings this test can evaluate: %v", expr.Range(), diags)
	}
	var out []string
	for it := v.ElementIterator(); it.Next(); {
		_, e := it.Element()
		if e.Type() != cty.String || e.IsNull() {
			t.Fatalf("%s: an element is no string", expr.Range())
		}
		out = append(out, e.AsString())
	}
	return out
}

// Every role a stage creates carries the boundary, the aws server role
// among them, so the boundary admits sts:AssumeRole on the integration
// roles, local.federation_roles, and on nothing else.
func TestUnitTheStageBoundaryAssumesTheIntegrationRolesAlone(t *testing.T) {
	const root = "workers-identity/aws"
	files := parseRoot(t, root)
	path, ok := block(files, "variable", "iam_path")
	if !ok {
		t.Fatalf("%s declares no iam_path", root)
	}
	iamPath, diags := path.Body.Attributes["default"].Expr.Value(nil)
	if diags.HasErrors() || iamPath.Type() != cty.String {
		t.Fatalf("%s: iam_path has no literal default: %v", root, diags)
	}
	vars := map[string]cty.Value{
		"local": cty.ObjectVal(map[string]cty.Value{"iam": cty.StringVal(boundaryIAM)}),
		"var":   cty.ObjectVal(map[string]cty.Value{"iam_path": iamPath}),
	}
	roles, diags := local(t, files, root, "federation_roles").Value(&hcl.EvalContext{Variables: vars})
	if diags.HasErrors() || roles.Type() != cty.String {
		t.Fatalf("%s: local.federation_roles is no string this test can evaluate: %v", root, diags)
	}
	want := roles.AsString()
	if want != boundaryIAM+":role"+iamPath.AsString()+"iw-lab-*-fed-*" {
		t.Fatalf("%s: local.federation_roles is %s, not credential-federation/aws's roles under the stage path", root, want)
	}
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{
		"local": cty.ObjectVal(map[string]cty.Value{"iam": cty.StringVal(boundaryIAM), "federation_roles": roles}),
	}}

	boundary, ok := block(files, "data", "aws_iam_policy_document", "boundary")
	if !ok {
		t.Fatalf("%s has no boundary policy document", root)
	}
	assumes := 0
	for _, s := range boundary.Body.Blocks {
		if s.Type != "statement" {
			if s.Type == "dynamic" {
				t.Errorf("%s: the boundary builds a statement dynamically, which this test cannot read", root)
			}
			continue
		}
		if e, ok := s.Body.Attributes["effect"]; ok {
			if v, d := e.Expr.Value(nil); d.HasErrors() || v.AsString() != "Allow" {
				continue
			}
		}
		if _, ok := s.Body.Attributes["not_actions"]; ok {
			t.Errorf("%s: a boundary statement allows not_actions, which admits sts:AssumeRole", root)
			continue
		}
		actions, ok := s.Body.Attributes["actions"]
		if !ok {
			continue
		}
		allows := false
		for _, a := range stringsOf(t, ctx, actions.Expr) {
			allows = allows || allowsAction(a, "sts:AssumeRole")
		}
		if !allows {
			continue
		}
		assumes++
		if _, ok := s.Body.Attributes["not_resources"]; ok {
			t.Errorf("%s: a boundary statement allows sts:AssumeRole on not_resources", root)
		}
		resources, ok := s.Body.Attributes["resources"]
		if !ok {
			t.Errorf("%s: a boundary statement allows sts:AssumeRole on no named resource", root)
			continue
		}
		for _, r := range stringsOf(t, ctx, resources.Expr) {
			if r != want {
				t.Errorf("%s: the boundary allows sts:AssumeRole on %s, want the credential federation roles %s alone", root, r, want)
			}
		}
	}
	if assumes != 1 {
		t.Errorf("%s: %d boundary statements allow sts:AssumeRole, want the integration roles' one", root, assumes)
	}
}
