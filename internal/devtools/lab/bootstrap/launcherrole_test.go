package bootstrap_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

const (
	workersAWS        = "workers-identity/aws"
	federationAWS     = "credential-federation/aws"
	launcherIAM       = "arn:aws:iam::000000000000"
	launcherOwner     = "iw-lab-0123456789abcdef"
	federationProject = "123456789012"
)

// iamGlob is the IAM pattern p as a regular expression: * matches any
// run of characters, ? one, and nothing else is special.
func iamGlob(p string) *regexp.Regexp {
	q := regexp.QuoteMeta(p)
	q = strings.ReplaceAll(q, `\*`, ".*")
	q = strings.ReplaceAll(q, `\?`, ".")
	return regexp.MustCompile("^" + q + "$")
}

// evaluate is the value of the local name of files with the variables
// vars and the locals locals, which must evaluate without error.
func evaluate(t *testing.T, files []rootFile, root, name string, vars, locals map[string]cty.Value) cty.Value {
	t.Helper()
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(vars), "local": cty.ObjectVal(locals)}}
	v, diags := local(t, files, root, name).Value(ctx)
	if diags.HasErrors() {
		t.Fatalf("%s: local.%s: %v", root, name, diags)
	}
	return v
}

// defaultOf is the default of the variable name of files.
func defaultOf(t *testing.T, files []rootFile, root, name string) cty.Value {
	t.Helper()
	v, ok := block(files, "variable", name)
	if !ok {
		t.Fatalf("%s declares no variable %s", root, name)
	}
	a, ok := v.Body.Attributes["default"]
	if !ok {
		t.Fatalf("%s: variable %s has no default", root, name)
	}
	value, diags := a.Expr.Value(nil)
	if diags.HasErrors() {
		t.Fatalf("%s: variable %s: %v", root, name, diags)
	}
	return value
}

// launcherStatement is the statement sid of the launcher role's policy.
func launcherStatement(t *testing.T, files []rootFile, sid string) *hclsyntax.Block {
	t.Helper()
	doc, ok := block(files, "data", "aws_iam_policy_document", "launcher")
	if !ok {
		t.Fatalf("%s has no launcher policy document", workersAWS)
	}
	for _, s := range doc.Body.Blocks {
		if s.Type == "statement" && exprText(files, s.Body.Attributes["sid"].Expr) == `"`+sid+`"` {
			return s
		}
	}
	t.Fatalf("the launcher policy has no statement %s", sid)
	return nil
}

// Without launcher_assumable_roles, the launcher role may assume exactly
// the credential federation roles: the pattern matches the name and path
// credential-federation/aws gives a relying party's role when
// workers-identity/aws's CI role applies it, and no role of another owner
// pattern or path.
func TestUnitTheAWSLauncherAssumesTheCredentialFederationRolesByDefault(t *testing.T) {
	files := parseRoot(t, workersAWS)
	if got := exprText(files, local(t, files, workersAWS, "launcher_assumable")); got != "coalescelist(var.launcher_assumable_roles, [local.federation_roles])" {
		t.Fatalf("the launcher's assumable roles are %s, want launcher_assumable_roles or the federation roles", got)
	}
	if d := defaultOf(t, files, workersAWS, "launcher_assumable_roles"); d.LengthInt() != 0 {
		t.Errorf("launcher_assumable_roles defaults to %d roles, want none", d.LengthInt())
	}
	if got := exprText(files, launcherStatement(t, files, "AssumeWorkerIntegrationRoles").Body.Attributes["resources"].Expr); got != "local.launcher_assumable" {
		t.Errorf("the launcher assumes %s, want local.launcher_assumable", got)
	}

	iamPath := defaultOf(t, files, workersAWS, "iam_path")
	pattern := evaluate(t, files, workersAWS, "federation_roles",
		map[string]cty.Value{"iam_path": iamPath}, map[string]cty.Value{"iam": cty.StringVal(launcherIAM)}).AsString()

	// The relying parties' roles are <owner>-fed-<key> under the path
	// workers-identity/aws's stage_scope names.
	scope, ok := block(files, "output", "stage_scope")
	if !ok || !strings.Contains(exprText(files, scope.Body.Attributes["value"].Expr), "iam_path             = var.iam_path") {
		t.Fatalf("%s's stage_scope does not name iam_path", workersAWS)
	}
	party := parseRoot(t, federationAWS)
	role, ok := block(party, "resource", "aws_iam_role", "party")
	if !ok {
		t.Fatalf("%s has no relying-party role", federationAWS)
	}
	if got := exprText(party, role.Body.Attributes["name"].Expr); got != `"${local.owner}-fed-${each.key}"` {
		t.Fatalf("%s names its roles %s", federationAWS, got)
	}
	if got := exprText(party, local(t, party, federationAWS, "role_path")); got != `var.role_scope == null ? "/" : var.role_scope.iam_path` {
		t.Fatalf("%s puts its roles under %s", federationAWS, got)
	}

	glob := iamGlob(pattern)
	for arn, want := range map[string]bool{
		launcherIAM + ":role" + iamPath.AsString() + launcherOwner + "-fed-token":      true,
		launcherIAM + ":role" + iamPath.AsString() + launcherOwner + "-fed-worker-gcp": true,
		launcherIAM + ":role/" + launcherOwner + "-fed-token":                          false,
		launcherIAM + ":role" + iamPath.AsString() + "iw-workers-server":               false,
		launcherIAM + ":role" + iamPath.AsString() + "iwlab-integration":               false,
	} {
		if got := glob.MatchString(arn); got != want {
			t.Errorf("the default %s matches %s = %t, want %t", pattern, arn, got, want)
		}
	}
}

// The launcher role asks AWS for web identity tokens for Entra's token
// exchange and, given the federation project's number, for the worker-aws
// providers of that project's relying-party pools alone: the audience the
// product's worker exchange requests on EKS, never another pool cloud's
// provider or another project's.
func TestUnitTheAWSLauncherAsksGoogleOnlyForTheWorkerAWSProviders(t *testing.T) {
	files := parseRoot(t, workersAWS)
	tokens := launcherStatement(t, files, "GetWebIdentityTokensForNamedAudiences")
	var forAll, null string
	for _, c := range tokens.Body.Blocks {
		switch exprText(files, c.Body.Attributes["test"].Expr) {
		case `"ForAllValues:StringLike"`:
			forAll = exprText(files, c.Body.Attributes["values"].Expr)
		case `"Null"`:
			null = exprText(files, c.Body.Attributes["values"].Expr)
		}
	}
	if forAll != `compact(["api://AzureADTokenExchange", local.launcher_gcp_audience])` || null != `["false"]` {
		t.Fatalf("the launcher's token audiences are %q with Null %q", forAll, null)
	}
	if v := defaultOf(t, files, workersAWS, "federation_project_number"); !v.IsNull() {
		t.Errorf("federation_project_number defaults to %#v, want null", v)
	}
	none := evaluate(t, files, workersAWS, "launcher_gcp_audience",
		map[string]cty.Value{"federation_project_number": cty.NullVal(cty.String)}, nil)
	if !none.IsNull() {
		t.Errorf("without federation_project_number the launcher's Google audience is %#v, want none", none)
	}

	audience := evaluate(t, files, workersAWS, "launcher_gcp_audience",
		map[string]cty.Value{"federation_project_number": cty.StringVal(federationProject)}, nil).AsString()
	glob := iamGlob(audience)
	target := provider.Target{Cloud: provider.CloudGCP, Identifiers: provider.Identifiers{provider.GCPFederationProjectNumberKey: federationProject}}
	other := provider.Target{Cloud: provider.CloudGCP, Identifiers: provider.Identifiers{provider.GCPFederationProjectNumberKey: "210987654321"}}
	identity := &deployment.WorkerIdentity{Provider: "AWS_IAM_ROLE", Issuer: "https://issuer.example", Subject: "launcher"}
	for _, c := range []struct {
		pool   string
		target provider.Target
		want   bool
	}{
		{provider.CloudAWS, target, true},
		{provider.CloudGCP, target, false},
		{provider.CloudAWS, other, false},
	} {
		p, err := provider.WorkerPrincipalOf(deployment.WorkerHosting{Provider: c.pool, Owner: launcherOwner, Identity: identity}, c.target)
		if err != nil {
			t.Fatal(err)
		}
		if got := glob.MatchString(p.Audience); got != c.want {
			t.Errorf("the launcher's Google audience %s admits %s = %t, want %t", audience, p.Audience, got, c.want)
		}
	}
}

// The launcher role's policy is workers-identity/aws's alone, so the role
// carries no stage boundary and sits outside the stage path, and the CI
// role, which writes stage roles, may only pass it to EKS Pod Identity and
// read it.
func TestUnitTheAWSLauncherRoleIsMaintainerOwned(t *testing.T) {
	files := parseRoot(t, workersAWS)
	role, ok := block(files, "resource", "aws_iam_role", "launcher")
	if !ok {
		t.Fatalf("%s has no launcher role", workersAWS)
	}
	if _, ok := role.Body.Attributes["permissions_boundary"]; ok {
		t.Error("the launcher role carries a permissions boundary, so CI's stage grants could write its policy")
	}
	path, diags := role.Body.Attributes["path"].Expr.Value(nil)
	if iamPath := defaultOf(t, files, workersAWS, "iam_path"); diags.HasErrors() || strings.HasPrefix(path.AsString(), iamPath.AsString()) {
		t.Errorf("the launcher role's path %#v is under the stage path %s", path, iamPath.AsString())
	}

	ci, ok := block(files, "data", "aws_iam_policy_document", "launcher_ci")
	if !ok {
		t.Fatalf("%s grants the CI role nothing on the launcher role", workersAWS)
	}
	actions := make([]string, 0, len(ci.Body.Blocks))
	for _, s := range ci.Body.Blocks {
		if exprText(files, s.Body.Attributes["resources"].Expr) != "[aws_iam_role.launcher.arn]" {
			t.Errorf("a CI launcher statement names %s", exprText(files, s.Body.Attributes["resources"].Expr))
		}
		actions = append(actions, exprText(files, s.Body.Attributes["actions"].Expr))
		for _, c := range s.Body.Blocks {
			if got := exprText(files, c.Body.Attributes["values"].Expr); got != `["pods.eks.amazonaws.com"]` {
				t.Errorf("the CI role may pass the launcher role to %s, want EKS Pod Identity alone", got)
			}
		}
	}
	if strings.Join(actions, " ") != `["iam:PassRole"] ["iam:GetRole"]` {
		t.Errorf("the CI role may %v on the launcher role, want iam:PassRole and iam:GetRole alone", actions)
	}
}
