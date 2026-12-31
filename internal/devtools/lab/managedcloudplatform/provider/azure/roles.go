package azure

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// customRolePrefix starts the name of each custom role of a run,
// "infraweave platform <grant> <owner>". It must match
// azurerm_role_definition.app of test/terraform/cloud/azure: under another
// name a left role goes unreported.
const customRolePrefix = "infraweave platform "

var _ provider.RoleReporter = (*Provider)(nil)

// CustomRoles are the subscription's custom roles, those defined on one
// resource included, whose name is a run's. A role definition takes no tags,
// so its name is its attribution.
func (p *Provider) CustomRoles(ctx context.Context, ids provider.Identifiers) ([]provider.CustomRole, error) {
	if err := p.check(ids); err != nil {
		return nil, err
	}
	var listed []struct {
		ID        string    `json:"id"`
		RoleName  string    `json:"roleName"`
		CreatedOn time.Time `json:"createdOn"`
	}
	if err := p.readJSON(ctx, &listed, "role", "definition", "list", "--custom-role-only", "true",
		"--subscription", ids[SubscriptionKey], "--output", "json"); err != nil {
		return nil, err
	}
	if listed == nil {
		return nil, fmt.Errorf("azure: %w: az role definition list answered no list", provider.ErrUnavailable)
	}
	var out []provider.CustomRole
	for _, r := range listed {
		if owner, ok := customRoleOwner(r.RoleName); ok {
			out = append(out, provider.CustomRole{ID: r.ID, Name: r.RoleName, Owner: owner, CreatedAt: r.CreatedOn})
		}
	}
	return out, nil
}

// customRoleOwner is the owner that name, a custom role's, ends with; false
// for a name that is not a run's.
func customRoleOwner(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, customRolePrefix)
	if !ok {
		return "", false
	}
	grant, owner, ok := strings.Cut(rest, " ")
	return owner, ok && grant != "" && journal.CheckOwner(owner) == nil
}
