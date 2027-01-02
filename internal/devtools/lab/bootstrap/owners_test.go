package bootstrap_test

import (
	"bytes"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The product identity modules the workers-identity roots build their
// server identities from.
const (
	azureServerIdentityModule = "deploy/terraform/modules/azure/server-identity"
	operatorApplicationModule = "deploy/terraform/modules/azure/operator-application"
	integrationProjectModule  = "deploy/terraform/modules/gcp/integration-project"
)

// parseModule parses every .tf file of the module at dir, below the
// repository root.
func parseModule(t *testing.T, dir string) []rootFile {
	t.Helper()
	fsys := repofiles.FS(t, dir)
	names, err := fs.Glob(fsys, "*.tf")
	if err != nil || len(names) == 0 {
		t.Fatalf("%s: no .tf files: %v", dir, err)
	}
	out := make([]rootFile, 0, len(names))
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		// A Windows checkout ends its lines with CRLF.
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		file, diags := hclsyntax.ParseConfig(raw, dir+"/"+name, hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		out = append(out, rootFile{name: name, raw: raw, body: file.Body.(*hclsyntax.Body)}) //nolint:forcetypeassert // hclsyntax always parses to its own body
	}
	return out
}

// text is b's source.
func text(files []rootFile, b *hclsyntax.Block) string {
	return string(b.Range().SliceBytes(fileOf(files, b).raw))
}

// traversalText is expr as a dotted reference, such as
// azurerm_user_assigned_identity.ci.id, or empty when it is none.
func traversalText(expr hclsyntax.Expression) string {
	s, ok := expr.(*hclsyntax.ScopeTraversalExpr)
	if !ok {
		return ""
	}
	parts := []string{s.Traversal.RootName()}
	for _, step := range s.Traversal[1:] {
		attr, ok := step.(hcl.TraverseAttr)
		if !ok {
			return ""
		}
		parts = append(parts, attr.Name)
	}
	return strings.Join(parts, ".")
}

// moduleSource is the source of root's module name, relative to the
// repository root.
func moduleSource(t *testing.T, files []rootFile, root, name string) string {
	t.Helper()
	m, ok := block(files, "module", name)
	if !ok {
		t.Fatalf("%s has no module %s", root, name)
	}
	v, diags := m.Body.Attributes["source"].Expr.Value(nil)
	if diags.HasErrors() {
		t.Fatalf("%s: module %s's source is not a literal", root, name)
	}
	return path.Join(bootstrap.RootsDirectory, root, v.AsString())
}

func TestUnitNoGitHubFederatedCredentialNamesTheManagedCloudPlatformEnvironmentOnAnOwner(t *testing.T) {
	const root = "workers-identity/azure"
	files := parseRoot(t, root)
	// Only the CI identity and the grant principal, which own no
	// application, take a GitHub token: every block that names GitHub's
	// issuer or the root's managed-cloud-platform subject is one of their
	// two credentials.
	credentials := map[string]string{
		"azurerm_federated_identity_credential.github":             "azurerm_user_assigned_identity.ci.id",
		"azuread_application_federated_identity_credential.github": "azuread_application.grant.id",
	}
	on := map[string]string{
		"azurerm_federated_identity_credential":             "user_assigned_identity_id",
		"azuread_application_federated_identity_credential": "application_id",
	}
	var named []string
	for _, f := range files {
		for _, b := range f.body.Blocks {
			src := text(files, b)
			if b.Type == "variable" || (!strings.Contains(src, githubIssuer) && !strings.Contains(src, "var.subject")) {
				continue
			}
			name := strings.Join(b.Labels, ".")
			named = append(named, b.Type+"."+name)
			want, ok := credentials[name]
			if b.Type != "resource" || !ok {
				t.Errorf("%s: %s %s names GitHub's issuer or the managed-cloud-platform subject", root, b.Type, name)
				continue
			}
			if got := traversalText(b.Body.Attributes[on[b.Labels[0]]].Expr); got != want {
				t.Errorf("%s: GitHub's credential %s is on %q, want %s", root, name, got, want)
			}
		}
	}
	if len(named) != len(credentials) {
		t.Errorf("%s: GitHub's issuer or subject is named in %v, want the CI identity's and the grant principal's credentials alone", root, named)
	}
	if grant, ok := block(files, "resource", "azuread_application", "grant"); !ok {
		t.Errorf("%s has no grant principal", root)
	} else if _, owners := grant.Body.Attributes["owners"]; owners {
		t.Errorf("%s: the grant principal names owners", root)
	}
	for _, b := range resources(files, "azuread_application") {
		if b.Labels[1] != "grant" {
			t.Errorf("%s: the root registers the application %s beside the grant principal", root, b.Labels[1])
		}
	}
	// The operator application and the server identity take their
	// credentials from the product modules, which name no GitHub issuer.
	for module, want := range map[string]string{"operator_application": operatorApplicationModule, "server_identity": azureServerIdentityModule} {
		if got := moduleSource(t, files, root, module); got != want {
			t.Errorf("%s: module %s comes from %s, want %s", root, module, got, want)
		}
		for _, f := range parseModule(t, want) {
			if strings.Contains(string(f.raw), githubIssuer) {
				t.Errorf("%s/%s names GitHub's issuer", want, f.name)
			}
		}
	}
}

func TestUnitTheServerIdentityHoldsNoGraphPermission(t *testing.T) {
	const root = "workers-identity/azure"
	files := parseRoot(t, root)
	if got := moduleSource(t, files, root, "server_identity"); got != azureServerIdentityModule {
		t.Fatalf("%s: the server identity comes from %s, want %s", root, got, azureServerIdentityModule)
	}
	// The operator application's Graph app role is the module's; the root
	// assigns none, to the server identity or any other principal.
	if got := resources(files, "azuread_app_role_assignment"); len(got) > 0 {
		for _, b := range got {
			t.Errorf("%s assigns an app role: %s", root, strings.Join(b.Labels, "."))
		}
	}
	for _, f := range parseModule(t, azureServerIdentityModule) {
		for _, b := range f.body.Blocks {
			if (b.Type == "resource" || b.Type == "data") && len(b.Labels) > 0 && strings.HasPrefix(b.Labels[0], "azuread_") {
				t.Errorf("%s/%s: the server identity's module holds %s %s", azureServerIdentityModule, f.name, b.Type, strings.Join(b.Labels, "."))
			}
		}
	}
}

// grantedRoles are the roles a google_project_iam_member grants: its
// literal role, a custom role of the same root by its reference, whose
// permissions the root lists beside it, or each.value over a literal
// for_each set.
func grantedRoles(t *testing.T, b *hclsyntax.Block) []string {
	t.Helper()
	role := b.Body.Attributes["role"].Expr
	if v, diags := role.Value(nil); !diags.HasErrors() && v.Type() == cty.String {
		return []string{v.AsString()}
	}
	if ref := traversalText(role); strings.HasPrefix(ref, "google_project_iam_custom_role.") {
		return []string{ref}
	}
	if traversalText(role) != "each.value" {
		t.Fatalf("%s: the role is neither a literal nor each.value", strings.Join(b.Labels, "."))
	}
	forEach, ok := b.Body.Attributes["for_each"]
	if !ok {
		t.Fatalf("%s: each.value without for_each", strings.Join(b.Labels, "."))
	}
	expr := forEach.Expr
	if call, ok := expr.(*hclsyntax.FunctionCallExpr); ok && call.Name == "toset" && len(call.Args) == 1 {
		expr = call.Args[0]
	}
	tuple, ok := expr.(*hclsyntax.TupleConsExpr)
	if !ok {
		t.Fatalf("%s: for_each is not a literal list of roles", strings.Join(b.Labels, "."))
	}
	var out []string
	for _, e := range tuple.Exprs {
		v, diags := e.Value(nil)
		if diags.HasErrors() || v.Type() != cty.String {
			t.Fatalf("%s: a role of for_each is not a literal", strings.Join(b.Labels, "."))
		}
		out = append(out, v.AsString())
	}
	return out
}

func TestUnitTheLabProjectGrantsNoServiceAccountAdmin(t *testing.T) {
	const root = "workers-identity/gcp"
	files := parseRoot(t, root)
	// A project grant without a project attribute is the provider's
	// project, which is var.project_id.
	forbidden := []string{"roles/iam.serviceAccountAdmin", "roles/iam.serviceAccountTokenCreator"}
	grants := 0
	for _, typ := range []string{"google_project_iam_member", "google_project_iam_binding", "google_project_iam_policy"} {
		for _, b := range resources(files, typ) {
			if typ != "google_project_iam_member" {
				t.Errorf("%s: %s %s sets the project's IAM wholesale", root, typ, b.Labels[1])
				continue
			}
			project := "var.project_id"
			if a, ok := b.Body.Attributes["project"]; ok {
				project = traversalText(a.Expr)
			}
			if project != "var.project_id" {
				continue
			}
			grants++
			for _, role := range grantedRoles(t, b) {
				if slices.Contains(forbidden, role) {
					t.Errorf("%s: google_project_iam_member.%s grants %s in the lab project", root, b.Labels[1], role)
				}
			}
		}
	}
	if grants == 0 {
		t.Errorf("%s: no lab project grant was read", root)
	}
	// The servers hold the two roles in the integration project alone,
	// through the product module.
	if got := moduleSource(t, files, root, "integration_project"); got != integrationProjectModule {
		t.Fatalf("%s: the servers' Google grants come from %s, want %s", root, got, integrationProjectModule)
	}
	m, _ := block(files, "module", "integration_project")
	project, ok := m.Body.Attributes["project"].Expr.(*hclsyntax.ObjectConsExpr)
	if !ok {
		t.Fatalf("%s: module integration_project's project is not an object", root)
	}
	items := objectKeys(t, project)
	if len(items) != 1 || traversalText(items["existing"]) != "var.integration_project_id" {
		t.Errorf("%s: module integration_project's project is %s, want {existing = var.integration_project_id}",
			root, strings.TrimSpace(string(m.Body.Attributes["project"].Expr.Range().SliceBytes(fileOf(files, m).raw))))
	}
	members := strings.TrimSpace(string(m.Body.Attributes["server_members"].Expr.Range().SliceBytes(fileOf(files, m).raw)))
	if members != "[google_service_account.platform.member]" {
		t.Errorf("%s: server_members is %s, want the platform service account alone", root, members)
	}
}
