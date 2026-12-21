package module_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
)

const (
	namingScheme = "module repository name must conform to the 'terraform-${PROVIDER}-${name}' naming scheme, or specify the name and provider directly"
	nameFormat   = "invalid name format: must start and end with lowercase letter and may only contain lowercase letters, digits, dashes and underscores"
)

// TestUnitModuleIdentity: a module's name and provider come from a
// repository named terraform-<provider>-<name> only when neither is given;
// a name alone takes the provider default; the ID is built from both.
func TestUnitModuleIdentity(t *testing.T) {
	t.Parallel()
	accepted := []struct {
		repository, name, provider string
		want                       module.Identity
	}{
		{"terraform-aws-vpc", "", "", module.Identity{ID: "terraform-aws-vpc", Name: "vpc", Provider: "aws"}},
		{"terraform-google-network-peering", "", "", module.Identity{
			ID: "terraform-google-network-peering", Name: "network-peering", Provider: "google",
		}},
		{"infra", "net", "azurerm", module.Identity{ID: "terraform-azurerm-net", Name: "net", Provider: "azurerm"}},
		{"infra", "net", "", module.Identity{ID: "terraform-default-net", Name: "net", Provider: "default"}},
		{"terraform-aws-vpc", "edge", "", module.Identity{ID: "terraform-default-edge", Name: "edge", Provider: "default"}},
		{"infra", "net_work-x", "", module.Identity{ID: "terraform-default-net_work-x", Name: "net_work-x", Provider: "default"}},
		{"infra", "vpc2", "", module.Identity{ID: "terraform-default-vpc2", Name: "vpc2", Provider: "default"}},
	}
	for _, c := range accepted {
		got, err := module.Identify(c.repository, c.name, c.provider)
		if err != nil {
			t.Fatalf("Identify(%q, %q, %q): %v", c.repository, c.name, c.provider, err)
		}
		if got != c.want {
			t.Errorf("Identify(%q, %q, %q) = %+v, want %+v", c.repository, c.name, c.provider, got, c.want)
		}
	}
	refused := []struct {
		repository, name, detail string
	}{
		{"infra", "", namingScheme},
		{"terraform-aws", "", namingScheme},
		{"infra", "Net", nameFormat},
		{"infra", "-net", nameFormat},
		{"infra", "net-", nameFormat},
		{"infra", "my.net", nameFormat},
		{"infra", "9net", nameFormat},
	}
	for _, c := range refused {
		_, err := module.Identify(c.repository, c.name, "")
		var invalid *kernel.Invalid
		if !errors.As(err, &invalid) {
			t.Fatalf("Identify(%q, %q, \"\") = %v, want *kernel.Invalid", c.repository, c.name, err)
		}
		if invalid.Detail != c.detail {
			t.Errorf("Identify(%q, %q) detail = %q, want %q", c.repository, c.name, invalid.Detail, c.detail)
		}
		if len(invalid.Errors) != 1 || invalid.Errors[0].Pointer != "/name" {
			t.Errorf("Identify(%q, %q) errors = %+v, want one at /name", c.repository, c.name, invalid.Errors)
		}
	}
}
