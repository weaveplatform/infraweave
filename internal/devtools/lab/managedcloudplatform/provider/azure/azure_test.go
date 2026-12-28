package azure_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

const (
	tenant       = "3f1c2d4e-5a6b-4c7d-8e9f-0a1b2c3d4e5f"
	subscription = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	region       = "uksouth"
	group        = "iw-lab-rg"
)

var (
	ids = provider.Identifiers{
		azure.TenantKey: tenant, azure.SubscriptionKey: subscription, azure.LocationKey: region, azure.ResourceGroupKey: group,
	}
	other = provider.Identifiers{
		azure.TenantKey: "7b6a5948-3726-4150-9e8d-7c6b5a493827", azure.SubscriptionKey: "1c2d3e4f-5a6b-4789-8abc-def012345678",
		azure.LocationKey: "northeurope", azure.ResourceGroupKey: "other-rg",
	}
)

func rule(cli string, exit int, stdout, stderr string, match ...string) providertest.Rule {
	return providertest.Rule{CLI: cli, Match: match, Stdout: stdout, Stderr: stderr, Exit: exit}
}

func account(tenantID, id string) string {
	return fmt.Sprintf(`{"tenantId":%q,"id":%q}`, tenantID, id)
}

func notInAJob(t *testing.T) func() []string {
	t.Helper()
	return func() []string { return []string{"PATH=/bin", "HOME=/h"} }
}

func newProvider(t *testing.T, rec *providertest.Recorded) *azure.Provider {
	t.Helper()
	return &azure.Provider{Commands: rec, Environ: notInAJob(t), TokenDirectory: t.TempDir()}
}

func clusterARMID(name string) string {
	return "/subscriptions/" + subscription + "/resourceGroups/" + group + "/providers/Microsoft.ContainerService/managedClusters/" + name
}

func TestUnitProviderContract(t *testing.T) {
	rec := providertest.NewRecorded(t)
	p := newProvider(t, rec)
	owned := func(owner string) string {
		return fmt.Sprintf(
			`[{"id":%q,"type":"Microsoft.ContainerService/managedClusters","location":"uksouth","tags":{"io.infraweave.lab.owner":%q,"io.infraweave.lab.expires-at":"2026-12-08T12:00:00Z"}}]`,
			clusterARMID(owner),
			owner,
		)
	}
	probe := provider.Resource{Kind: "Microsoft.ContainerService/managedClusters", ID: clusterARMID("probe")}
	arrange := func(t *testing.T, scene providertest.Scene) {
		t.Helper()
		switch scene {
		case providertest.IdentityMatches:
			rec.Set(rule("az", 0, account(tenant, subscription), "", "account", "show"))
		case providertest.IdentityDiffers:
			rec.Set(rule("az", 0, account(other[azure.TenantKey], other[azure.SubscriptionKey]), "", "account", "show"))
		case providertest.QuotaKnown:
			rec.Set(
				rule(
					"az",
					0,
					`[{"name":{"value":"standardDSv5Family"},"limit":"10","currentValue":"1"},{"name":{"value":"cores"},"limit":"100","currentValue":"88"}]`,
					"",
					"vm",
					"list-usage",
				),
			)
		case providertest.ClusterAbsent:
			rec.Set(rule("az", 3, "", "(ResourceNotFound) The Resource was not found.", "aks", "show"))
		case providertest.ClusterNotReady:
			rec.Set(rule("az", 0, `{"provisioningState":"Creating","powerState":{"code":"Running"}}`, "", "aks", "show"))
		case providertest.ClusterReady:
			rec.Set(rule("az", 0, `{"provisioningState":"Succeeded","powerState":{"code":"Running"}}`, "", "aks", "show"))
		case providertest.ClusterUnavailable:
			rec.Set(rule("az", 1, "", "AuthorizationFailed", "aks", "show"))
		case providertest.OwnedNone:
			rec.Set(rule("az", 0, "[]", "", "resource", "list"), rule("az", 0, "[]", "", "group", "list"))
		case providertest.OwnedSome:
			rec.Set(
				rule("az", 0, owned(providertest.Owner)[:len(owned(providertest.Owner))-1]+","+owned(providertest.OtherOwner)[1:], "", "resource", "list"),
				rule("az", 0, "[]", "", "group", "list"))
		case providertest.OwnedUnavailable:
			rec.Set(rule("az", 1, "", "AuthorizationFailed", "resource", "list"))
		case providertest.PresentYes:
			rec.Set(rule("az", 0, "{}", "", "resource", "show"))
		case providertest.PresentNo:
			rec.Set(rule("az", 3, "", "(ResourceNotFound) gone", "resource", "show"))
		case providertest.PresentUnavailable:
			rec.Set(rule("az", 1, "", "AuthorizationFailed", "resource", "show"))
		}
	}
	providertest.Run(t, providertest.Subject{Provider: p, Identifiers: ids, Other: other, Probe: probe, Arrange: arrange})
}

func TestUnitNewRunsThroughTheCommandLine(t *testing.T) {
	t.Parallel()
	runner := command.Exec{}
	environ := func() []string { return []string{"PATH=/bin"} }
	red := &evidence.Redactor{}
	p := azure.New(provider.CLI{Commands: runner, Environ: environ, Redactor: red})
	if p.Commands != runner || p.Environ == nil || p.Environ()[0] != "PATH=/bin" || p.Redactor != red || p.ID() != "azure" {
		t.Errorf("New = %+v", p)
	}
}

func TestUnitNamesToolsAndKeys(t *testing.T) {
	p := &azure.Provider{}
	if p.ID() != "azure" || p.TerraformName() != "azure" {
		t.Errorf("ID, TerraformName = %q, %q", p.ID(), p.TerraformName())
	}
	if want := []string{"az", "kubectl", "kubelogin"}; !slices.Equal(p.Tools(), want) {
		t.Errorf("Tools = %v, want %v", p.Tools(), want)
	}
	withZone := provider.Identifiers{azure.DNSZoneNameKey: "zone.example.org", azure.DNSZoneResourceGroup: "dns-rg"}
	for k, v := range ids {
		withZone[k] = v
	}
	if err := provider.CheckIdentifiers(p.IdentifierKeys(), withZone); err != nil {
		t.Errorf("CheckIdentifiers with the optional DNS zone = %v", err)
	}
	upper := provider.Identifiers{}
	for k, v := range ids {
		upper[k] = v
	}
	upper[azure.SubscriptionKey] = strings.ToUpper(subscription)
	if err := provider.CheckIdentifiers(p.IdentifierKeys(), upper); err == nil {
		t.Error("CheckIdentifiers accepts an uppercase subscription")
	}
}

func TestUnitClusterCredentialAsksKubeloginForAnEntraIDToken(t *testing.T) {
	p := newProvider(t, providertest.NewRecorded(t))
	cred := p.ClusterCredential(ids, "run-workers")
	want := []string{"get-token", "--login", "azurecli", "--server-id", azure.AKSServerID}
	if cred.Command != "kubelogin" || !slices.Equal(cred.Args, want) || cred.ProvideClusterInfo {
		t.Errorf("ClusterCredential = %+v, want kubelogin %v", cred, want)
	}
	// The kubeconfig kubectl reads holds the command and no token, and
	// names no account.
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := kube.WriteKubeconfig(path, kube.Cluster{Endpoint: "https://aks.example:443", CACertificate: "ca"}, cred); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) //nolint:forbidigo // the kubeconfig this test just wrote
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Users []struct {
			User map[string]json.RawMessage `json:"user"`
		} `json:"users"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Users) != 1 || len(doc.Users[0].User) != 1 || doc.Users[0].User["exec"] == nil {
		t.Errorf("the kubeconfig's user = %v, want only an exec plugin", doc.Users)
	}
	for _, secret := range []string{subscription, tenant, `"token"`} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the kubeconfig holds %q", secret)
		}
	}
}

func TestUnitClusterCredentialUsesWorkloadIdentityInAJob(t *testing.T) {
	p := newProvider(t, providertest.NewRecorded(t))
	p.Environ = jobEnvironment("http://127.0.0.1:1/token?api-version=2.0")
	if args := p.ClusterCredential(ids, "c").Args; args[2] != "workloadidentity" {
		t.Errorf("ClusterCredential args = %v, want the workloadidentity login", args)
	}
	p.Environ = func() []string {
		return []string{ciidentity.RequestURLVariable + "=http://x/t?a=b", ciidentity.RequestTokenVariable + "=r"}
	}
	if args := p.ClusterCredential(ids, "c").Args; args[2] != "azurecli" {
		t.Errorf("ClusterCredential args = %v, want azurecli without a client and tenant", args)
	}
}

func TestUnitClusterIsNamedBySubscriptionGroupAndName(t *testing.T) {
	rec := providertest.NewRecorded(t, rule("az", 3, "", "(ResourceGroupNotFound) no group", "aks", "show"))
	p := newProvider(t, rec)
	state, err := p.Cluster(t.Context(), ids, "run-workers")
	if err != nil || state != provider.ClusterAbsent {
		t.Fatalf("Cluster = %v, %v; want absent", state, err)
	}
	want := "az aks show --subscription " + subscription + " --resource-group " + group + " --name run-workers --output json"
	if got := rec.Commands(); !slices.Equal(got, []string{want}) {
		t.Errorf("commands = %q, want %q", got, want)
	}
	if id := p.ClusterID(ids, "run-workers"); id != clusterARMID("run-workers") {
		t.Errorf("ClusterID = %q", id)
	}
}

func TestUnitClusterReadbackRefusesMalformedAnswers(t *testing.T) {
	p := newProvider(t, providertest.NewRecorded(t, rule("az", 0, "not json", "", "aks", "show")))
	if _, err := p.Cluster(t.Context(), ids, "c"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Cluster of a malformed answer = %v, want ErrUnavailable", err)
	}
	if _, err := p.Cluster(t.Context(), provider.Identifiers{}, "c"); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Cluster without identifiers = %v, want ErrIdentifiers", err)
	}
}

func TestUnitDeclaredVCPUsMultipliesNodeCountsBySKUCores(t *testing.T) {
	sku := func(name, cores string) string {
		return fmt.Sprintf(`[{"name":%q,"capabilities":[{"name":"MemoryGB","value":"8"},{"name":"vCPUs","value":%q}]}]`, name, cores)
	}
	rec := providertest.NewRecorded(t,
		rule("az", 0, sku("Standard_D2s_v5", "2"), "", "list-skus", "--size Standard_D2s_v5"),
		rule("az", 0, sku("Standard_D4s_v5", "4"), "", "list-skus", "--size Standard_D4s_v5"))
	p := newProvider(t, rec)
	pools := `{"node_pools":{"system":{"vm_size":"Standard_D2s_v5","node_count":3},"workers":{"vm_size":"Standard_D4s_v5","min_count":1,"max_count":4}}}`
	var cluster map[string]json.RawMessage
	if err := json.Unmarshal([]byte(pools), &cluster); err != nil {
		t.Fatal(err)
	}
	n, declared, err := p.DeclaredVCPUs(t.Context(), ids, cluster)
	if err != nil || !declared || n != 3*2+4*4 {
		t.Fatalf("DeclaredVCPUs = %d, %t, %v; want 22, true", n, declared, err)
	}
	want := "az vm list-skus --location " + region + " --subscription " + subscription +
		" --resource-type virtualMachines --size Standard_D2s_v5 --output json"
	if got := rec.Commands(); len(got) != 2 || got[0] != want {
		t.Errorf("commands = %q, want two with %q first", got, want)
	}
}

func TestUnitDeclaredVCPUsReadsNodePoolsFromTheClusterInputs(t *testing.T) {
	inputs := `{"cluster":{"mode":"create","name":"c","kubernetes_version":"1.35"},"caller":{"principal_type":"ServicePrincipal"},
		"node_pools":{"system":{"vm_size":"Standard_D2s_v5","node_count":2},
		"workers":{"name":"workers","vm_size":"Standard_D4s_v5","min_count":1,"max_count":3,"os_disk_size_gb":128}}}`
	var cluster map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inputs), &cluster); err != nil {
		t.Fatal(err)
	}
	sku := func(name, cores string) string {
		return fmt.Sprintf(`[{"name":%q,"capabilities":[{"name":"vCPUs","value":%q}]}]`, name, cores)
	}
	p := newProvider(t, providertest.NewRecorded(t,
		rule("az", 0, sku("Standard_D2s_v5", "2"), "", "list-skus", "--size Standard_D2s_v5"),
		rule("az", 0, sku("Standard_D4s_v5", "4"), "", "list-skus", "--size Standard_D4s_v5")))
	n, declared, err := p.DeclaredVCPUs(t.Context(), ids, cluster)
	if err != nil || !declared || n != 2*2+3*4 {
		t.Errorf("DeclaredVCPUs = %d, %t, %v; want 16, true", n, declared, err)
	}
}

func TestUnitDeclaredVCPUsAsksOnceForASizeBothPoolsUse(t *testing.T) {
	rec := providertest.NewRecorded(t, rule("az", 0, `[{"name":"Standard_D2s_v5","capabilities":[{"name":"vCPUs","value":"2"}]}]`, "", "list-skus"))
	p := newProvider(t, rec)
	cluster := map[string]json.RawMessage{"node_pools": json.RawMessage(
		`{"system":{"vm_size":"Standard_D2s_v5","node_count":1},"workers":{"vm_size":"Standard_D2s_v5","max_count":2}}`)}
	n, declared, err := p.DeclaredVCPUs(t.Context(), ids, cluster)
	if err != nil || !declared || n != 6 || len(rec.Commands()) != 1 {
		t.Errorf("DeclaredVCPUs = %d, %t, %v after %d commands; want 6, true, one command", n, declared, err, len(rec.Commands()))
	}
}

func TestUnitDeclaredVCPUsDeclaresNothingWithoutNodePools(t *testing.T) {
	p := newProvider(t, providertest.NewRecorded(t))
	n, declared, err := p.DeclaredVCPUs(t.Context(), ids, map[string]json.RawMessage{"name": json.RawMessage(`"c"`)})
	if err != nil || declared || n != 0 {
		t.Errorf("DeclaredVCPUs = %d, %t, %v; want 0, false, nil", n, declared, err)
	}
}

func TestUnitDeclaredVCPUsRefusesWhatItCannotCount(t *testing.T) {
	good := `[{"name":"Standard_D2s_v5","capabilities":[{"name":"vCPUs","value":"2"}]}]`
	tests := []struct {
		name    string
		pools   string
		answer  string
		exit    int
		wantErr error
	}{
		{"malformed pools", `[]`, good, 0, nil},
		{"a negative count", `{"system":{"vm_size":"Standard_D2s_v5","node_count":-1},"workers":{"vm_size":"Standard_D2s_v5","max_count":1}}`, good, 0, nil},
		{"a malformed size", `{"system":{"vm_size":"a b","node_count":1},"workers":{"vm_size":"Standard_D2s_v5","max_count":1}}`, good, 0, nil},
		{
			"a size the region does not list",
			`{"system":{"vm_size":"Standard_X","node_count":1},"workers":{"vm_size":"Standard_X","max_count":1}}`,
			`[]`,
			0,
			provider.ErrUnavailable,
		},
		{
			"a vCPU count that is not a number",
			`{"system":{"vm_size":"Standard_D2s_v5","node_count":1},"workers":{"vm_size":"Standard_D2s_v5","max_count":1}}`,
			`[{"name":"Standard_D2s_v5","capabilities":[{"name":"vCPUs","value":"many"}]}]`,
			0,
			provider.ErrUnavailable,
		},
		{"a refused listing", `{"system":{"vm_size":"Standard_D2s_v5","node_count":1},"workers":{"vm_size":"Standard_D2s_v5","max_count":1}}`, ``, 1, provider.ErrUnavailable},
		{
			"a workers size the region does not list",
			`{"system":{"vm_size":"Standard_D2s_v5","node_count":1},"workers":{"vm_size":"Standard_Y","max_count":1}}`,
			good,
			0,
			provider.ErrUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProvider(t, providertest.NewRecorded(t, rule("az", tt.exit, tt.answer, "AuthorizationFailed", "list-skus")))
			_, declared, err := p.DeclaredVCPUs(t.Context(), ids, map[string]json.RawMessage{"node_pools": json.RawMessage(tt.pools)})
			if err == nil || declared || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Errorf("DeclaredVCPUs = %t, %v; want an error and nothing declared", declared, err)
			}
		})
	}
	p := newProvider(t, providertest.NewRecorded(t))
	if _, _, err := p.DeclaredVCPUs(
		t.Context(),
		provider.Identifiers{},
		map[string]json.RawMessage{"node_pools": json.RawMessage(`{}`)},
	); !errors.Is(
		err,
		provider.ErrIdentifiers,
	) {
		t.Errorf("DeclaredVCPUs without identifiers = %v, want ErrIdentifiers", err)
	}
}

func TestUnitRunningVCPUsSumsScaleSetsOfTheOwner(t *testing.T) {
	rec := providertest.NewRecorded(
		t,
		rule(
			"az",
			0,
			`[{"sku":{"name":"Standard_D2s_v5","capacity":3}},{"sku":{"name":"Standard_D4s_v5","capacity":"2"}},{"sku":{"name":"Standard_D2s_v5","capacity":1}}]`,
			"",
			"vmss",
			"list",
		),
		rule("az", 0, `[{"name":"Standard_D2s_v5","capabilities":[{"name":"vCPUs","value":"2"}]}]`, "", "--size Standard_D2s_v5"),
		rule("az", 0, `[{"name":"Standard_D4s_v5","capabilities":[{"name":"vCPUs","value":"4"}]}]`, "", "--size Standard_D4s_v5"),
	)
	p := newProvider(t, rec)
	n, err := p.RunningVCPUs(t.Context(), ids, "iw-lab-owner")
	if err != nil || n != 3*2+2*4+1*2 {
		t.Fatalf("RunningVCPUs = %d, %v; want 16", n, err)
	}
	want := "az vmss list --subscription " + subscription + ` --query [?tags."io.infraweave.lab.owner"=='iw-lab-owner'] --output json`
	if got := rec.Commands(); got[0] != want {
		t.Errorf("first command = %q, want %q", got[0], want)
	}
	if len(rec.Commands()) != 3 {
		t.Errorf("commands = %q, want one listing per distinct size", rec.Commands())
	}
}

func TestUnitRunningVCPUsRefusesWhatItCannotRead(t *testing.T) {
	p := newProvider(t, providertest.NewRecorded(t, rule("az", 1, "", "AuthorizationFailed", "vmss")))
	if _, err := p.RunningVCPUs(t.Context(), ids, "iw-lab-owner"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("RunningVCPUs of a refused listing = %v, want ErrUnavailable", err)
	}
	if _, err := p.RunningVCPUs(t.Context(), ids, "o' || true"); err == nil {
		t.Error("RunningVCPUs accepts an owner that is not a tag value")
	}
	if _, err := p.RunningVCPUs(t.Context(), provider.Identifiers{}, "o"); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("RunningVCPUs without identifiers = %v, want ErrIdentifiers", err)
	}
	p = newProvider(t, providertest.NewRecorded(t,
		rule("az", 0, `[{"sku":{"name":"Standard_Z","capacity":1}}]`, "", "vmss"), rule("az", 0, `[]`, "", "list-skus")))
	if _, err := p.RunningVCPUs(t.Context(), ids, "o"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("RunningVCPUs of an unlisted size = %v, want ErrUnavailable", err)
	}
}

func TestUnitAvailableVCPUsRefusesAnUnreadableQuota(t *testing.T) {
	for name, answer := range map[string]string{
		"no cores entry":   `[{"name":{"value":"other"},"limit":1,"currentValue":0}]`,
		"two cores":        `[{"name":{"value":"cores"},"limit":1,"currentValue":0},{"name":{"value":"cores"},"limit":2,"currentValue":0}]`,
		"a limit of words": `[{"name":{"value":"cores"},"limit":"many","currentValue":0}]`,
	} {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t, providertest.NewRecorded(t, rule("az", 0, answer, "", "list-usage")))
			if _, err := p.AvailableVCPUs(t.Context(), ids); !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("AvailableVCPUs = %v, want ErrUnavailable", err)
			}
		})
	}
	p := newProvider(t, providertest.NewRecorded(t, rule("az", 0, `[{"name":{"value":"cores"},"limit":4,"currentValue":9}]`, "", "list-usage")))
	if n, err := p.AvailableVCPUs(t.Context(), ids); err != nil || n != 0 {
		t.Errorf("AvailableVCPUs of an exhausted quota = %d, %v; want 0", n, err)
	}
	if _, err := p.AvailableVCPUs(t.Context(), provider.Identifiers{}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("AvailableVCPUs without identifiers = %v, want ErrIdentifiers", err)
	}
}

func TestUnitVerifyIdentityNeedsAnAnswerAndValidIdentifiers(t *testing.T) {
	p := newProvider(t, providertest.NewRecorded(t, rule("az", 1, "", "Please run 'az login'", "account", "show")))
	if err := p.VerifyIdentity(t.Context(), ids); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("VerifyIdentity without a sign-in = %v, want ErrUnavailable", err)
	}
	if err := p.VerifyIdentity(t.Context(), provider.Identifiers{}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("VerifyIdentity without identifiers = %v, want ErrIdentifiers", err)
	}
	p = newProvider(t, providertest.NewRecorded(t, rule("az", 0, account(tenant, "1c2d3e4f-5a6b-4789-8abc-def012345678"), "", "account", "show")))
	err := p.VerifyIdentity(t.Context(), ids)
	if !errors.Is(err, azure.ErrIdentity) || strings.Contains(err.Error(), subscription) {
		t.Errorf("VerifyIdentity of another subscription = %v, want ErrIdentity naming no ID", err)
	}
}

func TestUnitOwnedListsResourcesAndGroupsByTag(t *testing.T) {
	groupID := "/subscriptions/" + subscription + "/resourceGroups/iw-nodes"
	rec := providertest.NewRecorded(
		t,
		rule(
			"az",
			0,
			fmt.Sprintf(
				`[{"id":%q,"type":"Microsoft.Network/virtualNetworks","location":"uksouth","tags":{"io.infraweave.lab.owner":"o","io.infraweave.lab.workflow-run":"42","io.infraweave.lab.expires-at":"2026-12-08T12:00:00Z"}}]`,
				clusterARMID("v"),
			),
			"",
			"resource",
			"list",
		),
		rule(
			"az",
			0,
			fmt.Sprintf(`[{"id":%q,"location":"uksouth","tags":{"io.infraweave.lab.owner":"o"}},{"id":"/x","tags":{"io.infraweave.lab.owner":"stranger"}}]`, groupID),
			"",
			"group",
			"list",
		),
	)
	p := newProvider(t, rec)
	got, err := p.Owned(t.Context(), ids, "o")
	want := []provider.Resource{
		{Kind: "microsoft.network/virtualnetworks", ID: clusterARMID("v"), Scope: "uksouth", Owner: "o", ExpiresAt: "2026-12-08T12:00:00Z", WorkflowRun: "42"},
		{Kind: "resources:group", ID: groupID, Scope: "uksouth", Owner: "o"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Owned = %+v, %v; want %+v", got, err, want)
	}
	for i, tail := range []string{
		"az resource list --subscription " + subscription + " --tag io.infraweave.lab.owner=o --output json",
		"az group list --subscription " + subscription + " --tag io.infraweave.lab.owner=o --output json",
	} {
		if rec.Commands()[i] != tail {
			t.Errorf("command %d = %q, want %q", i, rec.Commands()[i], tail)
		}
	}
	p = newProvider(t, providertest.NewRecorded(t, rule("az", 0, "[]", "", "resource", "list"), rule("az", 1, "", "AuthorizationFailed", "group", "list")))
	if got, err := p.Owned(t.Context(), ids, "o"); !errors.Is(err, provider.ErrUnavailable) || got != nil {
		t.Errorf("Owned with a refused group listing = %v, %v; want nil and ErrUnavailable", got, err)
	}
	if _, err := p.Owned(t.Context(), provider.Identifiers{}, "o"); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Owned without identifiers = %v, want ErrIdentifiers", err)
	}
}

func TestUnitPresentReadsAGroupByName(t *testing.T) {
	groupID := "/subscriptions/" + subscription + "/resourceGroups/iw-nodes"
	for answer, want := range map[string]bool{"true\n": true, "false\n": false} {
		rec := providertest.NewRecorded(t, rule("az", 0, answer, "", "group", "exists"))
		p := newProvider(t, rec)
		got, err := p.Present(t.Context(), ids, provider.Resource{Kind: "resources:group", ID: groupID})
		if err != nil || got != want {
			t.Errorf("Present of a group answered %q = %t, %v; want %t", answer, got, err, want)
		}
		if c := rec.Commands(); len(c) != 1 || c[0] != "az group exists --name iw-nodes --subscription "+subscription+" --output json" {
			t.Errorf("commands = %q", c)
		}
	}
	p := newProvider(t, providertest.NewRecorded(t, rule("az", 1, "", "AuthorizationFailed", "group", "exists")))
	if _, err := p.Present(t.Context(), ids, provider.Resource{Kind: "resources:group", ID: groupID}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Present of a refused group = %v, want ErrUnavailable", err)
	}
}

func TestUnitPresentRefusesAnIDOutsideTheSubscription(t *testing.T) {
	p := newProvider(t, providertest.NewRecorded(t))
	for _, id := range []string{"", "arn:aws:eks", "/subscriptions/" + other[azure.SubscriptionKey] + "/resourceGroups/g/providers/x/y/z"} {
		_, err := p.Present(t.Context(), ids, provider.Resource{Kind: "x", ID: id})
		if err == nil || strings.Contains(err.Error(), other[azure.SubscriptionKey]) {
			t.Errorf("Present of %q = %v, want an error naming no ID", id, err)
		}
	}
	if _, err := p.Present(t.Context(), provider.Identifiers{}, provider.Resource{}); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Present without identifiers = %v, want ErrIdentifiers", err)
	}
}

func TestUnitEnvironmentNamesTheTokenFileAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	p := &azure.Provider{TokenDirectory: dir}
	got := p.Environment([]string{"PATH=/bin", "ARM_USE_OIDC=true", "AZURE_FEDERATED_TOKEN_FILE=/stale", "ARM_CLIENT_ID=c"})
	want := []string{"PATH=/bin", "ARM_USE_OIDC=true", "ARM_CLIENT_ID=c", "AZURE_FEDERATED_TOKEN_FILE=" + filepath.Join(dir, "federated-token")}
	if !slices.Equal(got, want) {
		t.Errorf("Environment = %q, want %q", got, want)
	}
}

func TestUnitEnvironmentMakesAPrivateTokenDirectoryOnce(t *testing.T) {
	setTempDir(t, t.TempDir())
	p := &azure.Provider{}
	first := p.Environment(nil)
	second := p.Environment(nil)
	if len(first) != 1 || !slices.Equal(first, second) {
		t.Fatalf("Environment = %q then %q, want the one same token file", first, second)
	}
	dir := filepath.Dir(strings.TrimPrefix(first[0], "AZURE_FEDERATED_TOKEN_FILE="))
	if info, err := os.Stat(dir); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Errorf("token directory = %v, %v; want mode 0700", info, err)
	}
}

// issuer is GitHub's token endpoint: each request is answered with a
// token of its own.
type issuer struct {
	mu        sync.Mutex
	audiences []string
	status    int
}

func (i *issuer) serve(t *testing.T) string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/token", func(w http.ResponseWriter, req *http.Request) {
		i.mu.Lock()
		i.audiences = append(i.audiences, req.URL.Query().Get("audience"))
		n := len(i.audiences)
		i.mu.Unlock()
		if i.status != 0 {
			w.WriteHeader(i.status)
			return
		}
		_, _ = fmt.Fprintf(w, `{"value":"federated-token-%d"}`, n)
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return s.URL + "/token?api-version=2.0"
}

func jobEnvironment(endpoint string) func() []string {
	return func() []string {
		return []string{
			"PATH=/bin", ciidentity.RequestURLVariable + "=" + endpoint, ciidentity.RequestTokenVariable + "=request-token",
			"AZURE_CLIENT_ID=client-1", "AZURE_TENANT_ID=" + tenant,
		}
	}
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func jobProvider(t *testing.T, rec *providertest.Recorded, i *issuer) (*azure.Provider, *clock) {
	t.Helper()
	c := &clock{now: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
	return &azure.Provider{Commands: rec, Environ: jobEnvironment(i.serve(t)), TokenDirectory: t.TempDir(), Now: c.Now}, c
}

func TestUnitRefreshSignsInAgainAfterHalfAnHour(t *testing.T) {
	rec := providertest.NewRecorded(t, rule("az", 0, "", "", "login"))
	i := &issuer{}
	p, c := jobProvider(t, rec, i)
	file := strings.TrimPrefix(p.Environment(nil)[0], "AZURE_FEDERATED_TOKEN_FILE=")
	refresh := func(after time.Duration) {
		t.Helper()
		c.now = c.now.Add(after)
		if err := p.Refresh(t.Context()); err != nil {
			t.Fatalf("Refresh = %v", err)
		}
	}
	refresh(0)
	refresh(29 * time.Minute)
	if got := len(rec.Commands()); got != 1 {
		t.Fatalf("%d sign-ins within half an hour, want 1", got)
	}
	// Every refresh renews the file kubelogin reads, sign-in or not.
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "federated-token-2" { //nolint:forbidigo // the token file the provider just wrote
		t.Errorf("token file = %q, %v; want the second token", raw, err)
	}
	refresh(2 * time.Minute)
	commands := rec.Commands()
	if len(commands) != 2 {
		t.Fatalf("%d sign-ins after 31 minutes, want 2", len(commands))
	}
	want := "az login --service-principal --username client-1 --tenant " + tenant + " --federated-token federated-token-3 --output none"
	if commands[1] != want {
		t.Errorf("sign-in = %q, want %q", commands[1], want)
	}
	for _, a := range i.audiences {
		if a != azure.FederatedAudience {
			t.Errorf("token audience = %q, want %q", a, azure.FederatedAudience)
		}
	}
	if info, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("token file = %v, %v; want mode 0600", info, err)
	}
}

// spy records each command's label, which is what an error and a
// heartbeat name the command by.
type spy struct {
	inner  command.Runner
	mu     sync.Mutex
	labels []string
}

func (s *spy) Start(spec command.Spec) (command.Process, error) {
	s.mu.Lock()
	s.labels = append(s.labels, spec.Label)
	s.mu.Unlock()
	return s.inner.Start(spec)
}

func TestUnitRefreshNeverLogsTheFederatedToken(t *testing.T) {
	const token = "federated-token-1"
	rec := providertest.NewRecorded(t, rule("az", 1, "", "AADSTS70021 assertion "+token+" is not trusted", "login"))
	s := &spy{inner: rec}
	i := &issuer{}
	p, _ := jobProvider(t, rec, i)
	p.Commands = s
	err := p.Refresh(t.Context())
	if err == nil {
		t.Fatal("Refresh of a refused sign-in succeeds")
	}
	if strings.Contains(err.Error(), token) {
		t.Errorf("the error names the token: %v", err)
	}
	if !strings.Contains(err.Error(), "AADSTS70021") {
		t.Errorf("the error = %v, want the CLI's own code kept", err)
	}
	for _, l := range s.labels {
		if strings.Contains(l, token) || strings.Contains(l, "client-1") {
			t.Errorf("the command's label names an argument: %q", l)
		}
	}
	var redactor evidence.Redactor
	redactor.Secret("client-1", "[client]")
	p.Redactor = &redactor
	if err := p.Refresh(t.Context()); err == nil || strings.Contains(err.Error(), "client-1") || strings.Contains(err.Error(), "federated-token-2") {
		t.Errorf("Refresh with a redactor = %v, want an error naming neither the token nor the redacted client", err)
	}
}

func TestUnitRefreshRetriesAFailedSignInOnTheNextCall(t *testing.T) {
	rec := providertest.NewRecorded(t, rule("az", 1, "", "AADSTS700024", "login"))
	i := &issuer{}
	p, _ := jobProvider(t, rec, i)
	_ = p.Refresh(t.Context())
	_ = p.Refresh(t.Context())
	if got := len(rec.Commands()); got != 2 {
		t.Errorf("%d sign-ins after two failed refreshes, want 2", got)
	}
}

func TestUnitRefreshDoesNothingOutsideAJob(t *testing.T) {
	rec := providertest.NewRecorded(t)
	dir := t.TempDir()
	environments := map[string]func() []string{
		"no token endpoint": notInAJob(t),
		"no client": func() []string {
			return []string{ciidentity.RequestURLVariable + "=http://127.0.0.1:1/t?a=b", ciidentity.RequestTokenVariable + "=r", "AZURE_TENANT_ID=" + tenant}
		},
		"no tenant": func() []string {
			return []string{ciidentity.RequestURLVariable + "=http://127.0.0.1:1/t?a=b", ciidentity.RequestTokenVariable + "=r", "AZURE_CLIENT_ID=c"}
		},
	}
	for name, environ := range environments {
		t.Run(name, func(t *testing.T) {
			p := &azure.Provider{Commands: rec, Environ: environ, TokenDirectory: dir}
			if err := p.Refresh(t.Context()); err != nil {
				t.Errorf("Refresh = %v", err)
			}
		})
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || len(rec.Commands()) != 0 {
		t.Errorf("Refresh wrote %v (%v) and ran %q, want nothing", entries, err, rec.Commands())
	}
}

func TestUnitRefreshFailsWhenTheTokenCannotBeIssuedOrStored(t *testing.T) {
	rec := providertest.NewRecorded(t)
	p, _ := jobProvider(t, rec, &issuer{status: http.StatusBadGateway})
	if err := p.Refresh(t.Context()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Refresh with a refusing endpoint = %v, want ErrUnavailable", err)
	}
	p, _ = jobProvider(t, rec, &issuer{})
	p.TokenDirectory = filepath.Join(t.TempDir(), "missing")
	if err := p.Refresh(t.Context()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Refresh into a missing directory = %v, want ErrUnavailable", err)
	}
	if len(rec.Commands()) != 0 {
		t.Errorf("commands = %q, want none before a token is stored", rec.Commands())
	}
}

func TestUnitRefreshFailsWhenNoTokenDirectoryCanBeMade(t *testing.T) {
	setTempDir(t, filepath.Join(t.TempDir(), "missing"))
	i := &issuer{}
	p := &azure.Provider{Environ: jobEnvironment(i.serve(t))}
	if err := p.Refresh(t.Context()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Refresh without a token directory = %v, want ErrUnavailable", err)
	}
	if env := p.Environment([]string{"A=b"}); !slices.Equal(env, []string{"A=b"}) {
		t.Errorf("Environment = %q, want base alone without a token directory", env)
	}
}

func TestUnitAKSServerIDIsOneConstant(t *testing.T) {
	if azure.AKSServerID != "6dae42f8-4368-4678-94ff-3960e28e3630" {
		t.Errorf("AKSServerID = %q", azure.AKSServerID)
	}
}

// setTempDir points os.TempDir at dir: TMPDIR on Unix, TMP and TEMP on
// Windows.
func setTempDir(t *testing.T, dir string) {
	t.Helper()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, dir)
	}
}

// FamilyQuota sums what the pools declare in each size's family, at the
// workers pool's largest count, and compares it with that family's
// regional headroom: a family short of it is a *FamilyQuotaError naming
// the family, the headroom and the declared vCPUs.
func TestUnitFamilyQuotaComparesEachFamilysHeadroomWithThePools(t *testing.T) {
	sku := func(name, family, cores string) string {
		return fmt.Sprintf(`[{"name":%q,"family":%q,"capabilities":[{"name":"vCPUs","value":%q}]}]`, name, family, cores)
	}
	usage := func(limit, used string) string {
		return `[{"name":{"value":"cores"},"limit":"100","currentValue":"0"},` +
			`{"name":{"value":"standardDDSv5Family"},"limit":"` + limit + `","currentValue":"` + used + `"}]`
	}
	cluster := map[string]json.RawMessage{"node_pools": json.RawMessage(
		`{"system":{"vm_size":"Standard_D2ds_v5","node_count":2},"workers":{"vm_size":"Standard_D4ds_v5","min_count":1,"max_count":3}}`)}
	for _, tc := range []struct {
		limit, used string
		want        *azure.FamilyQuotaError
	}{
		{"0", "0", &azure.FamilyQuotaError{Family: "standardDDSv5Family", Headroom: 0, Declared: 16}},
		{"20", "6", &azure.FamilyQuotaError{Family: "standardDDSv5Family", Headroom: 14, Declared: 16}},
		{"20", "4", nil},
	} {
		p := newProvider(t, providertest.NewRecorded(t,
			rule("az", 0, sku("Standard_D2ds_v5", "standardDDSv5Family", "2"), "", "list-skus", "--size Standard_D2ds_v5"),
			rule("az", 0, sku("Standard_D4ds_v5", "standardDDSv5Family", "4"), "", "list-skus", "--size Standard_D4ds_v5"),
			rule("az", 0, usage(tc.limit, tc.used), "", "vm", "list-usage")))
		err := p.FamilyQuota(t.Context(), ids, cluster)
		var short *azure.FamilyQuotaError
		switch {
		case tc.want == nil && err != nil:
			t.Errorf("limit %s used %s: FamilyQuota = %v, want nil", tc.limit, tc.used, err)
		case tc.want != nil && (!errors.As(err, &short) || *short != *tc.want):
			t.Errorf("limit %s used %s: FamilyQuota = %v, want %v", tc.limit, tc.used, err, tc.want)
		}
	}
	if got := (&azure.FamilyQuotaError{Family: "standardDDSv5Family", Headroom: 0, Declared: 16}).Error(); got !=
		"the standardDDSv5Family vCPU quota headroom is 0, below the 16 vCPUs the node pools declare in it" {
		t.Errorf("the error reads %q", got)
	}
}

// A family the region reports no quota for, a size the region lists no
// family for, and a list-usage that fails are unavailable; a cluster
// output without node_pools has nothing to check.
func TestUnitFamilyQuotaRefusesWhatItCannotRead(t *testing.T) {
	cluster := map[string]json.RawMessage{"node_pools": json.RawMessage(
		`{"system":{"vm_size":"Standard_D2ds_v5","node_count":1},"workers":{"vm_size":"Standard_D2ds_v5","max_count":1}}`)}
	withFamily := `[{"name":"Standard_D2ds_v5","family":"standardDDSv5Family","capabilities":[{"name":"vCPUs","value":"2"}]}]`
	for name, rules := range map[string][]providertest.Rule{
		"no such family quota": {rule("az", 0, withFamily, "", "list-skus"), rule("az", 0, `[{"name":{"value":"cores"},"limit":"9","currentValue":"0"}]`, "", "list-usage")},
		"no family":            {rule("az", 0, `[{"name":"Standard_D2ds_v5","capabilities":[{"name":"vCPUs","value":"2"}]}]`, "", "list-skus")},
		"list-usage fails":     {rule("az", 0, withFamily, "", "list-skus"), rule("az", 1, "", "AuthorizationFailed", "list-usage")},
		"list-skus fails":      {rule("az", 1, "", "AuthorizationFailed", "list-skus")},
	} {
		p := newProvider(t, providertest.NewRecorded(t, rules...))
		if err := p.FamilyQuota(t.Context(), ids, cluster); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("%s: FamilyQuota = %v, want ErrUnavailable", name, err)
		}
	}
	p := newProvider(t, providertest.NewRecorded(t))
	if err := p.FamilyQuota(t.Context(), ids, map[string]json.RawMessage{}); err != nil {
		t.Errorf("FamilyQuota without node_pools = %v", err)
	}
	if err := p.FamilyQuota(t.Context(), ids, map[string]json.RawMessage{"node_pools": json.RawMessage(`[`)}); !errors.Is(err, azure.ErrMalformed) {
		t.Errorf("FamilyQuota of malformed node_pools = %v", err)
	}
}

// expiring answers the first answered command with Entra ID's refusal of
// an expired sign-in, and the rest with rec.
type expiring struct {
	rec     *providertest.Recorded
	refused command.Runner
	match   string
	mu      sync.Mutex
	done    bool
}

func (e *expiring) Start(spec command.Spec) (command.Process, error) {
	e.mu.Lock()
	refuse := !e.done && strings.HasPrefix(strings.Join(spec.Args, " "), e.match)
	e.done = e.done || refuse
	e.mu.Unlock()
	if refuse {
		return e.refused.Start(spec)
	}
	return e.rec.Start(spec)
}

func TestUnitACommandRefusedForAnExpiredSignInRunsAgainAfterANewOne(t *testing.T) {
	const refusal = "ERROR: AADSTS700024: Client assertion is not within its valid time range."
	rec := providertest.NewRecorded(t, rule("az", 0, "", "", "login"), rule("az", 0, account(tenant, subscription), "", "account", "show"))
	p, c := jobProvider(t, rec, &issuer{})
	if err := p.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.now = c.now.Add(10 * time.Minute)
	p.Commands = &expiring{rec: rec, refused: providertest.NewRecorded(t, rule("az", 1, "", refusal, "account")), match: "account show"}
	if err := p.VerifyIdentity(t.Context(), ids); err != nil {
		t.Fatalf("VerifyIdentity = %v, want the answer after a new sign-in", err)
	}
	commands := rec.Commands()
	if len(commands) != 3 || !strings.Contains(commands[1], "--federated-token federated-token-2") || !strings.HasPrefix(commands[2], "az account show") {
		t.Errorf("commands = %q, want a sign-in with a new token, then the command", commands)
	}
}

func TestUnitAnExpiredSignInIsReportedWhenItCannotBeRenewed(t *testing.T) {
	const refusal = "ERROR: AADSTS700024: Client assertion is not within its valid time range."
	rec := providertest.NewRecorded(t, rule("az", 1, "", "AADSTS70021", "login"), rule("az", 1, "", refusal, "account", "show"))
	inJob, _ := jobProvider(t, rec, &issuer{})
	if err := inJob.VerifyIdentity(t.Context(), ids); !errors.Is(err, provider.ErrUnavailable) ||
		!strings.Contains(err.Error(), "AADSTS700024") || !strings.Contains(err.Error(), "AADSTS70021") {
		t.Errorf("VerifyIdentity = %v, want both refusals", err)
	}
	elsewhere := providertest.NewRecorded(t, rule("az", 1, "", refusal, "account", "show"))
	if err := newProvider(t, elsewhere).VerifyIdentity(t.Context(), ids); !errors.Is(err, provider.ErrUnavailable) || len(elsewhere.Commands()) != 1 {
		t.Errorf("VerifyIdentity outside a job = %v after %q, want the refusal and no sign-in", err, elsewhere.Commands())
	}
}
