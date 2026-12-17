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
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// readWriteAll is the Microsoft Graph application permission through which
// the reaper deletes the integrations' Entra applications a run left.
const readWriteAll = "Application.ReadWrite.All"

// source is the text of the attribute name of b, which must have it.
func source(t *testing.T, files []rootFile, b *hclsyntax.Block, name string) string {
	t.Helper()
	a, ok := b.Body.Attributes[name]
	if !ok {
		t.Fatalf("%s.%s has no %s", b.Labels[0], b.Labels[1], name)
	}
	return strings.TrimSpace(string(a.Expr.Range().SliceBytes(fileOf(files, b).raw)))
}

// reaper-identity/azure assigns Microsoft Graph's Application.ReadWrite.All
// app role to the reaper's own identity, once, through the Graph service
// principal Microsoft publishes; the assignment is the tenant's admin
// consent.
func TestUnitTheReaperIdentityHoldsGraphsApplicationReadWriteAll(t *testing.T) {
	const root = "reaper-identity/azure"
	files := parseRoot(t, root)
	var assignments []*hclsyntax.Block
	for _, f := range files {
		for _, b := range f.body.Blocks {
			if b.Type == "resource" && len(b.Labels) == 2 && b.Labels[0] == "azuread_app_role_assignment" {
				assignments = append(assignments, b)
			}
		}
	}
	if len(assignments) != 1 {
		t.Fatalf("%s holds %d app role assignments, want the reaper's one", root, len(assignments))
	}
	a := assignments[0]
	for name, want := range map[string]string{
		"app_role_id":         `data.azuread_service_principal.graph.app_role_ids["` + readWriteAll + `"]`,
		"principal_object_id": "azurerm_user_assigned_identity.reaper.principal_id",
		"resource_object_id":  "data.azuread_service_principal.graph.object_id",
	} {
		if got := source(t, files, a, name); got != want {
			t.Errorf("%s.%s: %s is %s, want %s", a.Labels[0], a.Labels[1], name, got, want)
		}
	}
	graph, ok := block(files, "data", "azuread_service_principal", "graph")
	if !ok {
		t.Fatalf("%s reads no Microsoft Graph service principal", root)
	}
	if got, want := source(t, files, graph, "client_id"), `data.azuread_application_published_app_ids.well_known.result["MicrosoftGraph"]`; got != want {
		t.Errorf("the Graph service principal is read by %s, want %s", got, want)
	}
	if _, ok := block(files, "data", "azuread_application_published_app_ids", "well_known"); !ok {
		t.Errorf("%s reads no published application IDs", root)
	}
	// The identity the assignment names is the one GitHub's cloud-cleanup
	// credential signs in as.
	if credential, ok := block(files, "resource", "azurerm_federated_identity_credential", "github"); !ok ||
		source(t, files, credential, "user_assigned_identity_id") != "azurerm_user_assigned_identity.reaper.id" {
		t.Errorf("%s: the reaper's identity is not the one its GitHub credential signs in as", root)
	}
}

// No other root, and nothing else in reaper-identity/azure, names
// Application.ReadWrite.All: the reaper's identity holds it alone.
func TestUnitOnlyTheReapersAssignmentNamesApplicationReadWriteAll(t *testing.T) {
	var holders []string
	err := repofiles.Walk(t, bootstrap.RootsDirectory, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".tf" {
			return err
		}
		raw, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(raw), "\n") {
			code, _, _ := strings.Cut(line, "#")
			if strings.Contains(code, readWriteAll) {
				holders = append(holders, p+": "+strings.TrimSpace(code))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `app_role_id         = data.azuread_service_principal.graph.app_role_ids["` + readWriteAll + `"]`
	if len(holders) != 1 || holders[0] != bootstrap.RootsDirectory+"/reaper-identity/azure/main.tf: "+want {
		t.Errorf("%s is named by %q, want reaper-identity/azure's one assignment", readWriteAll, holders)
	}
}

// The identifiers output, which bootstrap writes to REAPER_AZURE_IDENTIFIERS,
// names the operator application the reaper's sweep requires, and only keys
// the azure provider takes.
func TestUnitTheReaperIdentifiersNameTheOperatorApplication(t *testing.T) {
	const root = "reaper-identity/azure"
	files := parseRoot(t, root)
	out, ok := block(files, "output", "identifiers")
	if !ok {
		t.Fatalf("%s has no identifiers output", root)
	}
	call, ok := out.Body.Attributes["value"].Expr.(*hclsyntax.FunctionCallExpr)
	if !ok || call.Name != "jsonencode" || len(call.Args) != 1 {
		t.Fatalf("%s: identifiers is not jsonencode of one object", root)
	}
	object, ok := call.Args[0].(*hclsyntax.ObjectConsExpr)
	if !ok {
		t.Fatalf("%s: identifiers encodes no object", root)
	}
	values := objectKeys(t, object)
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	identifierKeys := (&azure.Provider{}).IdentifierKeys()
	known := make([]string, 0, len(identifierKeys))
	for _, k := range identifierKeys {
		known = append(known, k.Name)
	}
	for _, k := range keys {
		if !slices.Contains(known, k) {
			t.Errorf("%s: identifiers names %s, which the azure provider refuses", root, k)
		}
	}
	operator, ok := values[azure.OperatorApplicationKey]
	if !ok {
		t.Fatalf("%s: identifiers names no %s", root, azure.OperatorApplicationKey)
	}
	if got := strings.TrimSpace(string(operator.Range().SliceBytes(fileOf(files, out).raw))); got != "var.operator_application_client_id" {
		t.Errorf("%s: %s is %s, want var.operator_application_client_id", root, azure.OperatorApplicationKey, got)
	}
	if _, ok := block(files, "variable", "operator_application_client_id"); !ok {
		t.Errorf("%s declares no operator_application_client_id", root)
	}
}
