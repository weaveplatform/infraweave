package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// The identifiers of an azure run's inputs.
const (
	TenantKey             = "tenant_id"
	SubscriptionKey       = "subscription_id"
	LocationKey           = "location"
	ResourceGroupKey      = "resource_group_name"
	DNSZoneNameKey        = "lab_dns_zone_name"
	DNSZoneResourceGroup  = "lab_dns_zone_resource_group"
	cloudID               = "azure"
	groupKind             = "resources:group"
	expiresAtTag          = "io.infraweave.lab.expires-at"
	workflowRunTag        = "io.infraweave.lab.workflow-run"
	clientVariable        = "AZURE_CLIENT_ID"
	tenantVariable        = "AZURE_TENANT_ID"
	tokenFileVariable     = "AZURE_FEDERATED_TOKEN_FILE" //nolint:gosec // the variable's name, not a token
	tokenFileName         = "federated-token"
	tokenDirectoryPattern = "infraweave-lab-azure-*" //nolint:gosec // a directory name pattern, not a credential
)

// AKSServerID is the Entra ID server application of AKS: the audience of
// every token an AKS API server with Entra ID authentication accepts.
const AKSServerID = "6dae42f8-4368-4678-94ff-3960e28e3630"

// FederatedAudience is the audience Entra ID's token exchange trusts a
// GitHub token for.
const FederatedAudience = "api://AzureADTokenExchange"

// SignInInterval is how old the CLI's sign-in may be before Refresh signs
// it in again. The assertion a sign-in holds expires within minutes; run
// signs in again when a command needs a token the CLI has not asked for by
// then.
const SignInInterval = 30 * time.Minute

// ErrIdentity is returned by VerifyIdentity for credentials that resolve
// to another tenant or subscription than the identifiers.
var ErrIdentity = errors.New("credentials resolve to a different tenant or subscription than the identifiers")

// ErrMalformed is returned for an owner, size, resource ID or cluster inputs the
// commands cannot be built from or read.
var ErrMalformed = errors.New("azure input is malformed")

// ownerPattern bounds the owner a JMESPath query names, which is
// interpolated into the query text.
var ownerPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// absentMarkers are the codes az reports for a resource, or the group it
// lives in, that does not exist.
var absentMarkers = []string{"ResourceNotFound", "ResourceGroupNotFound"}

// expiredAssertion is Entra ID's code for a sign-in whose assertion has
// expired, which refuses the first token for a further audience.
const expiredAssertion = "AADSTS700024"

var (
	uuid        = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	location    = regexp.MustCompile(`^[a-z0-9]{2,40}$`)
	group       = regexp.MustCompile(`^[A-Za-z0-9._()-]{1,90}$`)
	dnsZone     = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)
	resourceID  = regexp.MustCompile(`(?i)^/subscriptions/([^/]+)/resourceGroups/([^/]+)(/|$)`)
	vmSizeShape = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// Provider is the azure cloud. The zero value runs the real az and
// kubelogin with the process's environment.
type Provider struct {
	// Commands starts the tools; nil is command.Exec.
	Commands command.Runner
	// Environ is the environment a run starts with; nil is the process's.
	Environ func() []string
	// Redactor scrubs a failure's text before it is returned.
	Redactor *evidence.Redactor
	// Client sends the token request and the Microsoft Graph calls; nil is
	// the token source's own and http.DefaultClient.
	Client *http.Client
	// Graph is Microsoft Graph's endpoint the principal sweep calls; empty
	// is GraphURL.
	Graph string
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// PollInterval is the wait between two readbacks of a deletion Azure
	// completes asynchronously; zero is the package's PollInterval.
	PollInterval time.Duration
	// TokenDirectory holds the federated token file; empty is a private
	// directory made on first use.
	TokenDirectory string

	refreshMu sync.Mutex
	signedIn  time.Time

	mu       sync.Mutex
	tokenDir string
}

var (
	_ provider.Provider = (*Provider)(nil)
	_ provider.Reaper   = (*Provider)(nil)
)

// New returns the azure provider running its commands through cli, its
// federated token file in a private directory made on first use.
func New(cli provider.CLI) *Provider {
	return &Provider{Commands: cli.Commands, Environ: cli.Environ, Redactor: cli.Redactor}
}

// ID is azure.
func (*Provider) ID() string { return cloudID }

// TerraformName is azure.
func (*Provider) TerraformName() string { return cloudID }

// Tools are az for the readbacks, kubectl for the cluster and kubelogin
// for its token.
func (*Provider) Tools() []string { return []string{"az", "kubectl", "kubelogin"} }

// IdentifierKeys are the tenant and subscription, the region and resource
// group the run lives in, the hosting environment's optional DNS zone, and
// the operator principal, which only the principal sweep requires.
func (*Provider) IdentifierKeys() []provider.Key {
	return []provider.Key{
		{Name: TenantKey, Pattern: uuid},
		{Name: SubscriptionKey, Pattern: uuid},
		{Name: LocationKey, Pattern: location},
		{Name: ResourceGroupKey, Pattern: group},
		{Name: DNSZoneNameKey, Pattern: dnsZone, Optional: true},
		{Name: DNSZoneResourceGroup, Pattern: group, Optional: true},
		{Name: OperatorPrincipalKey, Pattern: uuid, Optional: true},
	}
}

func (p *Provider) environ() []string {
	if p.Environ != nil {
		return p.Environ()
	}
	return os.Environ()
}

func (p *Provider) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Provider) cli(redactor *evidence.Redactor) provider.CLI {
	return provider.CLI{
		Commands: p.Commands,
		Environ:  func() []string { return p.Environment(p.environ()) },
		Redactor: redactor,
	}
}

// Environment is base with AZURE_FEDERATED_TOKEN_FILE naming the token
// file kubelogin's workloadidentity login reads. The ARM_ variables pass
// through untouched: Terraform's provider asks the job's token endpoint
// itself under ARM_USE_OIDC.
func (p *Provider) Environment(base []string) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); k != tokenFileVariable {
			out = append(out, kv)
		}
	}
	if file, err := p.tokenFile(); err == nil {
		out = append(out, tokenFileVariable+"="+file)
	}
	return out
}

// tokenFile is the path of the federated token file, in a private
// directory made once.
func (p *Provider) tokenFile() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tokenDir == "" {
		dir := p.TokenDirectory
		if dir == "" {
			made, err := os.MkdirTemp("", tokenDirectoryPattern)
			if err != nil {
				return "", fmt.Errorf("make the token directory: %w", err)
			}
			dir = made
		}
		p.tokenDir = dir
	}
	return filepath.Join(p.tokenDir, tokenFileName), nil
}

// job reports the client and tenant a federated sign-in uses, and whether
// the process is a job that may mint tokens and holds both.
func (p *Provider) job() (src ciidentity.Source, client, tenant string, ok bool) {
	env := p.environ()
	src, err := ciidentity.FromEnviron(env)
	if err != nil {
		return ciidentity.Source{}, "", "", false
	}
	client, tenant = lookup(env, clientVariable), lookup(env, tenantVariable)
	return src, client, tenant, client != "" && tenant != ""
}

func lookup(env []string, name string) string {
	var value string
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == name {
			value = v
		}
	}
	return value
}

// Refresh writes a fresh federated token to the token file and, once the
// CLI's last sign-in is SignInInterval old, signs the CLI in with it.
// Outside a job that may mint tokens, or without AZURE_CLIENT_ID and
// AZURE_TENANT_ID, it does nothing.
func (p *Provider) Refresh(ctx context.Context) error { return p.refresh(ctx, false) }

func (p *Provider) refresh(ctx context.Context, force bool) error {
	src, client, tenant, ok := p.job()
	if !ok {
		return nil
	}
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	src.Client = p.Client
	token, err := src.Token(ctx, FederatedAudience)
	if err != nil {
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, p.Redactor.ScrubError(err))
	}
	file, err := p.tokenFile()
	if err != nil {
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	if err := ciidentity.WriteFile(file, token); err != nil {
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	if !force && !p.signedIn.IsZero() && p.now().Sub(p.signedIn) < SignInInterval {
		return nil
	}
	// az login takes the assertion only as an argument. CLI.Run names the
	// tool and its verb in an error, never the arguments, and a redactor
	// holding the token scrubs what the tool echoes of it.
	var hidden evidence.Redactor
	hidden.Secret(token, "[federated token]")
	_, _, err = p.cli(&hidden).Run(ctx, "az", "login", "--service-principal", "--username", client,
		"--tenant", tenant, "--federated-token", token, "--output", "none")
	if err != nil {
		return fmt.Errorf("sign in: %w", p.Redactor.ScrubError(err))
	}
	p.signedIn = p.now()
	return nil
}

// run runs az with args. A command refused because the assertion the CLI
// signed in with has expired did nothing, so it is run once more after a
// new sign-in.
func (p *Provider) run(ctx context.Context, args ...string) (stdout []byte, stderr string, err error) {
	out, stderr, err := p.cli(p.Redactor).Run(ctx, "az", args...)
	if !errors.Is(err, command.ErrExit) || !strings.Contains(stderr, expiredAssertion) {
		return out, stderr, err //nolint:wrapcheck // the CLI names the command
	}
	if _, _, _, ok := p.job(); !ok {
		return out, stderr, err //nolint:wrapcheck // as above
	}
	if serr := p.refresh(ctx, true); serr != nil {
		return out, stderr, errors.Join(err, serr)
	}
	return p.cli(p.Redactor).Run(ctx, "az", args...) //nolint:wrapcheck // as above
}

// check refuses identifiers that miss a key the azure commands need.
func (p *Provider) check(ids provider.Identifiers) error {
	if err := provider.CheckIdentifiers(p.IdentifierKeys(), ids); err != nil {
		return fmt.Errorf("azure: %w", err)
	}
	return nil
}

// VerifyIdentity fails unless the CLI's account for the subscription is in
// the tenant and has the ID the identifiers name.
func (p *Provider) VerifyIdentity(ctx context.Context, ids provider.Identifiers) error {
	if err := p.check(ids); err != nil {
		return err
	}
	var account struct {
		TenantID string `json:"tenantId"`
		ID       string `json:"id"`
	}
	if err := p.readJSON(ctx, &account, "account", "show",
		"--subscription", ids[SubscriptionKey], "--output", "json"); err != nil {
		return err
	}
	if !strings.EqualFold(account.TenantID, ids[TenantKey]) || !strings.EqualFold(account.ID, ids[SubscriptionKey]) {
		return ErrIdentity
	}
	return nil
}

// count is a number the CLI writes as a JSON number or a string.
type count int

func (c *count) UnmarshalJSON(raw []byte) error {
	n, err := strconv.Atoi(strings.Trim(string(raw), `"`))
	if err != nil {
		return fmt.Errorf("%w: %q", ErrMalformed, raw)
	}
	*c = count(n)
	return nil
}

// quotaUsage is one regional compute quota az vm list-usage reports.
type quotaUsage struct {
	Name struct {
		Value string `json:"value"`
	} `json:"name"`
	Limit        count `json:"limit"`
	CurrentValue count `json:"currentValue"`
}

// usage is every compute quota of the location.
func (p *Provider) usage(ctx context.Context, ids provider.Identifiers) ([]quotaUsage, error) {
	var usage []quotaUsage
	if err := p.readJSON(ctx, &usage, "vm", "list-usage", "--location", ids[LocationKey],
		"--subscription", ids[SubscriptionKey], "--output", "json"); err != nil {
		return nil, err
	}
	return usage, nil
}

// AvailableVCPUs is the regional total cores quota's limit less its use.
func (p *Provider) AvailableVCPUs(ctx context.Context, ids provider.Identifiers) (int, error) {
	if err := p.check(ids); err != nil {
		return 0, err
	}
	usage, err := p.usage(ctx, ids)
	if err != nil {
		return 0, err
	}
	var found []int
	for _, u := range usage {
		if u.Name.Value == "cores" {
			found = append(found, max(int(u.Limit)-int(u.CurrentValue), 0))
		}
	}
	if len(found) != 1 {
		return 0, fmt.Errorf("%w: the region reports no single cores quota", provider.ErrUnavailable)
	}
	return found[0], nil
}

// sku is what the region lists for a virtual machine size: its vCPUs and
// the family whose quota they count against.
type sku struct {
	vcpus  int
	family string
}

// skuVCPUs is the vCPUs capability of the virtual machine size in the
// location; sizes caches the answers of one call.
func (p *Provider) skuVCPUs(ctx context.Context, ids provider.Identifiers, size string, sizes map[string]sku) (int, error) {
	s, err := p.skuOf(ctx, ids, size, sizes)
	return s.vcpus, err
}

// skuOf is the virtual machine size's vCPUs and family in the location;
// sizes caches the answers of one call.
func (p *Provider) skuOf(ctx context.Context, ids provider.Identifiers, size string, sizes map[string]sku) (sku, error) {
	if s, ok := sizes[size]; ok {
		return s, nil
	}
	if !vmSizeShape.MatchString(size) {
		return sku{}, fmt.Errorf("%w: the virtual machine size %q", ErrMalformed, size)
	}
	var skus []struct {
		Name         string `json:"name"`
		Family       string `json:"family"`
		Capabilities []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"capabilities"`
	}
	if err := p.readJSON(ctx, &skus, "vm", "list-skus", "--location", ids[LocationKey],
		"--subscription", ids[SubscriptionKey], "--resource-type", "virtualMachines", "--size", size, "--output", "json"); err != nil {
		return sku{}, err
	}
	for _, s := range skus {
		if !strings.EqualFold(s.Name, size) {
			continue
		}
		for _, c := range s.Capabilities {
			if c.Name != "vCPUs" {
				continue
			}
			n, err := strconv.Atoi(c.Value)
			if err != nil || n < 1 {
				return sku{}, fmt.Errorf("%w: the vCPUs of %s are not a count", provider.ErrUnavailable, size)
			}
			sizes[size] = sku{vcpus: n, family: s.Family}
			return sizes[size], nil
		}
	}
	return sku{}, fmt.Errorf("%w: the region lists no vCPU count for the size %s", provider.ErrUnavailable, size)
}

// nodePools are the node pools the inputs' cluster object declares: found
// is false for one without node_pools.
type nodePools struct {
	System struct {
		VMSize    string `json:"vm_size"`    //nolint:tagliatelle // the Terraform variable's key
		NodeCount int    `json:"node_count"` //nolint:tagliatelle // the Terraform variable's key
	} `json:"system"`
	Workers struct {
		VMSize   string `json:"vm_size"`   //nolint:tagliatelle // the Terraform variable's key
		MaxCount int    `json:"max_count"` //nolint:tagliatelle // the Terraform variable's key
	} `json:"workers"`
}

func (p *Provider) nodePools(ids provider.Identifiers, cluster map[string]json.RawMessage) (pools nodePools, found bool, err error) {
	raw, ok := cluster["node_pools"]
	if !ok {
		return nodePools{}, false, nil
	}
	if err := p.check(ids); err != nil {
		return nodePools{}, false, err
	}
	if err := json.Unmarshal(raw, &pools); err != nil {
		return nodePools{}, false, fmt.Errorf("%w: the cluster inputs' node_pools: %w", ErrMalformed, err)
	}
	if pools.System.NodeCount < 0 || pools.Workers.MaxCount < 0 {
		return nodePools{}, false, fmt.Errorf("%w: node_pools holds a negative count", ErrMalformed)
	}
	return pools, true, nil
}

// DeclaredVCPUs is the system pool's node count times its size's vCPUs
// plus the workers pool's largest count times its size's, as the
// inputs' cluster object declares them. Cluster inputs without node_pools
// declare none.
func (p *Provider) DeclaredVCPUs(ctx context.Context, ids provider.Identifiers, cluster map[string]json.RawMessage) (int, bool, error) {
	pools, found, err := p.nodePools(ids, cluster)
	if !found || err != nil {
		return 0, false, err
	}
	sizes := map[string]sku{}
	system, err := p.skuVCPUs(ctx, ids, pools.System.VMSize, sizes)
	if err != nil {
		return 0, false, err
	}
	workers, err := p.skuVCPUs(ctx, ids, pools.Workers.VMSize, sizes)
	if err != nil {
		return 0, false, err
	}
	return pools.System.NodeCount*system + pools.Workers.MaxCount*workers, true, nil
}

// FamilyQuotaError is a virtual machine family whose regional vCPU quota
// has less headroom than the cluster inputs' node pools declare in it.
type FamilyQuotaError struct {
	Family             string
	Headroom, Declared int
}

func (e *FamilyQuotaError) Error() string {
	return fmt.Sprintf("the %s vCPU quota headroom is %d, below the %d vCPUs the node pools declare in it", e.Family, e.Headroom, e.Declared)
}

// FamilyQuota checks the quota of each virtual machine family the
// cluster inputs' node sizes belong to: AKS refuses a cluster whose
// family quota is short even when the region's total cores quota has
// headroom. It returns a *FamilyQuotaError for the first family short of
// what the pools declare in it, at their largest counts; cluster inputs
// without node_pools declare nothing to check.
func (p *Provider) FamilyQuota(ctx context.Context, ids provider.Identifiers, cluster map[string]json.RawMessage) error {
	pools, found, err := p.nodePools(ids, cluster)
	if !found || err != nil {
		return err
	}
	sizes := map[string]sku{}
	declared := map[string]int{}
	for _, pool := range []struct {
		size  string
		count int
	}{{pools.System.VMSize, pools.System.NodeCount}, {pools.Workers.VMSize, pools.Workers.MaxCount}} {
		s, err := p.skuOf(ctx, ids, pool.size, sizes)
		if err != nil {
			return err
		}
		if s.family == "" {
			return fmt.Errorf("%w: the region lists no family for the size %s", provider.ErrUnavailable, pool.size)
		}
		declared[s.family] += pool.count * s.vcpus
	}
	usage, err := p.usage(ctx, ids)
	if err != nil {
		return err
	}
	for _, family := range slices.Sorted(maps.Keys(declared)) {
		i := slices.IndexFunc(usage, func(u quotaUsage) bool { return strings.EqualFold(u.Name.Value, family) })
		if i < 0 {
			return fmt.Errorf("%w: the region reports no quota for the family %s", provider.ErrUnavailable, family)
		}
		if headroom := max(int(usage[i].Limit)-int(usage[i].CurrentValue), 0); headroom < declared[family] {
			return &FamilyQuotaError{Family: family, Headroom: headroom, Declared: declared[family]}
		}
	}
	return nil
}

// RunningVCPUs is the vCPUs of the scale sets that carry the owner tag:
// AKS copies the cluster's and node pool's tags onto the scale sets of its
// node resource group.
func (p *Provider) RunningVCPUs(ctx context.Context, ids provider.Identifiers, owner string) (int, error) {
	if err := p.check(ids); err != nil {
		return 0, err
	}
	if !ownerPattern.MatchString(owner) {
		return 0, fmt.Errorf("%w: the owner", ErrMalformed)
	}
	var sets []struct {
		SKU struct {
			Name     string `json:"name"`
			Capacity count  `json:"capacity"`
		} `json:"sku"`
	}
	query := fmt.Sprintf(`[?tags."%s"=='%s']`, journal.OwnerLabel, owner)
	if err := p.readJSON(ctx, &sets, "vmss", "list", "--subscription", ids[SubscriptionKey],
		"--query", query, "--output", "json"); err != nil {
		return 0, err
	}
	sizes := map[string]sku{}
	var total int
	for _, s := range sets {
		n, err := p.skuVCPUs(ctx, ids, s.SKU.Name, sizes)
		if err != nil {
			return 0, err
		}
		total += n * int(s.SKU.Capacity)
	}
	return total, nil
}

// Cluster reads the cluster back by subscription, group and name: absent
// when az reports its resource or group not found, ready once it has
// provisioned and runs.
func (p *Provider) Cluster(ctx context.Context, ids provider.Identifiers, name string) (provider.ClusterState, error) {
	if err := p.check(ids); err != nil {
		return provider.ClusterAbsent, err
	}
	out, stderr, err := p.run(ctx, "aks", "show", "--subscription", ids[SubscriptionKey],
		"--resource-group", ids[ResourceGroupKey], "--name", name, "--output", "json")
	if err != nil {
		if errors.Is(err, command.ErrExit) && containsAny(stderr, absentMarkers) {
			return provider.ClusterAbsent, nil
		}
		return provider.ClusterAbsent, unavailable(err)
	}
	var body struct {
		ProvisioningState string `json:"provisioningState"`
		PowerState        struct {
			Code string `json:"code"`
		} `json:"powerState"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		return provider.ClusterAbsent, fmt.Errorf("%w: az aks answered malformed JSON", provider.ErrUnavailable)
	}
	if body.ProvisioningState == "Succeeded" && body.PowerState.Code == "Running" {
		return provider.ClusterReady, nil
	}
	return provider.ClusterNotReady, nil
}

func containsAny(text string, markers []string) bool {
	return slices.ContainsFunc(markers, func(m string) bool { return strings.Contains(text, m) })
}

// unavailable makes err ErrUnavailable unless it already is.
func unavailable(err error) error {
	if errors.Is(err, provider.ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
}

// ClusterID is the AKS cluster's ARM ID in the run's resource group.
func (*Provider) ClusterID(ids provider.Identifiers, name string) string {
	return "/subscriptions/" + ids[SubscriptionKey] + "/resourceGroups/" + ids[ResourceGroupKey] +
		"/providers/Microsoft.ContainerService/managedClusters/" + name
}

// ClusterCredential is kubelogin asking for an Entra ID token for the AKS
// server application: workloadidentity in a job, whose federated token
// file Refresh keeps, and the CLI's own sign-in elsewhere.
func (p *Provider) ClusterCredential(provider.Identifiers, string) kube.Credential {
	method := "azurecli"
	if _, _, _, ok := p.job(); ok {
		method = "workloadidentity"
	}
	return kube.Credential{Command: "kubelogin", Args: []string{"get-token", "--login", method, "--server-id", AKSServerID}}
}

// entry is a resource or resource group as az lists it.
type entry struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Location string            `json:"location"`
	Tags     map[string]string `json:"tags"`
}

// Owned lists the subscription's resources and resource groups that carry
// the owner tag, the groups as kind resources:group and the resources as their lowercase ARM type, the kinds DeletionOrder names.
func (p *Provider) Owned(ctx context.Context, ids provider.Identifiers, owner string) ([]provider.Resource, error) {
	if err := p.check(ids); err != nil {
		return nil, err
	}
	tag := journal.OwnerLabel + "=" + owner
	var resources, groups []entry
	if err := p.readJSON(ctx, &resources, "resource", "list", "--subscription", ids[SubscriptionKey],
		"--tag", tag, "--output", "json"); err != nil {
		return nil, err
	}
	if err := p.readJSON(ctx, &groups, "group", "list", "--subscription", ids[SubscriptionKey],
		"--tag", tag, "--output", "json"); err != nil {
		return nil, err
	}
	var out []provider.Resource
	for _, e := range resources {
		out = appendOwned(out, e, kindOfType(e.Type), owner)
	}
	for _, e := range groups {
		out = appendOwned(out, e, groupKind, owner)
	}
	extra, err := p.ownedUntagged(ctx, ids, owner, resources)
	if err != nil {
		return nil, err
	}
	return append(out, extra...), nil
}

// appendOwned adds e as kind unless it carries another owner's tag, which
// a search that matches tag values loosely may return.
func appendOwned(out []provider.Resource, e entry, kind, owner string) []provider.Resource {
	if tagged := e.Tags[journal.OwnerLabel]; tagged != "" && tagged != owner {
		return out
	}
	return append(out, provider.Resource{
		Kind: kind, ID: e.ID, Scope: e.Location, Owner: owner,
		ExpiresAt: e.Tags[expiresAtTag], WorkflowRun: e.Tags[workflowRunTag],
	})
}

// Present reads a resource, or a resource group of kind resources:group,
// back by its ID, and a credential on the launchers' identity from that
// identity's credentials. The ID must be in the identifiers' subscription.
func (p *Provider) Present(ctx context.Context, ids provider.Identifiers, r provider.Resource) (bool, error) {
	if err := p.check(ids); err != nil {
		return false, err
	}
	parts := resourceID.FindStringSubmatch(r.ID)
	if parts == nil || !strings.EqualFold(parts[1], ids[SubscriptionKey]) {
		return false, fmt.Errorf("%w: the resource ID is not in the run's subscription", ErrMalformed)
	}
	if r.Kind == KindLauncherCredential {
		return p.launcherCredentialPresent(ctx, ids[SubscriptionKey], r.ID)
	}
	if r.Kind == groupKind {
		var exists bool
		if err := p.readJSON(ctx, &exists, "group", "exists", "--name", parts[2],
			"--subscription", ids[SubscriptionKey], "--output", "json"); err != nil {
			return false, err
		}
		return exists, nil
	}
	_, stderr, err := p.run(ctx, "resource", "show", "--ids", r.ID, "--subscription", ids[SubscriptionKey], "--output", "json")
	if err != nil {
		if errors.Is(err, command.ErrExit) && containsAny(stderr, absentMarkers) {
			return false, nil
		}
		return false, unavailable(err)
	}
	return true, nil
}

// readJSON decodes the standard output of az with args into v. A command
// that exits non-zero, or answers anything but JSON, is ErrUnavailable, and
// also errGone when it names a resource that does not exist.
func (p *Provider) readJSON(ctx context.Context, v any, args ...string) error {
	out, stderr, err := p.run(ctx, args...)
	if err != nil {
		if absent(err, stderr) {
			err = fmt.Errorf("%w: %w", errGone, err)
		}
		return fmt.Errorf("azure: %w", unavailable(err))
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("azure: %w: az %s answered malformed JSON", provider.ErrUnavailable, args[0])
	}
	return nil
}
