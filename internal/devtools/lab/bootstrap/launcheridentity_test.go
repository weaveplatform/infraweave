package bootstrap_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The maintainer pastes launcher_inputs into the inputs secret unchanged,
// so it holds exactly the inputs file's launcherIdentity and the fields
// the inputs format takes for the cloud.
func TestUnitEachWorkersIdentityRootOutputsTheLauncherInputs(t *testing.T) {
	for _, cloud := range serverClouds {
		root := "workers-identity/" + cloud
		out, ok := block(parseRoot(t, root), "output", "launcher_inputs")
		if !ok {
			t.Errorf("%s has no launcher_inputs output", root)
			continue
		}
		object, ok := out.Body.Attributes["value"].Expr.(*hclsyntax.ObjectConsExpr)
		if !ok {
			t.Errorf("%s: launcher_inputs is not an object", root)
			continue
		}
		keys := objectKeys(t, object)
		inner, ok := keys["launcherIdentity"].(*hclsyntax.ObjectConsExpr)
		if len(keys) != 1 || !ok {
			t.Errorf("%s: launcher_inputs holds %v, want launcherIdentity alone", root, slices.Sorted(maps.Keys(keys)))
			continue
		}
		if got, want := leaves(t, inner, ""), inputs.LauncherIdentityFields(cloud); len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s: launcher_inputs.launcherIdentity holds %v, want %v", root, got, want)
		}
	}
}

// launcherClouds are inputs that complete every worker pool cloud's
// launcher variable.
var launcherClouds = inputs.Clouds{
	"aws": {
		LauncherIdentity: inputs.LauncherIdentity{RoleARN: "r", HostRoleARNs: inputs.ByHost{Azure: "a", GCP: "g"}},
		ServerTrust:      inputs.ServerTrust{WebIdentityIssuer: "i"},
	},
	"azure": {
		LauncherIdentity: inputs.LauncherIdentity{ID: "i", ClientID: "c", PrincipalID: "p"},
		ServerTrust:      inputs.ServerTrust{OperatorApplicationClientID: "o"},
	},
	"gcp": {LauncherIdentity: inputs.LauncherIdentity{ServiceAccount: "s", UniqueID: "u"}},
}

// launcherProviders are the WorkerPool identity provider each worker pool
// cloud's pools declare.
var launcherProviders = map[string]string{"aws": "AWS_IAM_ROLE", "azure": "KUBERNETES_SERVICE_ACCOUNT", "gcp": "GCP_SERVICE_ACCOUNT"}

// controllerServiceAccount is the controller's service account as the
// worker module's hosting output names it.
const controllerServiceAccount = `trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")`

// exprText is expr as file writes it.
func exprText(files []rootFile, expr hclsyntax.Expression) string {
	r := expr.Range()
	for _, f := range files {
		if strings.HasSuffix(r.Filename, "/"+f.name) {
			return string(f.raw[r.Start.Byte:r.End.Byte])
		}
	}
	return ""
}

func TestUnitEachDeploymentRootDeclaresItsLaunchersIdentity(t *testing.T) {
	for _, cloud := range serverClouds {
		root := "workers/" + cloud + "/deployment"
		files := parseRoot(t, root)

		// The launcher variable takes exactly what the coordinator
		// composes from the inputs, and defaults to none.
		v, ok := block(files, "variable", "launcher")
		if !ok {
			t.Errorf("%s declares no launcher variable", root)
			continue
		}
		ty, diags := typeexpr.TypeConstraint(v.Body.Attributes["type"].Expr)
		if diags.HasErrors() || !ty.IsObjectType() {
			t.Errorf("%s: the launcher variable's type is no object: %v", root, diags)
			continue
		}
		composed, err := launcherClouds.Launcher(cloud)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := slices.Sorted(maps.Keys(ty.AttributeTypes())), slices.Sorted(maps.Keys(composed)); !slices.Equal(got, want) {
			t.Errorf("%s: the launcher variable takes %v, the coordinator passes %v", root, got, want)
		}
		if d, ok := v.Body.Attributes["default"]; !ok || exprText(files, d.Expr) != "null" {
			t.Errorf("%s: the launcher variable does not default to null", root)
		}

		// The module renders the identity the root declares, and every
		// pool declares the cloud's provider.
		m, ok := block(files, "module", "workers")
		if !ok || exprText(files, m.Body.Attributes["launcher_identity"].Expr) != "local.launcher_identity" {
			t.Errorf("%s does not pass local.launcher_identity to the worker module", root)
		}
		identity := exprText(files, local(t, files, root, "launcher_identity"))
		if !strings.Contains(identity, `provider = "`+launcherProviders[cloud]+`"`) {
			t.Errorf("%s's pools do not declare %s", root, launcherProviders[cloud])
		}

		// The output the coordinator journals has exactly its four keys.
		out, ok := block(files, "output", "launcher_identity")
		if !ok {
			t.Errorf("%s has no launcher_identity output", root)
			continue
		}
		cond, ok := out.Body.Attributes["value"].Expr.(*hclsyntax.ConditionalExpr)
		object, isObject := cond.FalseResult.(*hclsyntax.ObjectConsExpr)
		if !ok || !isObject || exprText(files, cond.TrueResult) != "null" {
			t.Errorf("%s: launcher_identity is not null or an object", root)
			continue
		}
		if got := slices.Sorted(maps.Keys(objectKeys(t, object))); !slices.Equal(got, []string{"aws_principal_arn", "issuer", "provider", "subject"}) {
			t.Errorf("%s: launcher_identity holds %v", root, got)
		}

		launcherBinding(t, cloud, root, files, identity)
	}
}

// launcherBinding checks how the deployment root of cloud binds the
// controller's service account to the launchers' identity.
func launcherBinding(t *testing.T, cloud, root string, files []rootFile, identity string) {
	t.Helper()
	module, err := repofiles.Read(t, "deploy/terraform/modules/workers/"+cloud+"/outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(module), "controller_service_account = "+controllerServiceAccount) {
		t.Fatalf("the %s worker module names its controller's service account otherwise", cloud)
	}
	switch cloud {
	case "aws":
		a, ok := block(files, "resource", "aws_eks_pod_identity_association", "launcher")
		if !ok || exprText(files, a.Body.Attributes["role_arn"].Expr) != "var.launcher.role_arn" ||
			exprText(files, a.Body.Attributes["service_account"].Expr) != "local.controller_service_account" ||
			exprText(files, a.Body.Attributes["namespace"].Expr) != "var.namespace.name" {
			t.Errorf("%s binds no Pod Identity association of the controller's service account to the launcher role", root)
		}
		// The chart values name the role through the association, so the
		// association exists before the controller's Pods.
		if !strings.Contains(identity, "aws_eks_pod_identity_association.launcher[0].role_arn") {
			t.Errorf("%s's pools do not name the role through the association", root)
		}
	case "azure":
		c, ok := block(files, "resource", "azurerm_federated_identity_credential", "launcher")
		if !ok || exprText(files, c.Body.Attributes["name"].Expr) != "var.ownership.owner" ||
			exprText(files, c.Body.Attributes["user_assigned_identity_id"].Expr) != "var.launcher.identity_id" ||
			exprText(files, c.Body.Attributes["subject"].Expr) != "local.controller_subject" ||
			exprText(files, local(t, files, root, "controller_subject")) != `"system:serviceaccount:${var.namespace.name}:${local.controller_service_account}"` ||
			!strings.HasSuffix(exprText(files, c.Body.Attributes["issuer"].Expr), ".oidc_issuer_url") {
			t.Errorf("%s makes no federated credential named for the owner for the controller's service account", root)
		}
		for _, want := range []string{
			`"azure.workload.identity/client-id"                        = var.launcher.client_id`,
			`"azure.workload.identity/service-account-token-expiration" = "28800"`, `"azure.workload.identity/use" = "true"`,
			// The pools' identity and the credential name one issuer and subject.
			`issuer   = data.azurerm_kubernetes_cluster.launcher[0].oidc_issuer_url`, `subject  = local.controller_subject`,
		} {
			if !strings.Contains(identity, want) {
				t.Errorf("%s does not set %s", root, want)
			}
		}
	case "gcp":
		if !strings.Contains(identity, `"iam.gke.io/gcp-service-account" = var.launcher.service_account`) {
			t.Errorf("%s does not annotate the controller's service account with the launcher account", root)
		}
		// workers-identity/gcp grants the account to one namespace and
		// service account, which the deployment root requires.
		grants := parseRoot(t, "workers-identity/gcp")
		namespace := exprText(grants, local(t, grants, "workers-identity/gcp", "launcher_namespace"))
		account := exprText(grants, local(t, grants, "workers-identity/gcp", "launcher_service_account"))
		v, _ := block(files, "variable", "launcher")
		var required string
		for _, b := range v.Body.Blocks {
			required += exprText(files, b.Body.Attributes["condition"].Expr)
		}
		if namespace != `"iw-workers"` || account != `"workers-worker-controller"` ||
			!strings.Contains(required, `var.namespace.name == `+namespace) || !strings.Contains(required, `var.installation.release_name == "workers"`) {
			t.Errorf("%s admits a launcher outside workers-identity/gcp's grant of %s/%s", root, namespace, account)
		}
	}
}
