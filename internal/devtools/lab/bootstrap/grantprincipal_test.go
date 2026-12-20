package bootstrap_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// blobDataReader is Storage Blob Data Reader's built-in role definition
// ID, the same in every tenant.
const blobDataReader = "2a2b9908-6ea1-4ae2-8e65-a410df84e7d1"

// The principal object ID every grant of the grant principal names.
const grantPrincipal = "azuread_service_principal.grant.object_id"

// conditionGUID is a GUID a role assignment condition compares with.
var conditionGUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// The grant principal of workers-identity/azure holds two grants and no
// other: a custom directory role whose one permission creates service
// principals, assigned at the tenant's root, and Role Based Access Control
// Administrator on the worker group, where the relying parties' containers
// live, conditioned so that it writes and deletes only assignments of
// Storage Blob Data Reader to service principals. It owns no application
// and holds no Graph permission.
func TestUnitTheGrantPrincipalMayAssignOnlyTheReaderRole(t *testing.T) {
	const root = "workers-identity/azure"
	files := parseRoot(t, root)

	var grants []string
	for _, f := range files {
		for _, b := range f.body.Blocks {
			if b.Type == "resource" && strings.Contains(text(files, b), grantPrincipal) {
				grants = append(grants, strings.Join(b.Labels, "."))
			}
		}
	}
	slices.Sort(grants)
	if want := []string{"azuread_directory_role_assignment.consent", "azurerm_role_assignment.grant_reader"}; !slices.Equal(grants, want) {
		t.Errorf("%s grants the grant principal %v, want %v", root, grants, want)
	}

	consent, ok := block(files, "resource", "azuread_directory_role_assignment", "consent")
	if !ok {
		t.Fatalf("%s has no consent role assignment", root)
	}
	if got := traversalText(consent.Body.Attributes["role_id"].Expr); got != "azuread_custom_directory_role.consent.object_id" {
		t.Errorf("the consent assignment assigns %q, want the consent role", got)
	}
	if got := literal(consent.Body.Attributes["directory_scope_id"]); got != "/" {
		t.Errorf("the consent assignment's scope is %q, want the tenant's root", got)
	}
	role, ok := block(files, "resource", "azuread_custom_directory_role", "consent")
	if !ok {
		t.Fatalf("%s has no consent directory role", root)
	}
	var perms []*hclsyntax.Block
	for _, b := range role.Body.Blocks {
		if b.Type == "permissions" {
			perms = append(perms, b)
		}
	}
	if len(perms) != 1 {
		t.Fatalf("the consent role has %d permission sets, want 1", len(perms))
	}
	actions, diags := perms[0].Body.Attributes["allowed_resource_actions"].Expr.Value(nil)
	if diags.HasErrors() || !actions.Type().IsTupleType() || actions.LengthInt() != 1 ||
		actions.Index(cty.NumberIntVal(0)).AsString() != "microsoft.directory/servicePrincipals/create" {
		t.Errorf("the consent role allows %#v, want microsoft.directory/servicePrincipals/create alone", actions)
	}

	reader, ok := block(files, "resource", "azurerm_role_assignment", "grant_reader")
	if !ok {
		t.Fatalf("%s has no grant_reader role assignment", root)
	}
	if got := traversalText(reader.Body.Attributes["scope"].Expr); got != "azurerm_resource_group.workers.id" {
		t.Errorf("the grant principal assigns roles at %q, want the worker group alone", got)
	}
	if got := literal(reader.Body.Attributes["role_definition_name"]); got != "Role Based Access Control Administrator" {
		t.Errorf("the grant principal holds %q", got)
	}
	if got := literal(reader.Body.Attributes["condition_version"]); got != "2.0" {
		t.Errorf("the condition's version is %q, want 2.0", got)
	}
	if got := traversalText(reader.Body.Attributes["condition"].Expr); got != "local.grant_condition" {
		t.Fatalf("the condition is %q, want local.grant_condition", got)
	}
	ctx := &hcl.EvalContext{Functions: map[string]function.Function{"trimspace": stdlib.TrimSpaceFunc}}
	v, diags := local(t, files, root, "grant_condition").Value(ctx)
	if diags.HasErrors() || v.Type() != cty.String {
		t.Fatalf("the condition is not a literal string: %v", diags)
	}
	condition := v.AsString()
	for _, verb := range []string{"write", "delete"} {
		if !strings.Contains(condition, "!(ActionMatches{'Microsoft.Authorization/roleAssignments/"+verb+"'})") {
			t.Errorf("the condition does not constrain roleAssignments/%s", verb)
		}
	}
	for _, source := range []string{"@Request", "@Resource"} {
		if !strings.Contains(condition, source+"[Microsoft.Authorization/roleAssignments:RoleDefinitionId] ForAnyOfAnyValues:GuidEquals {"+blobDataReader+"}") ||
			!strings.Contains(condition, source+"[Microsoft.Authorization/roleAssignments:PrincipalType] ForAnyOfAnyValues:StringEqualsIgnoreCase {'ServicePrincipal'}") {
			t.Errorf("the condition does not hold %s to Storage Blob Data Reader for service principals", source)
		}
	}
	for _, guid := range conditionGUID.FindAllString(condition, -1) {
		if guid != blobDataReader {
			t.Errorf("the condition admits the role %s", guid)
		}
	}
	// One alternative per verb: the action is another, or the assignment
	// is the reader role's.
	if n := strings.Count(condition, "OR"); n != 2 {
		t.Errorf("the condition has %d alternatives, want 2: %s", n, condition)
	}

	app, ok := block(files, "resource", "azuread_application", "grant")
	if !ok {
		t.Fatalf("%s has no grant application", root)
	}
	for _, name := range []string{"owners", "required_resource_access"} {
		if _, ok := app.Body.Attributes[name]; ok {
			t.Errorf("the grant application sets %s", name)
		}
	}
	for _, b := range app.Body.Blocks {
		if b.Type == "required_resource_access" {
			t.Error("the grant application requests a Graph permission")
		}
	}
}
