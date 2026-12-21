package gcp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

var (
	// ErrDeletionOrder is returned by Delete for a kind outside the deletion
	// order, which includes every Cloud KMS kind.
	ErrDeletionOrder = errors.New("the kind is outside the deletion order")
	// ErrRefused is returned by Delete for a resource it will not delete: one
	// whose ID is not of its kind in the project, or that no owner mark or
	// owner-derived name ties to the owner.
	ErrRefused = errors.New("the resource is refused")
	// ErrNotDeleted is returned when a deletion Google Cloud completes
	// asynchronously has not finished when the bound ends.
	ErrNotDeleted = errors.New("the resource is not yet deleted")
)

// PollInterval is the wait between two readbacks of a deletion Google Cloud
// completes asynchronously, when Provider.PollInterval names none.
const PollInterval = 15 * time.Second

const (
	clusterKind   = "container:cluster"
	routerKind    = "compute:router"
	subnetKind    = "compute:subnetwork"
	networkKind   = "compute:network"
	peeringKind   = "service-networking-connection"
	recordKind    = "dns-record"
	accountKind   = "service-account"
	roleKind      = "custom-role"
	poolKind      = "workload-identity-pool"
	workersPrefix = "iw-workers-"
	// federationPrefix starts the workload identity pool and the service
	// account IDs of the relying-party root, followed by the owner's short
	// ID: Google Cloud labels neither.
	federationPrefix = "iwfed-"
	// platformPrefix and platformRole name the hosting root's network and
	// custom role, which carry the first eight digits of the owner's short
	// ID where the worker cluster carries all ten.
	platformPrefix = "iw-platform-"
	platformRole   = "infraweavePlatform_"
	platformDigits = 8
	serviceNetwork = "servicenetworking.googleapis.com"
)

// deletionOrder is the kinds Delete removes, in the order it removes them:
// the cluster and the hosting service first, then the load balancer from the
// front to the back, the database and its peering, the stores, the records,
// the network from its router outwards, and the identities last: the
// workload identity pool, whose providers go with it, before the service
// accounts its principals may impersonate.
var deletionOrder = []string{
	clusterKind, "cloud-run-service", "forwarding-rule", "target-https-proxy", "url-map", "backend-service",
	"network-endpoint-group", "ssl-certificate", "global-address", "sql-instance", peeringKind, "secret",
	"artifact-registry-repository", "bucket", recordKind, routerKind, subnetKind, networkKind, poolKind, accountKind, roleKind,
}

// kindFor is the kind of an asset type: the one Delete removes when it has one.
func kindFor(assetType string) string {
	if kind, ok := assetKinds[assetType]; ok {
		return kind
	}
	return kindOf(assetType)
}

// assetKinds maps the asset types a search lists to the kinds Delete
// removes.
var assetKinds = map[string]string{
	"container.googleapis.com/Cluster":            clusterKind,
	"run.googleapis.com/Service":                  "cloud-run-service",
	"compute.googleapis.com/GlobalForwardingRule": "forwarding-rule",
	"compute.googleapis.com/TargetHttpsProxy":     "target-https-proxy",
	"compute.googleapis.com/UrlMap":               "url-map",
	"compute.googleapis.com/BackendService":       "backend-service",
	"compute.googleapis.com/NetworkEndpointGroup": "network-endpoint-group",
	"compute.googleapis.com/SslCertificate":       "ssl-certificate",
	"compute.googleapis.com/GlobalAddress":        "global-address",
	"sqladmin.googleapis.com/Instance":            "sql-instance",
	"secretmanager.googleapis.com/Secret":         "secret",
	"artifactregistry.googleapis.com/Repository":  "artifact-registry-repository",
	"storage.googleapis.com/Bucket":               "bucket",
}

var (
	// resName is a name of a labelled kind: a secret's may hold capitals and
	// underscores; none starts with a dash, so none reads as a flag.
	resName   = regexp.MustCompile(`^[A-Za-z][-A-Za-z0-9_]{0,254}$`)
	bucketRe  = regexp.MustCompile(`^[a-z0-9][-a-z0-9_.]{1,220}[a-z0-9]$`)
	emailRe   = regexp.MustCompile(`^[a-z][-a-z0-9]{4,28}[a-z0-9]@([a-z][-a-z0-9]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$`)
	recordFQN = regexp.MustCompile(`^[A-Za-z0-9_*]([-A-Za-z0-9_.*]{0,250}[A-Za-z0-9_.])?\.$`)

	recordTypes = []string{"A", "CNAME", "TXT"}
)

// labListPermissions are the permissions LabResources needs beyond the
// asset search.
var labListPermissions = []string{
	"compute.networks.list", "compute.subnetworks.list", "compute.routers.list", "iam.serviceAccounts.list",
	"iam.roles.list", "servicenetworking.services.get", "dns.resourceRecordSets.list", "iam.workloadIdentityPools.list",
}

// readbackIAMPermissions are the IAM listings Owned issues in the lab
// project: its workload identity pools, service accounts and custom roles.
// A cleanup readback runs Owned as the managed cloud worker runs' CI
// identity, whose readback role in the lab project grants exactly these;
// one it lacks fails the whole readback, which then reports the cloud as
// unknown.
var readbackIAMPermissions = []string{"iam.workloadIdentityPools.list", "iam.serviceAccounts.list", "iam.roles.list"}

// remover is how one kind is deleted.
type remover struct {
	// permissions are what the commands need, which the reaper's custom role
	// must grant.
	permissions []string
	remove      func(ctx context.Context, p *Provider, t target) error
}

// target is a resource Delete has checked against the project and its kind.
type target struct {
	provider.Resource
	project string
	// name is the last element of the ID and location the element between
	// "locations" or "regions" and the name, when the kind has one.
	name, location string
	ids            provider.Identifiers
}

// removers is every kind Delete removes. The commands never create,
// update or grant anything.
var removers = buildRemovers()

func buildRemovers() map[string]remover {
	global := []string{"--global"}
	m := map[string]remover{}
	// before, when set, runs once the ID is parsed and before the delete;
	// its error stops the delete.
	addWith := func(kind, host string, layout []string, permissions []string, cmd []string, flag func(t target) []string, wait []string,
		before func(p *Provider, ctx context.Context, t target) error,
	) {
		m[kind] = remover{permissions: permissions, remove: func(ctx context.Context, p *Provider, t target) error {
			if err := t.parse(host, layout); err != nil {
				return err
			}
			if before != nil {
				if err := before(p, ctx, t); err != nil {
					return err
				}
			}
			args := slices.Concat(cmd, []string{t.name}, flag(t))
			if err := p.remove(ctx, t.project, args); err != nil {
				return err
			}
			if wait == nil {
				return nil
			}
			// --async belongs to the delete; a describe refuses it.
			kept := slices.DeleteFunc(flag(t), func(f string) bool { return f == "--async" })
			return p.until(ctx, slices.Concat(wait, []string{t.name}, kept, []string{"--project", t.project}))
		}}
	}
	add := func(kind, host string, layout []string, permissions []string, cmd []string, flag func(t target) []string, wait []string) {
		addWith(kind, host, layout, permissions, cmd, flag, wait, nil)
	}
	none := func(target) []string { return nil }
	atLocation := func(flag string) func(target) []string {
		return func(t target) []string { return []string{flag, t.location} }
	}
	always := func(flags []string) func(target) []string { return func(target) []string { return flags } }
	perms := func(service string, verbs ...string) []string {
		out := make([]string, len(verbs))
		for i, v := range verbs {
			out[i] = service + "." + v
		}
		return out
	}
	// A cluster's delete takes its node pools, and waits on any instance
	// group a zone cannot fill, so the groups are drained first.
	addWith(clusterKind, "container.googleapis.com", []string{"locations", "", "clusters"},
		slices.Concat(perms("container", "clusters.delete", "clusters.get", "operations.get"), drainPermissions),
		[]string{"container", "clusters", "delete"}, func(t target) []string { return []string{"--location", t.location, "--async"} },
		[]string{"container", "clusters", "describe"}, (*Provider).drainCluster)
	add("cloud-run-service", "run.googleapis.com", []string{"locations", "", "services"},
		perms("run", "services.delete", "services.get"),
		[]string{"run", "services", "delete"}, func(t target) []string { return []string{"--region", t.location, "--async"} }, nil)
	add("forwarding-rule", "compute.googleapis.com", []string{"global", "forwardingRules"},
		perms("compute", "globalForwardingRules.delete", "globalOperations.get"),
		[]string{"compute", "forwarding-rules", "delete"}, always(global), nil)
	add("target-https-proxy", "compute.googleapis.com", []string{"global", "targetHttpsProxies"},
		perms("compute", "targetHttpsProxies.delete", "globalOperations.get"),
		[]string{"compute", "target-https-proxies", "delete"}, always(global), nil)
	add("url-map", "compute.googleapis.com", []string{"global", "urlMaps"},
		perms("compute", "urlMaps.delete", "globalOperations.get"),
		[]string{"compute", "url-maps", "delete"}, always(global), nil)
	add("backend-service", "compute.googleapis.com", []string{"global", "backendServices"},
		perms("compute", "backendServices.delete", "globalOperations.get"),
		[]string{"compute", "backend-services", "delete"}, always(global), nil)
	add("network-endpoint-group", "compute.googleapis.com", []string{"regions", "", "networkEndpointGroups"},
		perms("compute", "regionNetworkEndpointGroups.delete", "regionOperations.get"),
		[]string{"compute", "network-endpoint-groups", "delete"}, atLocation("--region"), nil)
	add("ssl-certificate", "compute.googleapis.com", []string{"global", "sslCertificates"},
		perms("compute", "sslCertificates.delete", "globalOperations.get"),
		[]string{"compute", "ssl-certificates", "delete"}, always(global), nil)
	add("global-address", "compute.googleapis.com", []string{"global", "addresses"},
		perms("compute", "globalAddresses.delete", "globalOperations.get"),
		[]string{"compute", "addresses", "delete"}, always(global), nil)
	add("sql-instance", "sqladmin.googleapis.com", []string{"instances"},
		perms("cloudsql", "instances.delete", "instances.get"),
		[]string{"sql", "instances", "delete"}, always([]string{"--async"}), []string{"sql", "instances", "describe"})
	add("secret", "secretmanager.googleapis.com", []string{"secrets"},
		perms("secretmanager", "secrets.delete"), []string{"secrets", "delete"}, none, nil)
	add("artifact-registry-repository", "artifactregistry.googleapis.com", []string{"locations", "", "repositories"},
		perms("artifactregistry", "repositories.delete"),
		[]string{"artifacts", "repositories", "delete"}, atLocation("--location"), nil)
	m[recordKind] = remover{permissions: perms("dns", "changes.create", "resourceRecordSets.delete"), remove: removeRecord}
	m[routerKind] = netRemover("regions", "routers", []string{"compute", "routers", "delete"}, "--region",
		perms("compute", "routers.delete", "regionOperations.get"))
	m[subnetKind] = netRemover("regions", "subnetworks", []string{"compute", "networks", "subnets", "delete"}, "--region",
		perms("compute", "subnetworks.delete", "regionOperations.get"))
	m[networkKind] = netRemover("global", "networks", []string{"compute", "networks", "delete"}, "",
		perms("compute", "networks.delete", "globalOperations.get"))
	m[peeringKind] = remover{
		permissions: []string{"servicenetworking.services.deleteConnection", "compute.networks.removePeering"},
		remove:      removePeering,
	}
	m["bucket"] = remover{permissions: []string{"storage.buckets.delete", "storage.objects.delete", "storage.objects.list"}, remove: removeBucket}
	m[poolKind] = remover{permissions: perms("iam", "workloadIdentityPools.delete", "workloadIdentityPools.get"), remove: removePool}
	m[accountKind] = remover{permissions: perms("iam", "serviceAccounts.delete", "serviceAccounts.get"), remove: removeAccount}
	m[roleKind] = remover{permissions: perms("iam", "roles.delete"), remove: removeRole}
	return m
}

// netRemover deletes a network, a subnetwork or a router, kinds Google Cloud
// cannot label: only a name derived from the owner ties one to it.
func netRemover(scope, collection string, cmd []string, flag string, permissions []string) remover {
	layout := []string{scope, collection}
	if scope == "regions" {
		layout = []string{scope, "", collection}
	}
	return remover{permissions: permissions, remove: func(ctx context.Context, p *Provider, t target) error {
		if err := t.parse("", layout); err != nil {
			return err
		}
		if err := t.ownsName(); err != nil {
			return err
		}
		args := slices.Concat(cmd, []string{t.name})
		if flag != "" {
			args = append(args, flag, t.location)
		}
		return p.remove(ctx, t.project, args)
	}}
}

// Reaper is the gcp provider's reaper side.
var _ provider.Reaper = (*Provider)(nil)

// DeletionOrder is the kinds Delete removes, the first first.
func (*Provider) DeletionOrder() []string { return slices.Clone(deletionOrder) }

// ownerNames are the names derived from an owner: the worker
// cluster's name and the hosting root's.
func ownerNames(owner string) []string {
	short := journal.ShortID(owner)
	return []string{workersPrefix + short, platformPrefix + short[:platformDigits]}
}

// belongsTo reports whether name is one of owner's derived names or starts
// with one followed by a dash.
func belongsTo(name, owner string) bool {
	return slices.ContainsFunc(ownerNames(owner), func(n string) bool { return name == n || strings.HasPrefix(name, n+"-") })
}

// ownsName refuses a network resource whose name does not derive from the
// resource's owner.
func (t target) ownsName() error {
	if !belongsTo(t.name, t.Owner) {
		return fmt.Errorf("%w: the %s's name is not derived from the owner", ErrRefused, t.Kind)
	}
	return nil
}

// parse checks that the resource's ID names a resource of the layout in the
// project, from host when the kind is a labelled one, and fills name and
// location.
func (t *target) parse(host string, layout []string) error {
	bad := fmt.Errorf("%w: the %s ID is malformed or names another project", ErrRefused, t.Kind)
	id := t.ID
	if strings.HasPrefix(id, "//") {
		h, rest, _ := strings.Cut(id[2:], "/")
		if host == "" || h != host {
			return bad
		}
		id = rest
	} else if host != "" {
		return bad
	}
	parts := strings.Split(id, "/")
	if len(parts) != len(layout)+3 || parts[0] != "projects" || parts[1] != t.project {
		return bad
	}
	for i, fixed := range layout {
		part := parts[2+i]
		switch {
		case fixed != "" && part != fixed:
			return bad
		case fixed == "" && !resName.MatchString(part):
			return bad
		case fixed == "":
			t.location = part
		}
	}
	t.name = parts[len(parts)-1]
	if !resName.MatchString(t.name) {
		return bad
	}
	return nil
}

// remove runs one gcloud delete in the project. A resource that does not
// exist is success.
func (p *Provider) remove(ctx context.Context, project string, args []string) error {
	_, stderr, err := p.cli.Run(ctx, "gcloud", slices.Concat(args, []string{"--project", project, "--quiet"})...)
	if err == nil {
		return nil
	}
	if errors.Is(err, command.ErrExit) && slices.ContainsFunc(presentMarkers, func(m string) bool { return strings.Contains(stderr, m) }) {
		return nil
	}
	return fmt.Errorf("gcp: delete %s: %w", args[0], err)
}

// until polls a describe until the resource does not exist, one PollInterval
// apart, or ctx ends.
func (p *Provider) until(ctx context.Context, describe []string) error {
	interval := p.interval()
	for {
		found, err := p.read(ctx, nil, presentMarkers, describe...)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("%w: %w", ErrNotDeleted, ctx.Err())
			}
			return fmt.Errorf("gcp: %s readback: %w", describe[0], err)
		}
		if !found {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrNotDeleted, ctx.Err())
		case <-time.After(interval):
		}
	}
}

// Delete removes r when its kind is in the deletion order, its ID names a
// resource of that kind in the project and r.Owner is a valid owner. A kind
// Google Cloud cannot label is deleted only by a name derived from the owner or
// by the owner's mark.
func (p *Provider) Delete(ctx context.Context, ids provider.Identifiers, r provider.Resource) error {
	rm, ok := removers[r.Kind]
	if !ok {
		return fmt.Errorf("%w: %s", ErrDeletionOrder, r.Kind)
	}
	if err := check(ids); err != nil {
		return err
	}
	if err := journal.CheckOwner(r.Owner); err != nil {
		return fmt.Errorf("%w: it names no valid owner", ErrRefused)
	}
	return rm.remove(ctx, p, target{Resource: r, project: projectOf(ids, r), ids: ids})
}

// removeBucket deletes a bucket and its objects.
func removeBucket(ctx context.Context, p *Provider, t target) error {
	name, ok := strings.CutPrefix(t.ID, "//storage.googleapis.com/")
	if !ok || !bucketRe.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("%w: the bucket ID is malformed", ErrRefused)
	}
	return p.remove(ctx, t.project, []string{"storage", "rm", "--recursive", "gs://" + name})
}

// removePeering deletes the service networking connection of an owner's
// network.
func removePeering(ctx context.Context, p *Provider, t target) error {
	if err := t.parse("", []string{"global", "networks"}); err != nil {
		return err
	}
	if err := t.ownsName(); err != nil {
		return err
	}
	return p.remove(ctx, t.project, []string{"services", "vpc-peerings", "delete", "--network", t.name, "--service", serviceNetwork})
}

// recordParts reads a record's ID, <type>/<name>, and requires a type the
// platform apply creates and a name that has one of the owner's short IDs
// as a label.
func recordParts(r provider.Resource) (typ, name string, err error) {
	typ, name, ok := strings.Cut(r.ID, "/")
	if !ok || !slices.Contains(recordTypes, typ) || !recordFQN.MatchString(name) {
		return "", "", fmt.Errorf("%w: the record ID is malformed", ErrRefused)
	}
	if !recordOwned(name, r.Owner) {
		return "", "", fmt.Errorf("%w: the record's name is not derived from the owner", ErrRefused)
	}
	return typ, name, nil
}

// recordOwned reports whether a label of name is the owner's short ID or
// its first digits.
func recordOwned(name, owner string) bool {
	short := journal.ShortID(owner)
	return slices.ContainsFunc(strings.Split(strings.TrimSuffix(name, "."), "."), func(l string) bool {
		return l == short || l == short[:platformDigits]
	})
}

// removeRecord deletes a record set in the test DNS zone.
func removeRecord(ctx context.Context, p *Provider, t target) error {
	zoneName := t.ids[DNSZoneKey]
	if zoneName == "" {
		return fmt.Errorf("%w: the identifiers name no DNS zone", ErrRefused)
	}
	typ, name, err := recordParts(t.Resource)
	if err != nil {
		return err
	}
	return p.remove(ctx, t.project, []string{"dns", "record-sets", "delete", name, "--type", typ, "--zone", zoneName})
}

// removeAccount deletes a service account whose display name or description
// carries the owner as a word. An account that cannot be described is not
// deleted.
func removeAccount(ctx context.Context, p *Provider, t target) error {
	email, ok := strings.CutPrefix(t.ID, "projects/"+t.project+"/serviceAccounts/")
	m := emailRe.FindStringSubmatch(email)
	if !ok || m == nil || m[1] != t.project {
		return fmt.Errorf("%w: the service account ID is malformed or names another project", ErrRefused)
	}
	var account struct {
		DisplayName string `json:"displayName"`
		Description string `json:"description"`
	}
	found, err := p.readInto(ctx, &account, "iam", "service-accounts", "describe", email, "--project", t.project)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if !slices.Contains(strings.Fields(account.DisplayName+" "+account.Description), t.Owner) {
		return fmt.Errorf("%w: the service account carries no mark of the owner", ErrRefused)
	}
	return p.remove(ctx, t.project, []string{"iam", "service-accounts", "delete", email})
}

// removeRole deletes the hosting root's custom role of the owner.
func removeRole(ctx context.Context, p *Provider, t target) error {
	id, ok := strings.CutPrefix(t.ID, "projects/"+t.project+"/roles/")
	if !ok || id != platformRole+journal.ShortID(t.Owner)[:platformDigits] {
		return fmt.Errorf("%w: the role's ID does not carry the owner's short ID", ErrRefused)
	}
	return p.remove(ctx, t.project, []string{"iam", "roles", "delete", id})
}

// poolOf is the pool ID a workload identity pool's ID in the project
// names: projects/<project>/locations/global/workloadIdentityPools/<pool>.
func poolOf(id, project string) (string, bool) {
	pool, ok := strings.CutPrefix(id, "projects/"+project+"/locations/global/workloadIdentityPools/")
	return pool, ok && name.MatchString(pool)
}

// federationPool is the ID of owner's relying-party pool.
func federationPool(owner string) string { return federationPrefix + journal.ShortID(owner) }

// removePool deletes the relying-party root's workload identity pool of
// the owner, which takes its providers with it. Google Cloud keeps a deleted
// pool for 30 days, in which a list no longer shows it.
func removePool(ctx context.Context, p *Provider, t target) error {
	pool, ok := poolOf(t.ID, t.project)
	if !ok || pool != federationPool(t.Owner) {
		return fmt.Errorf("%w: the pool's ID is not the owner's relying-party pool", ErrRefused)
	}
	return p.remove(ctx, t.project, []string{"iam", "workload-identity-pools", "delete", pool, "--location", "global"})
}

// readInto is read with the not-found markers of a describe.
func (p *Provider) readInto(ctx context.Context, v any, args ...string) (bool, error) {
	found, err := p.read(ctx, v, presentMarkers, args...)
	if err != nil {
		return false, fmt.Errorf("gcp: %s: %w", args[0], err)
	}
	return found, nil
}

// LabResources are the resources labelled with any owner in the main project
// and the federation project, except Cloud KMS keys and key rings, and then
// the kinds Google Cloud cannot label: networks, subnetworks and routers, a
// workload identity pool, a service account, the hosting root's custom
// role, the service networking connection of a network and the records of
// the test DNS zone; of those, the federation project holds only pools and
// service accounts. Each of those is attributed to an owner a label names
// when its name or mark derives from that owner. A network, subnetwork or
// router named for a cluster or the hosting root that no known owner
// derives is listed without an owner, which reap reports and never
// deletes. Any listing that fails fails the whole call.
func (p *Provider) LabResources(ctx context.Context, ids provider.Identifiers) ([]provider.Resource, error) {
	if err := check(ids); err != nil {
		return nil, err
	}
	assets, err := p.search(ctx, ids, journal.GCPOwnerLabel+":*")
	if err != nil {
		return nil, err
	}
	var out []provider.Resource
	owners := map[string]bool{}
	for _, a := range assets {
		owner := a.Labels[journal.GCPOwnerLabel]
		if strings.HasPrefix(a.AssetType, kmsAssetPrefix) || owner == "" {
			continue
		}
		kind := kindFor(a.AssetType)
		owners[owner] = true
		out = append(out, provider.Resource{
			Kind: kind, ID: a.Name, Scope: a.Location, Owner: owner,
			ExpiresAt: decodeExpiry(a.Labels[expiresAtLabel]), WorkflowRun: a.Labels[workflowRunLabel],
		})
	}
	known := make([]string, 0, len(owners))
	for o := range owners {
		known = append(known, o)
	}
	slices.Sort(known)
	unlabelled, err := p.unlabelled(ctx, ids, known)
	if err != nil {
		return nil, err
	}
	return append(out, unlabelled...), nil
}

// attribute is the known owner a name derives from, or "".
func attribute(name string, known []string) string {
	for _, o := range known {
		if belongsTo(name, o) {
			return o
		}
	}
	return ""
}

func derived(name string) bool {
	return strings.HasPrefix(name, workersPrefix) || strings.HasPrefix(name, platformPrefix)
}

// unlabelled lists the kinds Google Cloud cannot label and attributes them to the
// known owners: every kind in the main project, and the pools and service
// accounts in the federation project.
func (p *Provider) unlabelled(ctx context.Context, ids provider.Identifiers, known []string) ([]provider.Resource, error) {
	project := ids[ProjectIDKey]
	var out []provider.Resource
	var networks []struct {
		Name string `json:"name"`
	}
	if err := p.gcloud(ctx, &networks, "compute", "networks", "list", "--project", project); err != nil {
		return nil, err
	}
	for _, n := range networks {
		if !derived(n.Name) {
			continue
		}
		owner := attribute(n.Name, known)
		id := "projects/" + project + "/global/networks/" + n.Name
		out = append(out, provider.Resource{Kind: networkKind, ID: id, Scope: "global", Owner: owner})
		if owner == "" {
			continue
		}
		var peerings []struct {
			Peering string `json:"peering"`
		}
		if err := p.gcloud(ctx, &peerings, "services", "vpc-peerings", "list", "--network", n.Name,
			"--service", serviceNetwork, "--project", project); err != nil {
			return nil, err
		}
		if len(peerings) > 0 {
			out = append(out, provider.Resource{Kind: peeringKind, ID: id, Scope: "global", Owner: owner})
		}
	}
	for _, c := range []struct {
		kind, collection string
		args             []string
	}{
		{subnetKind, "subnetworks", []string{"compute", "networks", "subnets", "list"}},
		{routerKind, "routers", []string{"compute", "routers", "list"}},
	} {
		var items []struct{ Name, Region string }
		if err := p.gcloud(ctx, &items, append(c.args, "--project", project)...); err != nil {
			return nil, err
		}
		for _, it := range items {
			if !derived(it.Name) {
				continue
			}
			region := lastSegment(it.Region)
			out = append(out, provider.Resource{
				Kind: c.kind, ID: "projects/" + project + "/regions/" + region + "/" + c.collection + "/" + it.Name,
				Scope: region, Owner: attribute(it.Name, known),
			})
		}
	}
	pools, err := p.pools(ctx, project, known)
	if err != nil {
		return nil, err
	}
	out = append(out, pools...)
	rest, err := p.marked(ctx, ids, known)
	if err != nil {
		return nil, err
	}
	out = append(out, rest...)
	fed := ids[FederationProjectIDKey]
	if fed == "" {
		return out, nil
	}
	// The federation project holds only the relying-party root's kinds.
	if pools, err = p.pools(ctx, fed, known); err != nil {
		return nil, err
	}
	accounts, err := p.accounts(ctx, fed, known)
	if err != nil {
		return nil, err
	}
	return slices.Concat(out, pools, accounts), nil
}

// pools lists the relying-party root's workload identity pools, which
// Google Cloud cannot label: a pool named iwfed-<short ID> of a known owner is
// that owner's, and one of no known owner is listed without an owner. A
// deleted pool, which Google Cloud keeps for 30 days, is not listed.
func (p *Provider) pools(ctx context.Context, project string, known []string) ([]provider.Resource, error) {
	var pools []struct{ Name, State string }
	if err := p.gcloud(ctx, &pools, "iam", "workload-identity-pools", "list", "--location", "global", "--project", project); err != nil {
		return nil, err
	}
	var out []provider.Resource
	for _, pool := range pools {
		id := lastSegment(pool.Name)
		if !strings.HasPrefix(id, federationPrefix) || pool.State == deletedState {
			continue
		}
		owner := ""
		for _, o := range known {
			if id == federationPool(o) {
				owner = o
			}
		}
		out = append(out, provider.Resource{
			Kind: poolKind, ID: "projects/" + project + "/locations/global/workloadIdentityPools/" + id, Scope: "global", Owner: owner,
		})
	}
	return out, nil
}

// marked lists the main project's service accounts, custom roles and records
// an owner's mark or derived name ties to a known owner.
func (p *Provider) marked(ctx context.Context, ids provider.Identifiers, known []string) ([]provider.Resource, error) {
	project := ids[ProjectIDKey]
	var out []provider.Resource
	var accounts []struct{ Email, DisplayName, Description string }
	if err := p.gcloud(ctx, &accounts, "iam", "service-accounts", "list", "--project", project); err != nil {
		return nil, err
	}
	for _, a := range accounts {
		words := strings.Fields(a.DisplayName + " " + a.Description)
		for _, o := range known {
			// The relying-party root's accounts carry the owner's mark too;
			// one that lost it is still listed, and Delete then refuses it.
			if slices.Contains(words, o) || strings.HasPrefix(a.Email, federationPool(o)+"-") {
				out = append(out, provider.Resource{Kind: accountKind, ID: "projects/" + project + "/serviceAccounts/" + a.Email, Owner: o})
			}
		}
	}
	var roles []struct{ Name string }
	if err := p.gcloud(ctx, &roles, "iam", "roles", "list", "--project", project); err != nil {
		return nil, err
	}
	for _, r := range roles {
		for _, o := range known {
			if r.Name == "projects/"+project+"/roles/"+platformRole+journal.ShortID(o)[:platformDigits] {
				out = append(out, provider.Resource{Kind: roleKind, ID: r.Name, Owner: o})
			}
		}
	}
	zoneName := ids[DNSZoneKey]
	if zoneName == "" {
		return out, nil
	}
	var records []struct{ Name, Type string }
	if err := p.gcloud(ctx, &records, "dns", "record-sets", "list", "--zone", zoneName, "--project", project); err != nil {
		return nil, err
	}
	for _, rec := range records {
		for _, o := range known {
			if slices.Contains(recordTypes, rec.Type) && recordOwned(rec.Name, o) {
				out = append(out, provider.Resource{Kind: recordKind, ID: rec.Type + "/" + rec.Name, Owner: o})
			}
		}
	}
	return out, nil
}

// accounts lists the service accounts of the project whose display name or
// description carries a known owner as a word, or whose e-mail starts with
// that owner's relying-party pool ID and a dash. An account that lost its
// mark is still listed, and Delete then refuses it.
func (p *Provider) accounts(ctx context.Context, project string, known []string) ([]provider.Resource, error) {
	var accounts []struct{ Email, DisplayName, Description string }
	if err := p.gcloud(ctx, &accounts, "iam", "service-accounts", "list", "--project", project); err != nil {
		return nil, err
	}
	var out []provider.Resource
	for _, a := range accounts {
		words := strings.Fields(a.DisplayName + " " + a.Description)
		for _, o := range known {
			if slices.Contains(words, o) || strings.HasPrefix(a.Email, federationPool(o)+"-") {
				out = append(out, provider.Resource{Kind: accountKind, ID: "projects/" + project + "/serviceAccounts/" + a.Email, Owner: o})
			}
		}
	}
	return out, nil
}
