package bootstrap_test

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	reaperAzure = "reaper-identity/azure"
	// readWriteAll and readWriteAllID are the name and ID of the Microsoft
	// Graph application permission that can add a credential to, and act
	// as, any application of the tenant.
	readWriteAll   = "Application.ReadWrite.All"
	readWriteAllID = "1bfefb4e-e0b5-418b-a88f-73c46d2cc8e9"
)

// applicationActions are the only directory actions the reaper's role
// holds: reading applications and their owners, which the sweep's filter
// needs, and the soft delete.
var applicationActions = []string{
	"microsoft.directory/applications/delete",
	"microsoft.directory/applications/owners/read",
	"microsoft.directory/applications/standard/read",
}

// source is the text of the attribute name of b, which must have it.
func source(t *testing.T, files []rootFile, b *hclsyntax.Block, name string) string {
	t.Helper()
	a, ok := b.Body.Attributes[name]
	if !ok {
		t.Fatalf("%s has no %s", strings.Join(b.Labels, "."), name)
	}
	return strings.TrimSpace(string(a.Expr.Range().SliceBytes(fileOf(files, b).raw)))
}

// resources are the resource blocks of type typ in files.
func resources(files []rootFile, typ string) []*hclsyntax.Block {
	var out []*hclsyntax.Block
	for _, f := range files {
		for _, b := range f.body.Blocks {
			if b.Type == "resource" && len(b.Labels) == 2 && b.Labels[0] == typ {
				out = append(out, b)
			}
		}
	}
	return out
}

// reaper-identity/azure defines one custom directory role, enabled, whose
// one permission set is exactly the application actions: no update, no
// credential write and no permanent delete.
func TestUnitTheReaperDirectoryRoleOnlyReadsAndDeletesApplications(t *testing.T) {
	files := parseRoot(t, reaperAzure)
	roles := resources(files, "azuread_custom_directory_role")
	if len(roles) != 1 {
		t.Fatalf("%s defines %d custom directory roles, want the reaper's one", reaperAzure, len(roles))
	}
	role := roles[0]
	if got := source(t, files, role, "enabled"); got != "true" {
		t.Errorf("the reaper's directory role is enabled = %s, want true", got)
	}
	var sets [][]string
	for _, b := range role.Body.Blocks {
		if b.Type != "permissions" {
			t.Errorf("the reaper's directory role has a %s block", b.Type)
			continue
		}
		if len(b.Body.Attributes) != 1 {
			t.Errorf("a permission set of the reaper's directory role holds %d attributes, want allowed_resource_actions alone", len(b.Body.Attributes))
		}
		a, ok := b.Body.Attributes["allowed_resource_actions"]
		if !ok {
			t.Fatal("a permission set of the reaper's directory role allows no actions")
		}
		actions := stringsOf(t, nil, a.Expr)
		slices.Sort(actions)
		sets = append(sets, actions)
	}
	if len(sets) != 1 || !slices.Equal(sets[0], applicationActions) {
		t.Errorf("the reaper's directory role allows %q, want %q", sets, applicationActions)
	}
}

// The role's one assignment names the reaper's identity, the one GitHub's
// federated credential signs in as, at the tenant scope; nothing else
// in the root is assigned a directory role.
func TestUnitTheReaperDirectoryRoleIsAssignedToTheReaperAlone(t *testing.T) {
	files := parseRoot(t, reaperAzure)
	assignments := resources(files, "azuread_directory_role_assignment")
	if len(assignments) != 1 {
		t.Fatalf("%s holds %d directory role assignments, want the reaper's one", reaperAzure, len(assignments))
	}
	a := assignments[0]
	role := resources(files, "azuread_custom_directory_role")
	if len(role) != 1 {
		t.Fatalf("%s defines %d custom directory roles, want the reaper's one", reaperAzure, len(role))
	}
	for name, want := range map[string]string{
		"role_id":             "azuread_custom_directory_role." + role[0].Labels[1] + ".object_id",
		"principal_object_id": "azurerm_user_assigned_identity.reaper.principal_id",
		"directory_scope_id":  `"/"`,
	} {
		if got := source(t, files, a, name); got != want {
			t.Errorf("%s: %s is %s, want %s", strings.Join(a.Labels, "."), name, got, want)
		}
	}
	if _, ok := a.Body.Attributes["app_scope_id"]; ok {
		t.Errorf("%s narrows the assignment to an app scope", strings.Join(a.Labels, "."))
	}
	if credential, ok := block(files, "resource", "azurerm_federated_identity_credential", "github"); !ok ||
		source(t, files, credential, "user_assigned_identity_id") != "azurerm_user_assigned_identity.reaper.id" {
		t.Errorf("%s: the reaper's identity is not the one its GitHub credential signs in as", reaperAzure)
	}
}

// No root names Graph's Application.ReadWrite.All, by name or ID, outside
// a comment, and reaper-identity/azure is assigned one Graph application
// permission, the read-only Application.Read.All.
func TestUnitNoRootGrantsGraphsApplicationReadWriteAll(t *testing.T) {
	var holders []string
	err := repofiles.Walk(t, bootstrap.RootsDirectory, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".tf" {
			return err
		}
		raw, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		for line := range strings.SplitSeq(string(raw), "\n") {
			code, _, _ := strings.Cut(line, "#")
			if strings.Contains(code, readWriteAll) || strings.Contains(strings.ToLower(code), readWriteAllID) {
				holders = append(holders, p+": "+strings.TrimSpace(code))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(holders) != 0 {
		t.Errorf("%s is named by %q", readWriteAll, holders)
	}
	files := parseRoot(t, reaperAzure)
	grants := resources(files, "azuread_app_role_assignment")
	if len(grants) != 1 || !strings.Contains(source(t, files, grants[0], "app_role_id"), `app_role_ids["Application.Read.All"]`) {
		t.Errorf("%s assigns app roles %v, want Graph's Application.Read.All alone", reaperAzure, grants)
	}
}

// The identifiers output, which bootstrap writes to REAPER_AZURE_IDENTIFIERS,
// names the operator application's service principal the reaper's sweep
// requires, and only keys the azure provider takes.
func TestUnitTheReaperIdentifiersNameTheOperatorPrincipal(t *testing.T) {
	files := parseRoot(t, reaperAzure)
	out, ok := block(files, "output", "identifiers")
	if !ok {
		t.Fatalf("%s has no identifiers output", reaperAzure)
	}
	call, ok := out.Body.Attributes["value"].Expr.(*hclsyntax.FunctionCallExpr)
	if !ok || call.Name != "jsonencode" || len(call.Args) != 1 {
		t.Fatalf("%s: identifiers is not jsonencode of one object", reaperAzure)
	}
	object, ok := call.Args[0].(*hclsyntax.ObjectConsExpr)
	if !ok {
		t.Fatalf("%s: identifiers encodes no object", reaperAzure)
	}
	values := objectKeys(t, object)
	identifierKeys := (&azure.Provider{}).IdentifierKeys()
	known := make([]string, 0, len(identifierKeys))
	for _, k := range identifierKeys {
		known = append(known, k.Name)
	}
	for k := range values {
		if !slices.Contains(known, k) {
			t.Errorf("%s: identifiers names %s, which the azure provider refuses", reaperAzure, k)
		}
	}
	operator, ok := values[azure.OperatorPrincipalKey]
	if !ok {
		t.Fatalf("%s: identifiers names no %s", reaperAzure, azure.OperatorPrincipalKey)
	}
	const want = "data.azuread_service_principal.operator.object_id"
	if got := strings.TrimSpace(string(operator.Range().SliceBytes(fileOf(files, out).raw))); got != want {
		t.Errorf("%s: %s is %s, want %s", reaperAzure, azure.OperatorPrincipalKey, got, want)
	}
	sp, ok := block(files, "data", "azuread_service_principal", "operator")
	if !ok {
		t.Fatalf("%s reads no operator service principal", reaperAzure)
	}
	if got := source(t, files, sp, "client_id"); got != "var.operator_application_client_id" {
		t.Errorf("%s: the operator service principal is read by %s, want var.operator_application_client_id", reaperAzure, got)
	}
}

// The reaper's one grant in the launchers' identity's -ci-rg group reads
// and deletes the federated credentials on that identity and nothing
// else: the role is assigned on the identity alone, holds no other
// action, and exists only once launcher_identity_id names the identity.
func TestUnitTheReaperOnlyDeletesCredentialsOnTheLauncherIdentity(t *testing.T) {
	files := parseRoot(t, reaperAzure)
	role, ok := block(files, "resource", "azurerm_role_definition", "launcher_credentials")
	if !ok {
		t.Fatalf("%s defines no launcher credential role", reaperAzure)
	}
	var actions []string
	for _, b := range role.Body.Blocks {
		if b.Type != "permissions" {
			continue
		}
		if len(b.Body.Attributes) != 1 {
			t.Errorf("the launcher credential role's permissions hold %d attributes, want actions alone", len(b.Body.Attributes))
		}
		actions = append(actions, stringsOf(t, nil, b.Body.Attributes["actions"].Expr)...)
	}
	slices.Sort(actions)
	want := []string{
		"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/delete",
		"Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/read",
	}
	if !slices.Equal(actions, want) {
		t.Errorf("the launcher credential role allows %q, want %q", actions, want)
	}
	assignment, ok := block(files, "resource", "azurerm_role_assignment", "launcher_credentials")
	if !ok {
		t.Fatalf("%s assigns no launcher credential role", reaperAzure)
	}
	if got := source(t, files, assignment, "scope"); got != "var.launcher_identity_id" {
		t.Errorf("the launcher credential role is assigned at %s, want the identity alone", got)
	}
	if got := source(t, files, assignment, "principal_id"); got != "azurerm_user_assigned_identity.reaper.principal_id" {
		t.Errorf("the launcher credential role is assigned to %s, want the reaper", got)
	}
	for _, b := range []*hclsyntax.Block{role, assignment} {
		if got := source(t, files, b, "count"); got != "var.launcher_identity_id == null ? 0 : 1" {
			t.Errorf("%s exists %s times, want once given launcher_identity_id", strings.Join(b.Labels, "."), got)
		}
	}
	for _, a := range resources(files, "azurerm_role_assignment") {
		if a != assignment && strings.Contains(source(t, files, a, "scope"), "launcher") {
			t.Errorf("%s is assigned on the launchers' identity too", strings.Join(a.Labels, "."))
		}
	}
}
