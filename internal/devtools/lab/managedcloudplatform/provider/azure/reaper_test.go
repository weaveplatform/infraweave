package azure_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	reaperRole = "test/terraform/cloud/reaper-identity/azure/main.tf"
	reapOwner  = "iw-lab-0123456789abcdef"
	zoneName   = "zone.example.com"
	zoneGroup  = "zone-dns-rg"
	runGroup   = "iw-nodes"
)

var labIDs = provider.Identifiers{
	azure.TenantKey: tenant, azure.SubscriptionKey: subscription, azure.LocationKey: region, azure.ResourceGroupKey: group,
	azure.DNSZoneNameKey: zoneName, azure.DNSZoneResourceGroup: zoneGroup,
}

// arm is the ID of a resource of path in the run group.
func arm(path string) string {
	return "/subscriptions/" + subscription + "/resourceGroups/" + runGroup + "/providers/" + path
}

func groupID(name string) string { return "/subscriptions/" + subscription + "/resourceGroups/" + name }

func tagsOf(owner string) string {
	if owner == "" {
		return "null"
	}
	return fmt.Sprintf(`{"io.infraweave.lab.owner":%q,"team":"builds"}`, owner)
}

func owned(kind, id string) provider.Resource {
	return provider.Resource{Kind: kind, ID: id, Scope: region, Owner: reapOwner}
}

// az is a command line as the recorded runner keeps it.
func az(args string) string { return "az " + args }

// scripted answers each command with the rules its function returns, so a
// poll can see the cloud change between two commands.
type scripted struct {
	rec  *providertest.Recorded
	next func(args string) []providertest.Rule
}

func (s *scripted) Start(spec command.Spec) (command.Process, error) {
	s.rec.Set(s.next(strings.Join(spec.Args, " "))...)
	return s.rec.Start(spec)
}

func reaper(t *testing.T, rules ...providertest.Rule) (*azure.Provider, *providertest.Recorded) {
	t.Helper()
	rec := providertest.NewRecorded(t, rules...)
	p := newProvider(t, rec)
	p.PollInterval = time.Millisecond
	return p, rec
}

func scriptedReaper(t *testing.T, next func(args string) []providertest.Rule) (*azure.Provider, *providertest.Recorded) {
	t.Helper()
	rec := providertest.NewRecorded(t)
	p := &azure.Provider{Commands: &scripted{rec: rec, next: next}, Environ: notInAJob(t), TokenDirectory: t.TempDir(), PollInterval: time.Millisecond}
	return p, rec
}

func deleted(commands []string) bool {
	return slices.ContainsFunc(commands, func(c string) bool {
		return strings.Contains(c, " delete ") || strings.Contains(c, " delete\n") || strings.HasSuffix(c, " delete")
	})
}

func TestUnitLabResourcesListsTaggedGroupsAndResources(t *testing.T) {
	other := "iw-lab-fedcba9876543210"
	p, rec := reaper(
		t,
		rule("az", 0, `[{"name":"`+other+`"},{"name":"github-x"}]`, "", "identity", "federated-credential", "list"),
		rule(
			"az",
			0,
			fmt.Sprintf(
				`[{"id":%q,"location":"uksouth","tags":{"io.infraweave.lab.owner":%q,"io.infraweave.lab.workflow-run":"42"}},{"id":"/x","tags":{"io.infraweave.lab.owner":""}}]`,
				groupID("iw-nodes"),
				reapOwner,
			),
			"",
			"group",
			"list",
		),
		rule(
			"az",
			0,
			fmt.Sprintf(
				`[{"id":%q,"type":"Microsoft.Network/virtualNetworks","location":"uksouth","tags":{"io.infraweave.lab.owner":%q,"io.infraweave.lab.expires-at":"2026-12-08T12:00:00Z"}}]`,
				arm("Microsoft.Network/virtualNetworks/v"),
				other,
			),
			"",
			"resource",
			"list",
		),
	)
	got, err := p.LabResources(t.Context(), labIDs)
	want := []provider.Resource{
		{Kind: "resources:group", ID: groupID("iw-nodes"), Scope: "uksouth", Owner: reapOwner, WorkflowRun: "42"},
		{Kind: "microsoft.network/virtualnetworks", ID: arm("Microsoft.Network/virtualNetworks/v"), Scope: "uksouth", Owner: other, ExpiresAt: "2026-12-08T12:00:00Z"},
		{Kind: azure.KindLauncherCredential, ID: launcherCredential(other), Scope: "global", Owner: other},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("LabResources = %+v, %v; want %+v", got, err, want)
	}
	query := `[?tags."io.infraweave.lab.owner"]`
	wantCommands := []string{
		az("group list --subscription " + subscription + " --query " + query + " --output json"),
		az("resource list --subscription " + subscription + " --query " + query + " --output json"),
		az(
			"identity federated-credential list --identity-name infraweave-lab-launcher --resource-group infraweave-workers-ci-rg --subscription " + subscription + " --output json",
		),
	}
	if !slices.Equal(rec.Commands(), wantCommands) {
		t.Errorf("commands = %q, want %q", rec.Commands(), wantCommands)
	}
}

func TestUnitLabResourcesReportsWhatItCannotRead(t *testing.T) {
	for name, rules := range map[string][]providertest.Rule{
		"the group listing is refused":    {rule("az", 1, "", "AuthorizationFailed", "group", "list")},
		"the resource listing is refused": {rule("az", 0, "[]", "", "group", "list"), rule("az", 1, "", "AuthorizationFailed", "resource", "list")},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := reaper(t, rules...)
			if got, err := p.LabResources(t.Context(), labIDs); !errors.Is(err, provider.ErrUnavailable) || got != nil {
				t.Errorf("LabResources = %v, %v; want nil and ErrUnavailable", got, err)
			}
		})
	}
	p, _ := reaper(t)
	if _, err := p.LabResources(t.Context(), provider.Identifiers{}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("LabResources without identifiers = %v, want ErrIdentifiers", err)
	}
}

func TestUnitDeletionOrderIsTheFixedOrderOfEveryKind(t *testing.T) {
	p, _ := reaper(t)
	want := []string{
		"resources:group", "microsoft.containerservice/managedclusters", "microsoft.authorization/roleassignments",
		"microsoft.app/containerapps", "microsoft.app/managedenvironments/managedcertificates", "microsoft.app/managedenvironments",
		"microsoft.operationalinsights/workspaces", "microsoft.dbforpostgresql/flexibleservers", "microsoft.keyvault/vaults", "microsoft.storage/storageaccounts",
		"microsoft.network/privatednszones/virtualnetworklinks", "microsoft.network/privatednszones",
		"microsoft.network/natgateways", "microsoft.network/publicipaddresses", "microsoft.network/virtualnetworks",
		"microsoft.managedidentity/userassignedidentities", "microsoft.managedidentity/userassignedidentities/federatedidentitycredentials", "network:dns-record",
	}
	got := p.DeletionOrder()
	if !slices.Equal(got, want) {
		t.Errorf("DeletionOrder = %q, want %q", got, want)
	}
	got[0] = "changed"
	if p.DeletionOrder()[0] != "resources:group" {
		t.Error("DeletionOrder shares its slice")
	}
	actions := azure.RemoverActions()
	if len(actions) != len(want) {
		t.Errorf("%d kinds are deletable, the order holds %d", len(actions), len(want))
	}
	for _, kind := range want {
		if len(actions[kind]) == 0 {
			t.Errorf("%s declares no ARM action", kind)
		}
	}
}

func TestUnitDeleteRemovesAnOwnedGroupWhole(t *testing.T) {
	exists := 0
	p, rec := scriptedReaper(t, func(args string) []providertest.Rule {
		switch {
		case strings.Contains(args, "group show"):
			return []providertest.Rule{rule("az", 0, tagsOf(reapOwner), "", "group show")}
		case strings.Contains(args, "group exists"):
			exists++
			return []providertest.Rule{rule("az", 0, fmt.Sprint(exists < 3), "", "group exists")}
		}
		return []providertest.Rule{rule("az", 0, "", "", "group delete")}
	})
	if err := p.Delete(t.Context(), labIDs, owned("resources:group", groupID("iw-run-a"))); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	want := []string{
		az("group show --name iw-run-a --subscription " + subscription + " --query tags --output json"),
		az("group delete --subscription " + subscription + " --name iw-run-a --yes --no-wait --output json"),
		az("group exists --name iw-run-a --subscription " + subscription + " --output json"),
		az("group exists --name iw-run-a --subscription " + subscription + " --output json"),
		az("group exists --name iw-run-a --subscription " + subscription + " --output json"),
	}
	if !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(rec.Commands(), "\n"), strings.Join(want, "\n"))
	}
}

func TestUnitDeleteWaitsForAGroupAndAClusterUntilTheBoundEnds(t *testing.T) {
	p, _ := scriptedReaper(t, func(args string) []providertest.Rule {
		switch {
		case strings.Contains(args, "show"):
			return []providertest.Rule{rule("az", 0, tagsOf(reapOwner), "", "show")}
		case strings.Contains(args, "group exists"):
			return []providertest.Rule{rule("az", 0, "true", "", "exists")}
		}
		return []providertest.Rule{rule("az", 0, "", "", "delete")}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := p.Delete(ctx, labIDs, owned("resources:group", groupID("iw-run-a"))); err == nil {
		t.Error("Delete passes while the group still exists")
	}
	cluster := owned("microsoft.containerservice/managedclusters", arm("Microsoft.ContainerService/managedClusters/c"))
	ctx2, cancel2 := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel2()
	if err := p.Delete(ctx2, labIDs, cluster); err == nil {
		t.Error("Delete passes while the cluster still exists")
	}
	p, _ = reaper(t, rule("az", 0, tagsOf(reapOwner), "", "group show"), rule("az", 0, "", "", "group delete"), rule("az", 1, "", "AuthorizationFailed", "group exists"))
	if err := p.Delete(t.Context(), labIDs, owned("resources:group", groupID("iw-run-a"))); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Delete with an unreadable group = %v, want ErrUnavailable", err)
	}
	p, _ = reaper(t, rule("az", 1, "", "AuthorizationFailed", "aks show"), rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 0, "", "", "aks delete"))
	if err := p.Delete(t.Context(), labIDs, cluster); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Delete with an unreadable cluster = %v, want ErrUnavailable", err)
	}
}

func TestUnitDeleteRemovesAClusterAndWaitsUntilItIsAbsent(t *testing.T) {
	shown := 0
	p, rec := scriptedReaper(t, func(args string) []providertest.Rule {
		switch {
		case strings.Contains(args, "resource show"):
			return []providertest.Rule{rule("az", 0, tagsOf(reapOwner), "", "resource show")}
		case strings.Contains(args, "aks show"):
			shown++
			if shown < 2 {
				return []providertest.Rule{rule("az", 0, `{"provisioningState":"Deleting"}`, "", "aks show")}
			}
			return []providertest.Rule{rule("az", 3, "", "(ResourceNotFound) gone", "aks show")}
		}
		return []providertest.Rule{rule("az", 0, "", "", "aks delete")}
	})
	id := arm("Microsoft.ContainerService/managedClusters/iw-cluster")
	if err := p.Delete(t.Context(), labIDs, owned("microsoft.containerservice/managedclusters", id)); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	want := []string{
		az("resource show --ids " + id + " --subscription " + subscription + " --query tags --output json"),
		az("aks delete --subscription " + subscription + " --resource-group " + runGroup + " --name iw-cluster --yes --no-wait --output json"),
		az("aks show --subscription " + subscription + " --resource-group " + runGroup + " --name iw-cluster --output json"),
		az("aks show --subscription " + subscription + " --resource-group " + runGroup + " --name iw-cluster --output json"),
	}
	if !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(rec.Commands(), "\n"), strings.Join(want, "\n"))
	}
}

func TestUnitDeleteDetachesANatGatewayFromItsSubnetsFirst(t *testing.T) {
	nat := arm("Microsoft.Network/natGateways/iw-nat")
	subnetA := arm("Microsoft.Network/virtualNetworks/v/subnets/a")
	subnetB := arm("Microsoft.Network/virtualNetworks/v/subnets/b")
	p, rec := reaper(t,
		rule("az", 0, tagsOf(reapOwner), "", "resource show"),
		rule("az", 0, fmt.Sprintf(`[%q,%q]`, subnetA, subnetB), "", "nat gateway show"),
		rule("az", 0, "{}", "", "vnet subnet update"),
		rule("az", 0, "", "", "resource delete"),
	)
	if err := p.Delete(t.Context(), labIDs, owned("microsoft.network/natgateways", nat)); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	want := []string{
		az("resource show --ids " + nat + " --subscription " + subscription + " --query tags --output json"),
		az("network nat gateway show --ids " + nat + " --subscription " + subscription + " --query subnets[].id --output json"),
		az("network vnet subnet update --ids " + subnetA + " --subscription " + subscription + " --remove natGateway --output json"),
		az("network vnet subnet update --ids " + subnetB + " --subscription " + subscription + " --remove natGateway --output json"),
		az("resource delete --ids " + nat + " --subscription " + subscription + " --output json"),
	}
	if !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(rec.Commands(), "\n"), strings.Join(want, "\n"))
	}
	t.Run("a gateway no subnet uses", func(t *testing.T) {
		p, rec := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 0, "null", "", "nat gateway show"), rule("az", 0, "", "", "resource delete"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.network/natgateways", nat)); err != nil || len(rec.Commands()) != 3 {
			t.Errorf("Delete = %v after %q", err, rec.Commands())
		}
	})
	t.Run("a subnet that is not one", func(t *testing.T) {
		p, rec := reaper(
			t,
			rule("az", 0, tagsOf(reapOwner), "", "resource show"),
			rule("az", 0, fmt.Sprintf(`[%q]`, arm("Microsoft.Network/publicIPAddresses/ip")), "", "nat gateway show"),
		)
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.network/natgateways", nat)); !errors.Is(err, azure.ErrRefused) || deleted(rec.Commands()) {
			t.Errorf("Delete = %v after %q, want ErrRefused and no delete", err, rec.Commands())
		}
	})
	t.Run("a subnet in another subscription", func(t *testing.T) {
		foreign := "/subscriptions/" + other[azure.SubscriptionKey] + "/resourceGroups/g/providers/Microsoft.Network/virtualNetworks/v/subnets/a"
		p, _ := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 0, fmt.Sprintf(`[%q]`, foreign), "", "nat gateway show"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.network/natgateways", nat)); !errors.Is(err, azure.ErrRefused) {
			t.Errorf("Delete = %v, want ErrRefused", err)
		}
	})
	t.Run("a detach that is refused", func(t *testing.T) {
		p, rec := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 0, fmt.Sprintf(`[%q]`, subnetA), "", "nat gateway show"),
			rule("az", 1, "", "AuthorizationFailed", "vnet subnet update"))
		if err := p.Delete(
			t.Context(),
			labIDs,
			owned("microsoft.network/natgateways", nat),
		); err == nil ||
			slices.Contains(rec.Commands(), az("resource delete --ids "+nat+" --subscription "+subscription+" --output json")) {
			t.Errorf("Delete = %v after %q, want a failure before the gateway's deletion", err, rec.Commands())
		}
	})
	t.Run("a gateway whose subnets cannot be read", func(t *testing.T) {
		p, _ := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 1, "", "AuthorizationFailed", "nat gateway show"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.network/natgateways", nat)); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("Delete = %v, want ErrUnavailable", err)
		}
	})
}

func TestUnitDeleteNeverDeletesAnUntaggedGroup(t *testing.T) {
	tests := []struct {
		name  string
		group string
		tags  string
	}{
		{"a group with no tags", "iw-run-a", "null"},
		{"a group with other tags", "iw-run-a", `{"team":"builds"}`},
		{"a group of another owner", "iw-run-a", tagsOf("iw-lab-fedcba9876543210")},
		{"a group whose owner tag is a prefix of the owner", "iw-run-a", tagsOf(reapOwner[:len(reapOwner)-1])},
		{"a group whose owner tag adds to the owner", "iw-run-a", tagsOf(reapOwner + "0")},
		{"the runs' shared group, even tagged", group, tagsOf(reapOwner)},
		{"the DNS zone's group, even tagged", zoneGroup, tagsOf(reapOwner)},
		{"the shared group named in uppercase", strings.ToUpper(group), tagsOf(reapOwner)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, rec := reaper(t, rule("az", 0, tt.tags, "", "group show"))
			err := p.Delete(t.Context(), labIDs, owned("resources:group", groupID(tt.group)))
			if !errors.Is(err, azure.ErrRefused) {
				t.Errorf("Delete = %v, want ErrRefused", err)
			}
			if deleted(rec.Commands()) {
				t.Errorf("commands = %q, want no delete", rec.Commands())
			}
		})
	}
	t.Run("a group whose tags cannot be read", func(t *testing.T) {
		for _, rl := range []providertest.Rule{rule("az", 1, "", "AuthorizationFailed", "group show"), rule("az", 0, "not json", "", "group show")} {
			p, rec := reaper(t, rl)
			if err := p.Delete(t.Context(), labIDs, owned("resources:group", groupID("iw-run-a"))); !errors.Is(err, provider.ErrUnavailable) || deleted(rec.Commands()) {
				t.Errorf("Delete = %v after %q, want ErrUnavailable and no delete", err, rec.Commands())
			}
		}
	})
}

func TestUnitDeleteRefusesWhatItCannotAttributeToTheSubscriptionAndOwner(t *testing.T) {
	vnet := arm("Microsoft.Network/virtualNetworks/v")
	tests := []struct {
		name string
		r    provider.Resource
	}{
		{"no owner", provider.Resource{Kind: "microsoft.network/virtualnetworks", ID: vnet}},
		{"an owner that is not a run's", provider.Resource{Kind: "microsoft.network/virtualnetworks", ID: vnet, Owner: "someone-else"}},
		{
			"another subscription",
			owned("microsoft.network/virtualnetworks", "/subscriptions/"+other[azure.SubscriptionKey]+"/resourceGroups/g/providers/Microsoft.Network/virtualNetworks/v"),
		},
		{"an ID that is no resource's", owned("microsoft.network/virtualnetworks", "vnet")},
		{"an ID of another type", owned("microsoft.network/virtualnetworks", arm("Microsoft.Network/publicIPAddresses/ip"))},
		{"an ID of a child type", owned("microsoft.network/virtualnetworks", arm("Microsoft.Network/virtualNetworks/v/subnets/s"))},
		{"an ID with a trailing slash", owned("microsoft.network/virtualnetworks", vnet+"/")},
		{"an ID with an empty segment", owned("microsoft.network/virtualnetworks", strings.Replace(vnet, "/providers/", "//providers/", 1))},
		{"a group's ID that goes deeper", owned("resources:group", vnet)},
		{
			"a role assignment at the subscription",
			owned("microsoft.authorization/roleassignments", "/subscriptions/"+subscription+"/providers/Microsoft.Authorization/roleAssignments/a"),
		},
		{"a role assignment on a group", owned("microsoft.authorization/roleassignments", groupID(runGroup)+"/providers/Microsoft.Authorization/roleAssignments/a")},
		{
			"a role assignment ID with more segments",
			owned("microsoft.authorization/roleassignments", arm("Microsoft.KeyVault/vaults/v")+"/providers/Microsoft.Authorization/roleAssignments/a/b"),
		},
		{"an ID that is no role assignment's", owned("microsoft.authorization/roleassignments", arm("Microsoft.KeyVault/vaults/v"))},
		{
			"a role assignment in another subscription",
			owned(
				"microsoft.authorization/roleassignments",
				"/subscriptions/"+other[azure.SubscriptionKey]+"/resourceGroups/g/providers/Microsoft.KeyVault/vaults/v/providers/Microsoft.Authorization/roleAssignments/a",
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, rec := reaper(t)
			err := p.Delete(t.Context(), labIDs, tt.r)
			if !errors.Is(err, azure.ErrRefused) || strings.Contains(err.Error(), other[azure.SubscriptionKey]) {
				t.Errorf("Delete = %v, want ErrRefused naming no subscription", err)
			}
			if len(rec.Commands()) != 0 {
				t.Errorf("Delete ran %q", rec.Commands())
			}
		})
	}
	t.Run("without identifiers", func(t *testing.T) {
		p, _ := reaper(t)
		if err := p.Delete(t.Context(), provider.Identifiers{}, owned("microsoft.network/virtualnetworks", vnet)); !errors.Is(err, provider.ErrIdentifiers) {
			t.Errorf("Delete = %v, want ErrIdentifiers", err)
		}
	})
}

func TestUnitDeleteRefusesAKindOutsideTheOrder(t *testing.T) {
	p, rec := reaper(t)
	err := p.Delete(t.Context(), labIDs, owned("microsoft.compute/virtualmachines", arm("Microsoft.Compute/virtualMachines/vm")))
	if !errors.Is(err, azure.ErrDeletionOrder) || len(rec.Commands()) != 0 {
		t.Errorf("Delete = %v after %q, want ErrDeletionOrder and no command", err, rec.Commands())
	}
}

// kindsOf is every deletable kind with an ID of its own shape.
func kindsOf() map[string]string {
	return map[string]string{
		"microsoft.app/containerapps":                           arm("Microsoft.App/containerApps/app"),
		"microsoft.app/managedenvironments/managedcertificates": arm("Microsoft.App/managedEnvironments/env/managedCertificates/cert"),
		"microsoft.app/managedenvironments":                     arm("Microsoft.App/managedEnvironments/env"),
		"microsoft.operationalinsights/workspaces":              arm("Microsoft.OperationalInsights/workspaces/w"),
		"microsoft.dbforpostgresql/flexibleservers":             arm("Microsoft.DBforPostgreSQL/flexibleServers/pg"),
		"microsoft.keyvault/vaults":                             arm("Microsoft.KeyVault/vaults/v"),
		"microsoft.storage/storageaccounts":                     arm("Microsoft.Storage/storageAccounts/s"),
		"microsoft.network/privatednszones/virtualnetworklinks": arm("Microsoft.Network/privateDnsZones/z.example/virtualNetworkLinks/l"),
		"microsoft.network/privatednszones":                     arm("Microsoft.Network/privateDnsZones/z.example"),
		"microsoft.network/publicipaddresses":                   arm("Microsoft.Network/publicIPAddresses/ip"),
		"microsoft.network/virtualnetworks":                     arm("Microsoft.Network/virtualNetworks/v"),
		"microsoft.managedidentity/userassignedidentities":      arm("Microsoft.ManagedIdentity/userAssignedIdentities/id"),
	}
}

func TestUnitDeleteReadsTheTagsOfEveryResourceBeforeDeletingIt(t *testing.T) {
	for kind, id := range kindsOf() {
		t.Run(kind, func(t *testing.T) {
			p, rec := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 0, "", "", "resource delete"))
			if err := p.Delete(t.Context(), labIDs, owned(kind, id)); err != nil {
				t.Fatalf("Delete = %v", err)
			}
			want := []string{
				az("resource show --ids " + id + " --subscription " + subscription + " --query tags --output json"),
				az("resource delete --ids " + id + " --subscription " + subscription + " --output json"),
			}
			if !slices.Equal(rec.Commands(), want) {
				t.Errorf("commands = %q, want %q", rec.Commands(), want)
			}
		})
		t.Run(kind+" of another owner", func(t *testing.T) {
			p, rec := reaper(t, rule("az", 0, tagsOf("iw-lab-fedcba9876543210"), "", "resource show"))
			if err := p.Delete(t.Context(), labIDs, owned(kind, id)); !errors.Is(err, azure.ErrRefused) || deleted(rec.Commands()) {
				t.Errorf("Delete = %v after %q, want ErrRefused and no delete", err, rec.Commands())
			}
		})
	}
}

func TestUnitDeleteRemovesARoleAssignmentOnAnOwnedResource(t *testing.T) {
	vault := arm("Microsoft.KeyVault/vaults/v")
	assignment := vault + "/keys/kek/providers/Microsoft.Authorization/roleAssignments/0f1e2d3c"
	p, rec := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 0, "", "", "role assignment delete"))
	if err := p.Delete(t.Context(), labIDs, owned("microsoft.authorization/roleassignments", assignment)); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	want := []string{
		az("resource show --ids " + vault + " --subscription " + subscription + " --query tags --output json"),
		az("role assignment delete --ids " + assignment + " --subscription " + subscription + " --output json"),
	}
	if !slices.Equal(rec.Commands(), want) {
		t.Errorf("commands = %q, want %q", rec.Commands(), want)
	}
	t.Run("an assignment on another owner's resource", func(t *testing.T) {
		p, rec := reaper(t, rule("az", 0, tagsOf("iw-lab-fedcba9876543210"), "", "resource show"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.authorization/roleassignments", assignment)); !errors.Is(err, azure.ErrRefused) || deleted(rec.Commands()) {
			t.Errorf("Delete = %v after %q, want ErrRefused and no delete", err, rec.Commands())
		}
	})
	t.Run("an assignment whose scope is gone", func(t *testing.T) {
		p, rec := reaper(t, rule("az", 3, "", "(ResourceNotFound) gone", "resource show"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.authorization/roleassignments", assignment)); !errors.Is(err, azure.ErrRefused) || deleted(rec.Commands()) {
			t.Errorf("Delete = %v after %q, want ErrRefused and no delete", err, rec.Commands())
		}
	})
	t.Run("an assignment whose scope cannot be read", func(t *testing.T) {
		p, _ := reaper(t, rule("az", 1, "", "AuthorizationFailed", "resource show"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.authorization/roleassignments", assignment)); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("Delete = %v, want ErrUnavailable", err)
		}
	})
}

func TestUnitDeleteTreatsNotFoundAsDone(t *testing.T) {
	record := groupID(zoneGroup) + "/providers/Microsoft.Network/dnszones/" + zoneName + "/CNAME/" + journal.ShortID(reapOwner)
	vault := arm("Microsoft.KeyVault/vaults/v")
	ids := map[string]string{
		"resources:group": groupID("iw-run-a"), "microsoft.containerservice/managedclusters": arm("Microsoft.ContainerService/managedClusters/c"),
		"microsoft.authorization/roleassignments": vault + "/providers/Microsoft.Authorization/roleAssignments/a",
		"microsoft.network/natgateways":           arm("Microsoft.Network/natGateways/n"), "network:dns-record": record,
	}
	for kind, id := range kindsOf() {
		ids[kind] = id
	}
	for kind, id := range ids {
		if kind == "microsoft.authorization/roleassignments" {
			continue
		}
		for _, marker := range []string{"(ResourceNotFound) it was not found", "(ResourceGroupNotFound) the group was not found"} {
			t.Run(kind+" "+marker[:12], func(t *testing.T) {
				p, rec := reaper(t, rule("az", 3, "", marker))
				if err := p.Delete(t.Context(), labIDs, owned(kind, id)); err != nil {
					t.Errorf("Delete = %v", err)
				}
				if len(rec.Commands()) == 0 {
					t.Error("Delete ran no command")
				}
			})
		}
		t.Run(kind+" refused otherwise", func(t *testing.T) {
			p, _ := reaper(t, rule("az", 1, "", "AuthorizationFailed"))
			if err := p.Delete(t.Context(), labIDs, owned(kind, id)); !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("Delete = %v, want ErrUnavailable", err)
			}
		})
	}
	t.Run("a group deleted while it is deleted", func(t *testing.T) {
		p, _ := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "group show"), rule("az", 3, "", "(ResourceGroupNotFound) gone", "group delete"))
		if err := p.Delete(t.Context(), labIDs, owned("resources:group", groupID("iw-run-a"))); err != nil {
			t.Errorf("Delete = %v", err)
		}
	})
	t.Run("a resource deleted while it is deleted", func(t *testing.T) {
		p, _ := reaper(t, rule("az", 0, tagsOf(reapOwner), "", "resource show"), rule("az", 3, "", "(ResourceNotFound) gone", "resource delete"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.keyvault/vaults", vault)); err != nil {
			t.Errorf("Delete = %v", err)
		}
	})
	t.Run("a record set deleted while it is deleted", func(t *testing.T) {
		p, _ := reaper(t, rule("az", 3, "", "(ResourceNotFound) gone", "dns record-set"))
		if err := p.Delete(t.Context(), labIDs, owned("network:dns-record", record)); err != nil {
			t.Errorf("Delete = %v", err)
		}
	})
}

func TestUnitDeleteOfARecordSetRequiresTheOwnersName(t *testing.T) {
	short := journal.ShortID(reapOwner)
	recordID := func(zoneGroup, zone, kind, name string) string {
		return groupID(zoneGroup) + "/providers/Microsoft.Network/dnszones/" + zone + "/" + kind + "/" + name
	}
	t.Run("the owner's domain and below it", func(t *testing.T) {
		for _, c := range []struct{ kind, name, command string }{
			{"CNAME", short, "cname"}, {"TXT", "asuid." + short, "txt"}, {"A", "*." + short, "a"}, {"txt", "x.y." + strings.ToUpper(short), "txt"},
		} {
			p, rec := reaper(t, rule("az", 0, "", "", "dns record-set"))
			if err := p.Delete(t.Context(), labIDs, owned("network:dns-record", recordID(zoneGroup, zoneName, c.kind, c.name))); err != nil {
				t.Errorf("Delete(%s %s) = %v", c.kind, c.name, err)
			}
			want := az(
				"network dns record-set " + c.command + " delete --resource-group " + zoneGroup + " --zone-name " + zoneName + " --name " + c.name + " --subscription " + subscription + " --yes --output json",
			)
			if got := rec.Commands(); !slices.Equal(got, []string{want}) {
				t.Errorf("commands = %q, want %q", got, want)
			}
		}
	})
	t.Run("a record set that is not the owner's or not the zone's", func(t *testing.T) {
		otherShort := journal.ShortID("iw-lab-fedcba9876543210")
		for _, id := range []string{
			recordID(zoneGroup, zoneName, "CNAME", otherShort),
			recordID(zoneGroup, zoneName, "CNAME", "www"),
			recordID(zoneGroup, zoneName, "CNAME", short+"x"),
			recordID(zoneGroup, zoneName, "CNAME", "x"+short),
			recordID(zoneGroup, zoneName, "CNAME", short[:9]),
			recordID(zoneGroup, zoneName, "MX", short),
			recordID(zoneGroup, zoneName, "NS", short),
			recordID("other-rg", zoneName, "CNAME", short),
			recordID(zoneGroup, "other.example.com", "CNAME", short),
			groupID(zoneGroup) + "/providers/Microsoft.Network/dnszones/" + zoneName,
			groupID(zoneGroup) + "/providers/Microsoft.Network/virtualNetworks/" + zoneName + "/CNAME/" + short,
		} {
			p, rec := reaper(t)
			if err := p.Delete(t.Context(), labIDs, owned("network:dns-record", id)); !errors.Is(err, azure.ErrRefused) || len(rec.Commands()) != 0 {
				t.Errorf("Delete(%s) = %v after %q, want ErrRefused and no command", id, err, rec.Commands())
			}
		}
	})
	t.Run("identifiers without a DNS zone", func(t *testing.T) {
		noZone := provider.Identifiers{azure.TenantKey: tenant, azure.SubscriptionKey: subscription, azure.LocationKey: region, azure.ResourceGroupKey: group}
		p, rec := reaper(t)
		if err := p.Delete(
			t.Context(),
			noZone,
			owned("network:dns-record", recordID(zoneGroup, zoneName, "CNAME", short)),
		); !errors.Is(err, azure.ErrRefused) ||
			len(rec.Commands()) != 0 {
			t.Errorf("Delete = %v after %q, want ErrRefused and no command", err, rec.Commands())
		}
	})
}

func TestUnitDeleteCommandsAreCoveredByTheReaperRole(t *testing.T) {
	raw, err := repofiles.Read(t, reaperRole)
	if err != nil {
		t.Fatal(err)
	}
	var code []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			code = append(code, line)
		}
	}
	text := strings.Join(code, "\n")
	list := func(name string) []string {
		var out []string
		for _, block := range regexp.MustCompile(`(?s)\b`+name+`\s*=\s*\[(.*?)\]`).FindAllStringSubmatch(text, -1) {
			for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(block[1], -1) {
				out = append(out, m[1])
			}
		}
		return out
	}
	granted, denied := list("actions"), list("not_actions")
	if len(granted) == 0 || len(denied) == 0 {
		t.Fatalf("the role's actions %q and not_actions %q were not read", granted, denied)
	}
	matches := func(patterns []string, action string) bool {
		return slices.ContainsFunc(patterns, func(p string) bool {
			re := "(?i)^" + strings.ReplaceAll(regexp.QuoteMeta(p), `\*`, ".*") + "$"
			return regexp.MustCompile(re).MatchString(action)
		})
	}
	for kind, actions := range azure.RemoverActions() {
		for _, a := range actions {
			if !matches(granted, a) || matches(denied, a) {
				t.Errorf("%s needs %s, which the reaper role does not grant", kind, a)
			}
		}
	}
	for _, a := range azure.ListActions() {
		if !matches(granted, a) {
			t.Errorf("the reaper's listing needs %s, which the reaper role does not grant", a)
		}
	}
}

func TestUnitProviderPassesTheReaperContract(t *testing.T) {
	rec := providertest.NewRecorded(t)
	p := newProvider(t, rec)
	cluster := arm("Microsoft.ContainerService/managedClusters/iw-lab-probe")
	owner := func(o string) string {
		return fmt.Sprintf(
			`[{"id":%q,"type":"Microsoft.ContainerService/managedClusters","location":"uksouth","tags":{"io.infraweave.lab.owner":%q}}]`,
			arm("Microsoft.ContainerService/managedClusters/"+o),
			o,
		)
	}
	probe := provider.Resource{Kind: "microsoft.containerservice/managedclusters", ID: cluster, Scope: region, Owner: providertest.Owner}
	arrange := func(t *testing.T, scene providertest.Scene) {
		t.Helper()
		switch scene {
		case providertest.OwnedSome:
			rec.Set(
				rule("az", 0, owner(providertest.Owner)[:len(owner(providertest.Owner))-1]+","+owner(providertest.OtherOwner)[1:], "", "resource", "list"),
				rule("az", 0, "[]", "", "group", "list"))
		case providertest.PresentNo:
			rec.Set(rule("az", 3, "", "(ResourceNotFound) gone", "resource show"))
		default:
			t.Fatalf("the reaper contract stages %s", scene)
		}
	}
	providertest.RunReaper(t, providertest.Subject{Provider: p, Identifiers: ids, Other: other, Probe: probe, Arrange: arrange})
}

// relyingParties are the resources credential-federation/azure creates for
// owner in the run group: its storage account, a container's reader and
// the account's writer assignments, and a token identity, whose federated
// credentials go with it.
type relyingParties struct {
	account, reader, writer, identity string
}

func relyingPartiesOf(owner string) relyingParties {
	account := arm("Microsoft.Storage/storageAccounts/iwfed" + journal.ShortID(owner))
	return relyingParties{
		account:  account,
		reader:   account + "/blobServices/default/containers/token/providers/Microsoft.Authorization/roleAssignments/0f1e2d3c-4b5a-4968-8778-695a4b3c2d1e",
		writer:   account + "/providers/Microsoft.Authorization/roleAssignments/1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d",
		identity: arm("Microsoft.ManagedIdentity/userAssignedIdentities/" + owner + "-fed-token"),
	}
}

// assignmentsJSON is az role assignment list's answer for ids.
func assignmentsJSON(ids ...string) string {
	entries := make([]string, len(ids))
	for i, id := range ids {
		entries[i] = fmt.Sprintf(`{"id":%q}`, id)
	}
	return "[" + strings.Join(entries, ",") + "]"
}

func TestUnitTheReaperDeletesAnOrphanedRunsRelyingPartiesInTheRunGroup(t *testing.T) {
	mine, theirs := relyingPartiesOf(reapOwner), relyingPartiesOf("iw-lab-fedcba9876543210")
	container := func(name string) string { return mine.account + "/blobServices/default/containers/" + name }
	gone := map[string]bool{}
	// idOf is the ID a command names after --ids.
	idOf := func(args string) string {
		f := strings.Fields(args)
		return f[slices.Index(f, "--ids")+1]
	}
	p, rec := scriptedReaper(t, func(args string) []providertest.Rule {
		switch {
		case strings.HasPrefix(args, "resource list"):
			return []providertest.Rule{rule("az", 0, fmt.Sprintf(
				`[{"id":%q,"type":"Microsoft.Storage/storageAccounts","location":"uksouth","tags":{"io.infraweave.lab.owner":%q,"io.infraweave.lab.expires-at":"2026-12-08T12:00:00Z"}},`+
					`{"id":%q,"type":"Microsoft.ManagedIdentity/userAssignedIdentities","location":"uksouth","tags":{"io.infraweave.lab.owner":%q}}]`,
				mine.account,
				reapOwner,
				mine.identity,
				reapOwner,
			), "", "resource list")}
		case strings.HasPrefix(args, "group list"):
			return []providertest.Rule{rule("az", 0, "[]", "", "group list")}
		case strings.HasPrefix(args, "network dns record-set list"):
			return []providertest.Rule{rule("az", 0, "[]", "", "record-set list")}
		case strings.HasPrefix(args, "identity federated-credential list"):
			return []providertest.Rule{rule("az", 0, "[]", "", "federated-credential list")}
		case strings.HasPrefix(args, "storage container-rm list"):
			return []providertest.Rule{rule("az", 0, assignmentsJSON(container("token"), container("worker-azure")), "", "container-rm list")}
		case strings.HasPrefix(args, "role assignment list"):
			// Each scope's own assignments: the writer on the account and the
			// reader on its container. One at the run group, which az lists for
			// no resource scope, would be another's.
			at := map[string]string{mine.account: assignmentsJSON(mine.writer), container("token"): assignmentsJSON(mine.reader), mine.identity: "[]"}
			f := strings.Fields(args)
			if answer, ok := at[f[slices.Index(f, "--scope")+1]]; ok {
				return []providertest.Rule{rule("az", 0, answer, "", "role assignment list")}
			}
			return []providertest.Rule{rule("az", 0, "[]", "", "role assignment list")}
		case strings.HasPrefix(args, "resource show"):
			if gone[idOf(args)] {
				return []providertest.Rule{rule("az", 3, "", "(ResourceNotFound) gone", "resource show")}
			}
			return []providertest.Rule{rule("az", 0, tagsOf(reapOwner), "", "resource show")}
		case strings.HasPrefix(args, "resource delete"), strings.HasPrefix(args, "role assignment delete"):
			gone[idOf(args)] = true
			return []providertest.Rule{rule("az", 0, "", "", "delete")}
		}
		return nil
	})
	listed, err := p.Owned(t.Context(), labIDs, reapOwner)
	if err != nil {
		t.Fatalf("Owned = %v", err)
	}
	want := []provider.Resource{
		{Kind: "microsoft.storage/storageaccounts", ID: mine.account, Scope: region, Owner: reapOwner, ExpiresAt: "2026-12-08T12:00:00Z"},
		{Kind: "microsoft.managedidentity/userassignedidentities", ID: mine.identity, Scope: region, Owner: reapOwner},
		{Kind: "microsoft.authorization/roleassignments", ID: mine.writer, Scope: region, Owner: reapOwner},
		{Kind: "microsoft.authorization/roleassignments", ID: mine.reader, Scope: region, Owner: reapOwner},
	}
	if !slices.Equal(listed, want) {
		t.Fatalf("Owned = %+v\nwant %+v", listed, want)
	}
	// A reap deletes kind by kind in DeletionOrder: the assignments, each
	// after reading its account's tags, before the account they sit on and
	// the identity they name, and then each tagged resource after reading
	// its own. The group is never touched.
	listing := len(rec.Commands())
	for _, kind := range p.DeletionOrder() {
		for _, r := range listed {
			if r.Kind == kind {
				if err := p.Delete(t.Context(), labIDs, r); err != nil {
					t.Errorf("Delete(%s) = %v", r.ID, err)
				}
			}
		}
	}
	show := func(id string) string {
		return az("resource show --ids " + id + " --subscription " + subscription + " --query tags --output json")
	}
	wantCommands := []string{
		show(mine.account),
		az("role assignment delete --ids " + mine.writer + " --subscription " + subscription + " --output json"),
		show(mine.account),
		az("role assignment delete --ids " + mine.reader + " --subscription " + subscription + " --output json"),
		show(mine.account),
		az("resource delete --ids " + mine.account + " --subscription " + subscription + " --output json"),
		show(mine.identity),
		az("resource delete --ids " + mine.identity + " --subscription " + subscription + " --output json"),
	}
	if got := rec.Commands()[listing:]; !slices.Equal(got, wantCommands) {
		t.Errorf("the reap's commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantCommands, "\n"))
	}
	if !gone[mine.account] || !gone[mine.identity] || gone[theirs.account] || gone[theirs.reader] {
		t.Errorf("the reap deleted %v, want exactly the owner's relying parties", gone)
	}
}

func TestUnitTheReaperNeverDeletesARelyingPartyWithoutTheOwnerLabel(t *testing.T) {
	mine := relyingPartiesOf(reapOwner)
	t.Run("an assignment on an account without the owner's tag is not listed", func(t *testing.T) {
		untagged := arm("Microsoft.Storage/storageAccounts/iwfeduntagged")
		p, rec := reaper(
			t,
			rule("az", 0, "[]", "", "network", "dns", "record-set", "list"),
			rule("az", 0, fmt.Sprintf(`[{"id":%q,"type":"Microsoft.Storage/storageAccounts","location":"uksouth","tags":{"io.infraweave.lab.owner":"iw-lab-fedcba9876543210"}},`+
				`{"id":%q,"type":"Microsoft.Storage/storageAccounts","location":"uksouth","tags":{"io.infraweave.lab.owner":""}}]`,
				mine.account, untagged), "", "resource", "list"),
			rule("az", 0, "[]", "", "group", "list"),
			rule("az", 0, assignmentsJSON(mine.reader, mine.writer, untagged+"/providers/Microsoft.Authorization/roleAssignments/3c4d5e6f-7a8b-4c9d-8e0f-1a2b3c4d5e6f"), "",
				"role", "assignment", "list"),
		)
		listed, err := p.Owned(t.Context(), labIDs, reapOwner)
		if err != nil || slices.ContainsFunc(listed, func(r provider.Resource) bool {
			return r.Kind == "microsoft.authorization/roleassignments" || r.ID == mine.account
		}) {
			t.Errorf("Owned = %+v, %v; want no assignment and not another owner's account", listed, err)
		}
		if deleted(rec.Commands()) {
			t.Errorf("listing ran %q", rec.Commands())
		}
	})
	t.Run("a relying party whose tags do not name the owner is refused", func(t *testing.T) {
		for _, r := range []provider.Resource{
			owned("microsoft.storage/storageaccounts", mine.account),
			owned("microsoft.managedidentity/userassignedidentities", mine.identity),
			owned("microsoft.authorization/roleassignments", mine.reader),
			owned("microsoft.authorization/roleassignments", mine.writer),
		} {
			for _, tags := range []string{"null", `{"io.infraweave.lab.workflow-run":"42"}`, tagsOf(""), tagsOf("iw-lab-fedcba9876543210")} {
				p, rec := reaper(t, rule("az", 0, tags, "", "resource", "show"))
				if err := p.Delete(t.Context(), labIDs, r); !errors.Is(err, azure.ErrRefused) || deleted(rec.Commands()) {
					t.Errorf("Delete(%s) with the tags %s = %v after %q, want ErrRefused and no delete", r.ID, tags, err, rec.Commands())
				}
			}
		}
	})
	t.Run("an assignment whose account is gone is refused", func(t *testing.T) {
		p, rec := reaper(t, rule("az", 3, "", "(ResourceNotFound) gone", "resource", "show"))
		if err := p.Delete(t.Context(), labIDs, owned("microsoft.authorization/roleassignments", mine.reader)); !errors.Is(err, azure.ErrRefused) || deleted(rec.Commands()) {
			t.Errorf("Delete of an assignment on a gone account = %v after %q, want ErrRefused and no delete", err, rec.Commands())
		}
	})
	t.Run("a relying party without a valid owner is refused before any command", func(t *testing.T) {
		for _, owner := range []string{"", "someone-else"} {
			for kind, id := range map[string]string{
				"microsoft.storage/storageaccounts":                mine.account,
				"microsoft.managedidentity/userassignedidentities": mine.identity,
				"microsoft.authorization/roleassignments":          mine.reader,
			} {
				p, rec := reaper(t)
				r := provider.Resource{Kind: kind, ID: id, Scope: region, Owner: owner}
				if err := p.Delete(t.Context(), labIDs, r); !errors.Is(err, azure.ErrRefused) || len(rec.Commands()) != 0 {
					t.Errorf("Delete(%s) owned by %q = %v after %q, want ErrRefused and no command", id, owner, err, rec.Commands())
				}
			}
		}
	})
}

func TestUnitAnOwnerSearchThatCannotListAnAccountsContainersFails(t *testing.T) {
	mine := relyingPartiesOf(reapOwner)
	p, _ := reaper(
		t,
		rule("az", 1, "", "AuthorizationFailed", "storage", "container-rm", "list"),
		rule("az", 0, fmt.Sprintf(`[{"id":%q,"type":"Microsoft.Storage/storageAccounts","location":"uksouth","tags":{"io.infraweave.lab.owner":%q}}]`, mine.account, reapOwner),
			"", "resource", "list"),
		rule("az", 0, "[]", "", "group", "list"),
	)
	// An assignment on a container not read is never known absent.
	if got, err := p.Owned(t.Context(), labIDs, reapOwner); !errors.Is(err, provider.ErrUnavailable) || got != nil {
		t.Errorf("Owned = %+v, %v; want nil and ErrUnavailable", got, err)
	}
}

func TestUnitAnOwnerSearchKeepsAResourceDeletedAfterItWasListed(t *testing.T) {
	zone := "/subscriptions/" + subscription + "/resourceGroups/" + group + "/providers/Microsoft.Network/privateDnsZones/db.example"
	p, _ := reaper(
		t,
		rule("az", 3, "", "ERROR: (ResourceNotFound) The Resource was not found.", "role", "assignment", "list"),
		rule("az", 0, fmt.Sprintf(`[{"id":%q,"type":"Microsoft.Network/privateDnsZones","location":"global","tags":{"io.infraweave.lab.owner":%q}}]`, zone, reapOwner),
			"", "resource", "list"),
		rule("az", 0, "[]", "", "group", "list"),
		rule("az", 0, "[]", "", "identity", "federated-credential", "list"),
		rule("az", 0, "[]", "", "network", "dns", "record-set", "list"),
	)
	// Listed still, so the readback reads again until the search drops it.
	got, err := p.Owned(t.Context(), labIDs, reapOwner)
	if err != nil || len(got) != 1 || got[0].ID != zone {
		t.Errorf("Owned = %+v, %v; want the zone alone", got, err)
	}
}
