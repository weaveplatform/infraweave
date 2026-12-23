package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// The identifier keys of the gcp cloud.
const (
	ProjectIDKey     = "project_id"
	ProjectNumberKey = "project_number"
	LocationKey      = "location"
	DNSZoneKey       = "lab_dns_managed_zone"
	// FederationProjectIDKey and FederationProjectNumberKey name the
	// project the credential federation relying parties live in, apart
	// from the main project's identities.
	FederationProjectIDKey     = "federation_project_id"
	FederationProjectNumberKey = provider.GCPFederationProjectNumberKey
	// IntegrationProjectIDKey names the project the runs' servers create
	// stacks' integration service accounts in, cloud.gcp.project of every
	// hosting environment.
	IntegrationProjectIDKey = "integration_project_id"
)

// terraformName is the cloud.provider value this cloud's roots validate.
// The roots' directories are named by the cloud ID and come from
// environment.yaml, never from this constant.
const terraformName = "gcp"

const (
	cloudID    = "gcp"
	cpusMetric = "CPUS"
	// expiresAtLabel and workflowRunLabel are the label keys the roots
	// write: Google Cloud label keys admit no dots, so dots become underscores.
	expiresAtLabel   = "io_infraweave_lab_expires_at"
	workflowRunLabel = "io_infraweave_lab_workflow-run"
	// kmsAssetPrefix is the Cloud Asset Inventory type prefix of Cloud KMS
	// keys and key rings, whose records outlive the resources.
	kmsAssetPrefix = "cloudkms.googleapis.com/"
)

// ErrDifferentProject is returned when the caller's credentials resolve to
// a project other than the one named, or one that is not active.
var ErrDifferentProject = errors.New("gcp credentials resolve to a different project than the explicit inputs")

// ErrMalformed is returned for an owner, machine type, zone, resource ID
// or cluster inputs the commands cannot be built from or read.
var ErrMalformed = errors.New("gcp input is malformed")

// Unlabelled are the inventory kinds Google Cloud cannot label: an owner search
// never lists them, so only Present, by ID, can tell whether one remains.
var Unlabelled = []string{
	"compute:network", "compute:subnetwork", "compute:router", "container:node-pool", "workload-identity-pool", "service-account",
}

// deletedState is the state of a workload identity pool Google Cloud keeps for
// 30 days after its deletion, which a describe still answers.
const deletedState = "DELETED"

var (
	keys = []provider.Key{
		{Name: ProjectIDKey, Pattern: regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)},
		{Name: ProjectNumberKey, Pattern: regexp.MustCompile(`^[0-9]+$`)},
		{Name: LocationKey, Pattern: regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+(-[a-z])?$`)},
		{Name: DNSZoneKey, Pattern: regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`), Optional: true},
		{Name: FederationProjectIDKey, Pattern: regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`), Optional: true},
		{Name: FederationProjectNumberKey, Pattern: regexp.MustCompile(`^[0-9]+$`), Optional: true},
		{Name: IntegrationProjectIDKey, Pattern: regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`), Optional: true},
	}

	// name is a Google Cloud resource name; it never starts with a dash, so it
	// cannot read as a flag.
	name        = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)
	zone        = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+-[a-z]$`)
	ownerShape  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	locationEnd = regexp.MustCompile(`-[a-z]$`)
	// storedExpiry is an RFC 3339 UTC time as a label value holds it:
	// lowercase, with underscores for the colons.
	storedExpiry = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})t(\d{2})_(\d{2})_(\d{2})z$`)

	absentMarkers   = []string{"NOT_FOUND", "Not found"}
	presentMarkers  = []string{"was not found", "NOT_FOUND", "Not found"}
	errNoCPUQuota   = fmt.Errorf("%w: the region reports no single CPUS quota", provider.ErrUnavailable)
	errNoNodeZone   = fmt.Errorf("%w: the cluster inputs' node_pool names no node location", ErrMalformed)
	errNegativeSize = fmt.Errorf("%w: the cluster inputs' node_pool holds a negative node count", ErrMalformed)
	errFewNodeZones = fmt.Errorf("%w: the cluster inputs' node_pool names fewer than %d distinct node locations", ErrMalformed, labNodeZones)
)

// labNodeZones is how many zones the lab's GKE node pool spans: its
// region's three, so one zone that cannot supply machines leaves the
// workers running in the others, where a pool of one zone has no node at
// all and an instance group that never settles.
const labNodeZones = 3

// Provider is the gcp cloud.
type Provider struct {
	cli provider.CLI
	// PollInterval is the wait between readbacks of an asynchronous deletion;
	// zero is the package's PollInterval.
	PollInterval time.Duration
}

var (
	_ provider.Provider   = (*Provider)(nil)
	_ provider.Unlabelled = (*Provider)(nil)
)

// New returns the gcp provider running its commands through cli.
func New(cli provider.CLI) *Provider { return &Provider{cli: cli} }

// ID is "gcp".
func (*Provider) ID() string { return cloudID }

// TerraformName is the cloud.provider value the roots validate.
func (*Provider) TerraformName() string { return terraformName }

// Tools are gcloud, kubectl and the GKE authentication plugin.
func (*Provider) Tools() []string { return []string{"gcloud", "kubectl", "gke-gcloud-auth-plugin"} }

// IdentifierKeys are the project's ID and number, the location its
// resources live in and optionally the hosting environment's Cloud DNS
// zone, the federation project's ID and number and the integration
// project's ID.
func (*Provider) IdentifierKeys() []provider.Key { return slices.Clone(keys) }

// UnlabelledKinds are the inventory kinds an owner search cannot list.
func (*Provider) UnlabelledKinds() []string { return slices.Clone(Unlabelled) }

// Environment is base: the credential file Google Cloud's GitHub Actions auth
// action writes is read by gcloud, the plugin and Terraform's provider as it is.
func (*Provider) Environment(base []string) []string { return base }

// Refresh does nothing: the credential file names GitHub's token endpoint
// as its credential source, so every client renews its own token.
func (*Provider) Refresh(context.Context) error { return nil }

// region is the region of ids' location, which may be a zone.
func region(ids provider.Identifiers) string {
	return locationEnd.ReplaceAllString(ids[LocationKey], "")
}

// gcloud runs one gcloud command as JSON and decodes its answer into v. A
// failure is ErrUnavailable.
func (p *Provider) gcloud(ctx context.Context, v any, args ...string) error {
	args = append(args, "--format=json")
	if err := p.cli.JSON(ctx, v, "gcloud", args...); err != nil {
		return fmt.Errorf("gcp: %w", err)
	}
	return nil
}

// check refuses identifiers that miss a key the gcloud commands need, and
// a federation project that is named without its number, or the other
// way round, or that is the main project itself, and an integration
// project that is the main or the federation project.
func check(ids provider.Identifiers) error {
	if err := provider.CheckIdentifiers(keys, ids); err != nil {
		return fmt.Errorf("gcp: %w", err)
	}
	_, id := ids[FederationProjectIDKey]
	_, number := ids[FederationProjectNumberKey]
	integration, named := ids[IntegrationProjectIDKey]
	switch {
	case id != number:
		return fmt.Errorf("gcp: %w: %s and %s are named together", provider.ErrIdentifiers, FederationProjectIDKey, FederationProjectNumberKey)
	case id && ids[FederationProjectIDKey] == ids[ProjectIDKey]:
		return fmt.Errorf("gcp: %w: %s names the %s project", provider.ErrIdentifiers, FederationProjectIDKey, ProjectIDKey)
	case named && (integration == ids[ProjectIDKey] || id && integration == ids[FederationProjectIDKey]):
		return fmt.Errorf("gcp: %w: %s names the %s or the %s project", provider.ErrIdentifiers, IntegrationProjectIDKey, ProjectIDKey, FederationProjectIDKey)
	}
	return nil
}

// federationKinds are the kinds the relying-party root creates, the only
// ones of the federation project.
var federationKinds = []string{"bucket", poolKind, accountKind}

// projects are the projects an owner's resources live in: the main
// project and, when the identifiers name one, the federation project.
func projects(ids provider.Identifiers) []string {
	if fed := ids[FederationProjectIDKey]; fed != "" {
		return []string{ids[ProjectIDKey], fed}
	}
	return []string{ids[ProjectIDKey]}
}

// projectOf is the project r's ID names: the federation project for a
// federation kind's ID there, and the main project for anything else. A
// bucket's ID names no project, and a bucket's name is global, so its
// delete reaches either project's.
func projectOf(ids provider.Identifiers, r provider.Resource) string {
	fed := ids[FederationProjectIDKey]
	if fed != "" && slices.Contains(federationKinds, r.Kind) && strings.HasPrefix(r.ID, "projects/"+fed+"/") {
		return fed
	}
	return ids[ProjectIDKey]
}

// VerifyIdentity fails unless the project the identifiers name has their
// number and is active.
func (p *Provider) VerifyIdentity(ctx context.Context, ids provider.Identifiers) error {
	if err := check(ids); err != nil {
		return err
	}
	var project struct {
		ProjectNumber  string `json:"projectNumber"`
		LifecycleState string `json:"lifecycleState"`
	}
	if err := p.gcloud(ctx, &project, "projects", "describe", ids[ProjectIDKey]); err != nil {
		return fmt.Errorf("credentials are missing or cannot be verified: %w", err)
	}
	if project.ProjectNumber != ids[ProjectNumberKey] || project.LifecycleState != "ACTIVE" {
		return ErrDifferentProject
	}
	return nil
}

// AvailableVCPUs is the region's CPUS quota less its use.
func (p *Provider) AvailableVCPUs(ctx context.Context, ids provider.Identifiers) (int, error) {
	if err := check(ids); err != nil {
		return 0, err
	}
	var answer struct {
		Quotas []struct {
			Metric string  `json:"metric"`
			Limit  float64 `json:"limit"`
			Usage  float64 `json:"usage"`
		} `json:"quotas"`
	}
	if err := p.gcloud(ctx, &answer, "compute", "regions", "describe", region(ids), "--project", ids[ProjectIDKey]); err != nil {
		return 0, err
	}
	var found []int
	for _, q := range answer.Quotas {
		if q.Metric != cpusMetric {
			continue
		}
		free := q.Limit - q.Usage
		if math.IsNaN(free) || math.IsInf(free, 0) || free > math.MaxInt32 {
			return 0, errNoCPUQuota
		}
		found = append(found, max(int(free), 0))
	}
	if len(found) != 1 {
		return 0, errNoCPUQuota
	}
	return found[0], nil
}

// guestCPUs is the vCPUs of the machine type in the zone; known caches the
// answers of one call.
func (p *Provider) guestCPUs(ctx context.Context, ids provider.Identifiers, machineType, zoneName string, known map[string]int) (int, error) {
	key := zoneName + "/" + machineType
	if n, ok := known[key]; ok {
		return n, nil
	}
	if !name.MatchString(machineType) || !zone.MatchString(zoneName) {
		return 0, fmt.Errorf("%w: the machine type or zone", ErrMalformed)
	}
	var answer struct {
		GuestCPUs int `json:"guestCpus"`
	}
	if err := p.gcloud(ctx, &answer, "compute", "machine-types", "describe", machineType,
		"--zone", zoneName, "--project", ids[ProjectIDKey]); err != nil {
		return 0, err
	}
	if answer.GuestCPUs < 1 {
		return 0, fmt.Errorf("%w: gcp lists no vCPU count for the machine type", provider.ErrUnavailable)
	}
	known[key] = answer.GuestCPUs
	return answer.GuestCPUs, nil
}

// DeclaredVCPUs is the node pool's machine type's vCPUs, read in its first
// node location, times its maximum total node count, as the inputs' cluster
// object declares them. Cluster inputs without node_pool declare none; one whose pool spans fewer than
// labNodeZones distinct zones is refused, so preflight stops a run whose
// inputs would build it before anything is applied.
func (p *Provider) DeclaredVCPUs(ctx context.Context, ids provider.Identifiers, cluster map[string]json.RawMessage) (int, bool, error) {
	raw, ok := cluster["node_pool"]
	if !ok {
		return 0, false, nil
	}
	if err := check(ids); err != nil {
		return 0, false, err
	}
	var pool struct {
		MachineType   string   `json:"machine_type"`    //nolint:tagliatelle // the Terraform variable's key
		NodeLocations []string `json:"node_locations"`  //nolint:tagliatelle // the Terraform variable's key
		TotalMaxNodes int      `json:"total_max_nodes"` //nolint:tagliatelle // the Terraform variable's key
	}
	if err := json.Unmarshal(raw, &pool); err != nil {
		return 0, false, fmt.Errorf("%w: the cluster inputs' node_pool: %w", ErrMalformed, err)
	}
	if pool.TotalMaxNodes < 0 {
		return 0, false, errNegativeSize
	}
	if len(pool.NodeLocations) == 0 {
		return 0, false, errNoNodeZone
	}
	if len(slices.Compact(slices.Sorted(slices.Values(pool.NodeLocations)))) < labNodeZones {
		return 0, false, errFewNodeZones
	}
	cpus, err := p.guestCPUs(ctx, ids, pool.MachineType, pool.NodeLocations[0], map[string]int{})
	if err != nil {
		return 0, false, err
	}
	return cpus * pool.TotalMaxNodes, true, nil
}

// lastSegment is what follows the last slash of a resource URL.
func lastSegment(url string) string {
	return url[strings.LastIndex(url, "/")+1:]
}

// RunningVCPUs is the vCPUs of the running instances labelled with owner.
func (p *Provider) RunningVCPUs(ctx context.Context, ids provider.Identifiers, owner string) (int, error) {
	if err := check(ids); err != nil {
		return 0, err
	}
	if !ownerShape.MatchString(owner) {
		return 0, fmt.Errorf("%w: the owner", ErrMalformed)
	}
	var instances []struct {
		MachineType string `json:"machineType"`
		Zone        string `json:"zone"`
	}
	filter := "labels." + journal.GCPOwnerLabel + "=" + owner + " AND status=RUNNING"
	if err := p.gcloud(ctx, &instances, "compute", "instances", "list", "--project", ids[ProjectIDKey], "--filter", filter); err != nil {
		return 0, err
	}
	known := map[string]int{}
	total := 0
	for _, i := range instances {
		n, err := p.guestCPUs(ctx, ids, lastSegment(i.MachineType), lastSegment(i.Zone), known)
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// Cluster reads back the GKE cluster called name: NOT_FOUND is absent,
// RUNNING is ready and any other status is not ready.
func (p *Provider) Cluster(ctx context.Context, ids provider.Identifiers, clusterName string) (provider.ClusterState, error) {
	if err := check(ids); err != nil {
		return provider.ClusterAbsent, err
	}
	if !name.MatchString(clusterName) {
		return provider.ClusterAbsent, fmt.Errorf("%w: the cluster name", ErrMalformed)
	}
	var answer struct {
		Status string `json:"status"`
	}
	found, err := p.read(ctx, &answer, absentMarkers, "container", "clusters", "describe", clusterName,
		"--location", ids[LocationKey], "--project", ids[ProjectIDKey])
	switch {
	case err != nil:
		return provider.ClusterAbsent, err
	case !found:
		return provider.ClusterAbsent, nil
	case answer.Status == "RUNNING":
		return provider.ClusterReady, nil
	}
	return provider.ClusterNotReady, nil
}

// read runs one gcloud command and decodes its answer into v. A command
// that fails with one of missing in its standard error found nothing and
// returns found false; any other failure, or an answer that is not JSON,
// is ErrUnavailable.
func (p *Provider) read(ctx context.Context, v any, missing []string, args ...string) (found bool, err error) {
	args = append(args, "--format=json")
	out, stderr, err := p.cli.Run(ctx, "gcloud", args...)
	if err != nil {
		if errors.Is(err, command.ErrExit) && slices.ContainsFunc(missing, func(m string) bool { return strings.Contains(stderr, m) }) {
			return false, nil
		}
		if errors.Is(err, provider.ErrUnavailable) {
			return false, fmt.Errorf("gcp: %w", err)
		}
		return false, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	if v == nil {
		return true, nil
	}
	if err := json.Unmarshal(out, v); err != nil {
		return false, fmt.Errorf("%w: gcloud %s answered malformed JSON", provider.ErrUnavailable, args[0])
	}
	return true, nil
}

// ClusterID is the GKE cluster's resource name.
func (*Provider) ClusterID(ids provider.Identifiers, clusterName string) string {
	return "projects/" + ids[ProjectIDKey] + "/locations/" + ids[LocationKey] + "/clusters/" + clusterName
}

// ClusterCredential is gke-gcloud-auth-plugin, which kubectl runs for a
// token on each connection and which reads the cluster's endpoint and CA
// from the kubeconfig.
func (*Provider) ClusterCredential(provider.Identifiers, string) kube.Credential {
	return kube.Credential{Command: "gke-gcloud-auth-plugin", ProvideClusterInfo: true}
}

// Owned are the resources the asset search lists with owner's label, in
// the main project and the federation project, except Cloud KMS keys and
// key rings, and the unlabelled kinds whose name or mark derives from
// owner. A kind a reap deletes is named as DeletionOrder names it.
func (p *Provider) Owned(ctx context.Context, ids provider.Identifiers, owner string) ([]provider.Resource, error) {
	if err := check(ids); err != nil {
		return nil, err
	}
	if !ownerShape.MatchString(owner) {
		return nil, fmt.Errorf("%w: the owner", ErrMalformed)
	}
	assets, err := p.search(ctx, ids, journal.GCPOwnerLabel+"="+owner)
	if err != nil {
		return nil, err
	}
	var out []provider.Resource
	for _, a := range assets {
		if strings.HasPrefix(a.AssetType, kmsAssetPrefix) {
			continue
		}
		if tagged := a.Labels[journal.GCPOwnerLabel]; tagged != "" && tagged != owner {
			continue
		}
		out = append(out, provider.Resource{
			Kind: kindFor(a.AssetType), ID: a.Name, Scope: a.Location, Owner: owner,
			ExpiresAt: decodeExpiry(a.Labels[expiresAtLabel]), WorkflowRun: a.Labels[workflowRunLabel],
		})
	}
	derivedOnes, err := p.unlabelled(ctx, ids, []string{owner})
	if err != nil {
		return nil, err
	}
	for _, r := range derivedOnes {
		if r.Owner == owner {
			out = append(out, r)
		}
	}
	return out, nil
}

// kindOf is an asset type's service and lower-cased type:
// compute.googleapis.com/Instance is compute:instance.
func kindOf(assetType string) string {
	host, typ, ok := strings.Cut(assetType, "/")
	if !ok {
		return assetType
	}
	service, _, _ := strings.Cut(host, ".")
	return service + ":" + strings.ToLower(typ)
}

// decodeExpiry is a stored expiry label value read back as the RFC 3339
// time it was written from; a value of another form is returned as it is.
func decodeExpiry(v string) string {
	if m := storedExpiry.FindStringSubmatch(v); m != nil {
		return m[1] + "T" + m[2] + ":" + m[3] + ":" + m[4] + "Z"
	}
	return v
}

// shapes are the resource name layouts of the unlabelled kinds after
// projects/<project>/: an empty element is a name of any value.
var shapes = map[string]struct {
	layout   []string
	describe []string
}{
	"compute:network":     {[]string{"global", "networks"}, []string{"compute", "networks", "describe"}},
	"compute:subnetwork":  {[]string{"regions", "", "subnetworks"}, []string{"compute", "networks", "subnets", "describe"}},
	"compute:router":      {[]string{"regions", "", "routers"}, []string{"compute", "routers", "describe"}},
	"container:node-pool": {[]string{"locations", "", "clusters", "", "nodePools"}, []string{"container", "node-pools", "describe"}},
}

// Present describes an unlabelled kind by its ID; an owner search cannot
// see those kinds. Any other kind is present, since an unknown never
// counts as absent.
func (p *Provider) Present(ctx context.Context, ids provider.Identifiers, r provider.Resource) (bool, error) {
	if err := check(ids); err != nil {
		return false, err
	}
	switch r.Kind {
	case poolKind:
		return p.poolPresent(ctx, ids, r)
	case accountKind:
		return p.accountPresent(ctx, ids, r)
	}
	shape, ok := shapes[r.Kind]
	if !ok {
		return true, nil
	}
	parts := strings.Split(r.ID, "/")
	if len(parts) != len(shape.layout)+3 || parts[0] != "projects" || parts[1] != ids[ProjectIDKey] {
		return false, fmt.Errorf("%w: the %s ID is malformed or names another project", ErrMalformed, r.Kind)
	}
	for i, fixed := range shape.layout {
		part := parts[2+i]
		if fixed != "" && part != fixed || fixed == "" && !name.MatchString(part) {
			return false, fmt.Errorf("%w: the %s ID is malformed or names another project", ErrMalformed, r.Kind)
		}
	}
	last := parts[len(parts)-1]
	if !name.MatchString(last) {
		return false, fmt.Errorf("%w: the %s ID is malformed or names another project", ErrMalformed, r.Kind)
	}
	args := append(slices.Clone(shape.describe), last, "--project", ids[ProjectIDKey])
	switch r.Kind {
	case "container:node-pool":
		args = append(args, "--cluster", parts[5], "--location", parts[3])
	case "compute:subnetwork", "compute:router":
		args = append(args, "--region", parts[3])
	}
	found, err := p.read(ctx, nil, presentMarkers, args...)
	if err != nil {
		return false, fmt.Errorf("gcp: %s readback: %w", r.Kind, err)
	}
	return found, nil
}

// poolPresent describes a workload identity pool by its ID, in the main
// project or the federation project. A deleted
// pool is described for 30 days, in its DELETED state, and is absent.
func (p *Provider) poolPresent(ctx context.Context, ids provider.Identifiers, r provider.Resource) (bool, error) {
	project := projectOf(ids, r)
	pool, ok := poolOf(r.ID, project)
	if !ok {
		return false, fmt.Errorf("%w: the %s ID is malformed or names another project", ErrMalformed, r.Kind)
	}
	var answer struct {
		State string `json:"state"`
	}
	found, err := p.read(ctx, &answer, presentMarkers, "iam", "workload-identity-pools", "describe", pool,
		"--location", "global", "--project", project)
	if err != nil {
		return false, fmt.Errorf("gcp: %s readback: %w", r.Kind, err)
	}
	return found && answer.State != deletedState, nil
}

// accountPresent finds a service account by the email its ID ends with,
// which must be an account of the project its ID names, in the project's
// listing.
func (p *Provider) accountPresent(ctx context.Context, ids provider.Identifiers, r provider.Resource) (bool, error) {
	project := projectOf(ids, r)
	email, ok := strings.CutPrefix(r.ID, "projects/"+project+"/serviceAccounts/")
	if m := emailRe.FindStringSubmatch(email); !ok || m == nil || m[1] != project {
		return false, fmt.Errorf("%w: the %s ID is malformed or names another project", ErrMalformed, r.Kind)
	}
	_, found, err := p.account(ctx, project, email)
	if err != nil {
		return false, fmt.Errorf("gcp: %s readback: %w", r.Kind, err)
	}
	return found, nil
}

// serviceAccount is a service account as gcloud lists it.
type serviceAccount struct{ Email, DisplayName, Description string }

// account is the service account email of project, found in the project's
// listing. IAM answers a describe of a deleted account PERMISSION_DENIED,
// "or it may not exist", as it answers one the caller may not read, so a
// describe never reads an account absent; the listing names every account
// there is, and a listing IAM refuses is an error, never an absence.
func (p *Provider) account(ctx context.Context, project, email string) (serviceAccount, bool, error) {
	var accounts []serviceAccount
	if err := p.gcloud(ctx, &accounts, "iam", "service-accounts", "list", "--project", project); err != nil {
		return serviceAccount{}, false, err
	}
	if i := slices.IndexFunc(accounts, func(a serviceAccount) bool { return a.Email == email }); i >= 0 {
		return accounts[i], true, nil
	}
	return serviceAccount{}, false, nil
}

// asset is a resource as Cloud Asset Inventory's search answers it.
type asset struct {
	Name      string            `json:"name"`
	AssetType string            `json:"assetType"`
	Location  string            `json:"location"`
	Labels    map[string]string `json:"labels"`
}

// search is the asset search for the labels query in each of the
// identifiers' projects.
func (p *Provider) search(ctx context.Context, ids provider.Identifiers, query string) ([]asset, error) {
	var out []asset
	for _, project := range projects(ids) {
		var assets []asset
		if err := p.gcloud(ctx, &assets, "asset", "search-all-resources", "--scope=projects/"+project, "--query=labels."+query); err != nil {
			return nil, err
		}
		out = append(out, assets...)
	}
	return out, nil
}
