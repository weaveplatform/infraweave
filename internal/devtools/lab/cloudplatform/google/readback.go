package google

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/internal/cloudcli"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

var _ cloudplatform.ReadbackProvider = Provider{}

var (
	googleMissing = regexp.MustCompile(`(?m)^ERROR: \(gcloud\.[^)]+\) (?:NOT_FOUND:|(?:ResponseError|HTTPError): (?:code=)?404\b)`)
	resourcePart  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$`)
	fixtureBucket = regexp.MustCompile(`^iw-obj-[a-f0-9]{32}$`)
	hostBucket    = regexp.MustCompile(`^[a-f0-9]{8}$`)
	bucketMissing = regexp.MustCompile(
		`(?m)^ERROR: \(gcloud\.storage\.buckets\.describe\) (?:gs://[a-z0-9-]+ not found: 404\.$|NOT_FOUND:|(?:ResponseError|HTTPError): (?:code=)?404\b)`,
	)
)

// FindOwned searches Cloud Asset Inventory for resources with the run's label.
func (p Provider) FindOwned(ctx context.Context, ids map[string]string, owner string) ([]string, error) {
	if err := journal.CheckOwner(owner); err != nil {
		return nil, fmt.Errorf("invalid owner filter: %w", err)
	}
	var reply []struct {
		Name string `json:"name"`
	}
	if err := p.read(ctx, &reply, "asset", "search-all-resources", "--scope=projects/"+ids["project_id"],
		"--query=labels."+journal.GoogleOwnerLabel+"="+owner); err != nil {
		return nil, err
	}
	if reply == nil {
		return nil, fmt.Errorf("%w: incomplete Google Cloud owner search", cloudcli.ErrReply)
	}
	owned := make([]string, 0, len(reply))
	for _, resource := range reply {
		if !strings.HasPrefix(resource.Name, "//") || !strings.Contains(strings.TrimPrefix(resource.Name, "//"), "/") {
			return nil, fmt.Errorf("%w: unexpected resource in Google Cloud owner search", cloudcli.ErrReply)
		}
		owned = append(owned, resource.Name)
	}
	return owned, nil
}

// ClusterPresent reads the exact GKE cluster independently of its labels.
func (p Provider) ClusterPresent(ctx context.Context, ids map[string]string, name string) (bool, error) {
	return p.namedResource(ctx, name, "container", "clusters", "describe", name, "--location", ids["location"], "--project", ids["project_id"])
}

// ResourceState checks buckets, unlabelled network resources, node pools and
// KMS versions directly. Terraform state and the owner search cover other kinds.
func (p Provider) ResourceState(ctx context.Context, ids map[string]string, kind, id string) (cloudplatform.DeletionState, error) {
	project := ids["project_id"]
	switch kind {
	case "storage:bucket":
		name, ok := strings.CutPrefix(id, "projects/_/buckets/")
		suffix, scoped := strings.CutPrefix(name, project+"-iw-")
		hostMatches := scoped && projectID.MatchString(project) && hostBucket.MatchString(suffix)
		if !ok || (!fixtureBucket.MatchString(name) && !hostMatches) {
			return "", fmt.Errorf("%w: malformed Cloud Storage lab bucket ID", cloudcli.ErrReply)
		}
		return p.bucketState(ctx, ids, name)
	case "kms-crypto-key":
		return p.keyState(ctx, project, id)
	case "network", "compute:network":
		return p.globalCompute(ctx, project, id, "networks")
	case "global-address":
		return p.globalCompute(ctx, project, id, "addresses", "--global")
	case "subnetwork", "compute:subnetwork":
		return p.regionalCompute(ctx, project, id, "subnetworks", "subnets")
	case "compute:router":
		return p.regionalCompute(ctx, project, id, "routers", "routers")
	case "container:node-pool":
		return p.nodePoolState(ctx, project, id)
	case "service-networking-connection":
		return p.peeringState(ctx, project, id)
	default:
		return cloudplatform.ByOwnerTag, nil
	}
}

func (p Provider) bucketState(ctx context.Context, ids map[string]string, name string) (cloudplatform.DeletionState, error) {
	var reply struct {
		Name          string `json:"name"`
		ProjectNumber string `json:"projectNumber"`
	}
	present, err := cloudcli.Probe(ctx, p.Runner, "gcloud", bucketMissing, &reply, "storage", "buckets", "describe",
		"gs://"+name, "--raw", "--project", ids["project_id"], "--format=json", "--quiet")
	if present && (reply.Name != name || reply.ProjectNumber != ids["project_number"] || reply.ProjectNumber == "") {
		return "", fmt.Errorf("%w: Cloud Storage response did not identify the bucket and project", cloudcli.ErrReply)
	}
	return probed(present, err)
}

func (p Provider) globalCompute(ctx context.Context, project, id, group string, flags ...string) (cloudplatform.DeletionState, error) {
	parts, err := resourceID(id, project, "global", group, "")
	if err != nil {
		return "", err
	}
	name := parts[4]
	args := append([]string{"compute", group, "describe", name, "--project", project}, flags...)
	return probed(p.namedResource(ctx, name, args...))
}

func (p Provider) regionalCompute(ctx context.Context, project, id, collection, group string) (cloudplatform.DeletionState, error) {
	parts, err := resourceID(id, project, "regions", "", collection, "")
	if err != nil {
		return "", err
	}
	name := parts[5]
	return probed(p.namedResource(ctx, name, "compute", group, "describe", name, "--region", parts[3], "--project", project))
}

func (p Provider) nodePoolState(ctx context.Context, project, id string) (cloudplatform.DeletionState, error) {
	parts, err := resourceID(id, project, "locations", "", "clusters", "", "nodePools", "")
	if err != nil {
		return "", err
	}
	return probed(p.namedResource(ctx, parts[7], "container", "node-pools", "describe", parts[7],
		"--location", parts[3], "--cluster", parts[5], "--project", project))
}

func (p Provider) peeringState(ctx context.Context, project, id string) (cloudplatform.DeletionState, error) {
	network, service, _ := strings.Cut(strings.TrimPrefix(id, "/"), ":")
	if service != "servicenetworking.googleapis.com" {
		return "", fmt.Errorf("%w: unrecognized service network peering", cloudcli.ErrReply)
	}
	parts, err := resourceID(network, project, "global", "networks", "")
	if err != nil {
		return "", err
	}
	state, err := p.globalCompute(ctx, project, network, "networks")
	if err != nil || state == cloudplatform.Absent {
		return state, err
	}
	var connections []struct {
		Peering string `json:"peering"`
	}
	if err := p.read(ctx, &connections, "services", "vpc-peerings", "list", "--network", parts[4], "--service", service, "--project", project); err != nil {
		return "", err
	}
	if connections == nil {
		return "", fmt.Errorf("%w: incomplete service network peering response", cloudcli.ErrReply)
	}
	return probed(len(connections) != 0, nil)
}

func (p Provider) keyState(ctx context.Context, project, id string) (cloudplatform.DeletionState, error) {
	parts, err := resourceID(id, project, "locations", "", "keyRings", "", "cryptoKeys", "")
	if err != nil {
		return "", err
	}
	var versions []struct {
		Name        string    `json:"name"`
		State       string    `json:"state"`
		DestroyTime time.Time `json:"destroyTime"`
	}
	present, err := p.probe(ctx, &versions, "kms", "keys", "versions", "list", "--location", parts[3],
		"--keyring", parts[5], "--key", parts[7], "--project", project)
	if err != nil || !present {
		return probed(present, err)
	}
	if versions == nil {
		return "", fmt.Errorf("%w: incomplete KMS version response", cloudcli.ErrReply)
	}
	state := cloudplatform.Absent
	for _, version := range versions {
		if !strings.HasPrefix(version.Name, id+"/cryptoKeyVersions/") || version.State == "" {
			return "", fmt.Errorf("%w: the KMS response did not identify the key version", cloudcli.ErrReply)
		}
		switch version.State {
		case "DESTROYED":
		case "DESTROY_SCHEDULED":
			if version.DestroyTime.IsZero() {
				return "", fmt.Errorf("%w: the KMS version has no scheduled destruction time", cloudcli.ErrReply)
			}
			state = cloudplatform.Scheduled
		default:
			return cloudplatform.Present, nil
		}
	}
	return state, nil
}

func resourceID(raw, project string, shape ...string) ([]string, error) {
	parts := strings.Split(raw, "/")
	if len(parts) != len(shape)+2 || !slices.Equal(parts[:2], []string{"projects", project}) {
		return nil, fmt.Errorf("%w: inventory resource is outside the explicit project or has a malformed ID", cloudcli.ErrReply)
	}
	for i, value := range shape {
		if part := parts[i+2]; value != "" && value != part || value == "" && !resourcePart.MatchString(part) {
			return nil, fmt.Errorf("%w: malformed Google Cloud resource ID", cloudcli.ErrReply)
		}
	}
	return parts, nil
}

func (p Provider) namedResource(ctx context.Context, name string, args ...string) (bool, error) {
	var reply struct {
		Name string `json:"name"`
	}
	present, err := p.probe(ctx, &reply, args...)
	if present && reply.Name != name {
		return false, fmt.Errorf("%w: the response did not identify the resource", cloudcli.ErrReply)
	}
	return present, err
}

func (p Provider) probe(ctx context.Context, reply any, args ...string) (bool, error) {
	args = append(args, "--format=json", "--quiet")
	return cloudcli.Probe(ctx, p.Runner, "gcloud", googleMissing, reply, args...) //nolint:wrapcheck // Probe names the provider and command
}

func probed(present bool, err error) (cloudplatform.DeletionState, error) {
	if err != nil {
		return "", err
	}
	if present {
		return cloudplatform.Present, nil
	}
	return cloudplatform.Absent, nil
}
