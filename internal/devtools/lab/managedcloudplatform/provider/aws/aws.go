package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// The identifier keys of the aws cloud.
const (
	AccountKey = "account_id"
	RegionKey  = "region"
	ZoneKey    = "lab_zone_id"
)

// ErrDifferentAccount is returned when the caller's credentials resolve to
// an account other than the one named.
var ErrDifferentAccount = errors.New("aws credentials resolve to a different account than the explicit inputs")

// ErrNoClusterSlot is returned when the account's EKS cluster quota leaves no
// room for one more cluster.
var ErrNoClusterSlot = errors.New("the EKS cluster quota has no headroom")

// The tags a lab resource carries besides its owner.
const (
	expiresAtTag   = "io.infraweave.lab.expires-at"
	workflowRunTag = "io.infraweave.lab.workflow-run"
)

// The Service Quotas codes of the running On-Demand Standard instance
// vCPUs and of the EKS clusters per Region.
// ref: https://docs.aws.amazon.com/eks/latest/userguide/service-quotas.html
const (
	vcpuQuotaCode    = "L-1216C47A"
	clusterQuotaCode = "L-1194D53C"
)

// pageSize is how many resources one tag search page holds; a page that
// is not the last answers a NextToken.
const pageSize = "500"

var keys = []provider.Key{
	{Name: AccountKey, Pattern: regexp.MustCompile(`^[0-9]{12}$`)},
	{Name: RegionKey, Pattern: regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)},
	{Name: ZoneKey, Pattern: regexp.MustCompile(`^Z[A-Z0-9]{1,31}$`), Optional: true},
}

// Provider is the aws cloud.
type Provider struct {
	cli         provider.CLI
	credentials string
}

var _ provider.Provider = (*Provider)(nil)

// New returns the aws provider running its commands through cli. The web
// identity token file is kept in credentialsDirectory.
func New(cli provider.CLI, credentialsDirectory string) *Provider {
	return &Provider{cli: cli, credentials: credentialsDirectory}
}

// ID is "aws".
func (*Provider) ID() string { return "aws" }

// TerraformName is "aws".
func (*Provider) TerraformName() string { return "aws" }

// Tools are the aws CLI and kubectl.
func (*Provider) Tools() []string { return []string{"aws", "kubectl"} }

// IdentifierKeys are the account, the region and optionally the lab's
// Route 53 zone.
func (*Provider) IdentifierKeys() []provider.Key { return append([]provider.Key(nil), keys...) }

// aws runs one aws command in the region as JSON and decodes its answer
// into v. A failure is ErrUnavailable.
func (p *Provider) aws(ctx context.Context, v any, region string, args ...string) error {
	args = append(args, "--region", region, "--output", "json")
	if err := p.cli.JSON(ctx, v, "aws", args...); err != nil {
		return fmt.Errorf("aws %s: %w", args[0], err)
	}
	return nil
}

// VerifyIdentity fails unless the caller's credentials resolve to the
// account of ids.
func (p *Provider) VerifyIdentity(ctx context.Context, ids provider.Identifiers) error {
	var who struct{ Account string }
	if err := p.cli.JSON(ctx, &who, "aws", "sts", "get-caller-identity", "--output", "json"); err != nil {
		return fmt.Errorf("aws credentials are missing or cannot be verified: %w", err)
	}
	if who.Account == "" || who.Account != ids[AccountKey] {
		return ErrDifferentAccount
	}
	return nil
}

type quota struct {
	Quota *struct{ Value float64 }
}

func (q quota) value() (int, error) {
	if q.Quota == nil || math.IsNaN(q.Quota.Value) || q.Quota.Value < 0 || q.Quota.Value > math.MaxInt32 {
		return 0, fmt.Errorf("%w: aws service-quotas answered no usable quota", provider.ErrUnavailable)
	}
	return int(q.Quota.Value), nil
}

// AvailableVCPUs is the regional running On-Demand Standard vCPU quota. It
// fails unless the account's EKS cluster quota leaves a slot for one more
// cluster.
func (p *Provider) AvailableVCPUs(ctx context.Context, ids provider.Identifiers) (int, error) {
	region := ids[RegionKey]
	var vcpus, clusters quota
	if err := p.aws(ctx, &vcpus, region, "service-quotas", "get-service-quota", "--service-code", "ec2", "--quota-code", vcpuQuotaCode); err != nil {
		return 0, err
	}
	if err := p.aws(ctx, &clusters, region, "service-quotas", "get-service-quota", "--service-code", "eks", "--quota-code", clusterQuotaCode); err != nil {
		return 0, err
	}
	var listed struct{ Clusters []string }
	if err := p.aws(ctx, &listed, region, "eks", "list-clusters"); err != nil {
		return 0, err
	}
	headroom, err := vcpus.value()
	if err != nil {
		return 0, err
	}
	limit, err := clusters.value()
	if err != nil {
		return 0, err
	}
	if limit-len(listed.Clusters) < 1 {
		return 0, ErrNoClusterSlot
	}
	return headroom, nil
}

// DeclaredVCPUs declares nothing: EKS Auto Mode's built-in node pool has
// no limit.
func (*Provider) DeclaredVCPUs(context.Context, provider.Identifiers, map[string]json.RawMessage) (int, bool, error) {
	return 0, false, nil
}

// RunningVCPUs is the vCPUs of the pending and running instances tagged
// with owner.
func (p *Provider) RunningVCPUs(ctx context.Context, ids provider.Identifiers, owner string) (int, error) {
	var answer struct {
		Reservations []struct {
			Instances []struct {
				CpuOptions struct{ CoreCount, ThreadsPerCore int }
			}
		}
	}
	err := p.aws(ctx, &answer, ids[RegionKey], "ec2", "describe-instances", "--filters",
		"Name=tag:"+journal.OwnerLabel+",Values="+owner, "Name=instance-state-name,Values=pending,running")
	if err != nil {
		return 0, err
	}
	total := 0
	for _, r := range answer.Reservations {
		for _, i := range r.Instances {
			total += i.CpuOptions.CoreCount * i.CpuOptions.ThreadsPerCore
		}
	}
	return total, nil
}

// Cluster reads back the EKS cluster called name: ResourceNotFoundException
// is absent, ACTIVE is ready and any other status is not ready.
func (p *Provider) Cluster(ctx context.Context, ids provider.Identifiers, name string) (provider.ClusterState, error) {
	var answer struct{ Cluster struct{ Status string } }
	found, err := p.read(ctx, &answer, ids[RegionKey], []string{"ResourceNotFoundException"}, "eks", "describe-cluster", "--name", name)
	switch {
	case err != nil:
		return provider.ClusterAbsent, err
	case !found:
		return provider.ClusterAbsent, nil
	case answer.Cluster.Status == "ACTIVE":
		return provider.ClusterReady, nil
	}
	return provider.ClusterNotReady, nil
}

// ClusterID is the cluster's ARN.
func (*Provider) ClusterID(ids provider.Identifiers, name string) string {
	return "arn:aws:eks:" + ids[RegionKey] + ":" + ids[AccountKey] + ":cluster/" + name
}

// ClusterCredential is the aws CLI's eks get-token, which kubectl runs for
// a token on each connection.
func (*Provider) ClusterCredential(ids provider.Identifiers, name string) kube.Credential {
	return kube.Credential{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", name, "--region", ids[RegionKey], "--output", "json"}}
}

// read runs one aws command in region and decodes its answer into v. A
// command that fails with one of missing in its standard error found
// nothing and returns found false; any other failure, or an answer that is
// not JSON, is ErrUnavailable.
func (p *Provider) read(ctx context.Context, v any, region string, missing []string, args ...string) (found bool, err error) {
	args = append(args, "--region", region, "--output", "json")
	out, stderr, err := p.cli.Run(ctx, "aws", args...)
	if err != nil {
		if errors.Is(err, command.ErrExit) && containsAny(stderr, missing) {
			return false, nil
		}
		return false, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	if err := json.Unmarshal(out, v); err != nil {
		return false, fmt.Errorf("%w: aws %s answered malformed JSON", provider.ErrUnavailable, args[0])
	}
	return true, nil
}

func containsAny(s string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// Owned are the resources tagged with owner that their service still
// reports, in the order the tag search lists them. The search is read a
// page at a time.
func (p *Provider) Owned(ctx context.Context, ids provider.Identifiers, owner string) ([]provider.Resource, error) {
	region := ids[RegionKey]
	var found []provider.Resource
	token := ""
	for {
		args := []string{"resourcegroupstaggingapi", "get-resources", "--tag-filters", "Key=" + journal.OwnerLabel + ",Values=" + owner, "--max-items", pageSize}
		if token != "" {
			args = append(args, "--starting-token", token)
		}
		var page struct {
			ResourceTagMappingList []struct {
				ResourceARN string
				Tags        []struct{ Key, Value string }
			}
			NextToken string
		}
		if err := p.aws(ctx, &page, region, args...); err != nil {
			return nil, err
		}
		for _, hit := range page.ResourceTagMappingList {
			r := provider.Resource{Kind: kindOf(hit.ResourceARN), ID: hit.ResourceARN, Scope: region, Owner: owner}
			for _, t := range hit.Tags {
				switch t.Key {
				case expiresAtTag:
					r.ExpiresAt = t.Value
				case workflowRunTag:
					r.WorkflowRun = t.Value
				}
			}
			here, err := p.Present(ctx, ids, r)
			if err != nil {
				return nil, err
			}
			if here {
				found = append(found, r)
			}
		}
		if page.NextToken == "" {
			return found, nil
		}
		token = page.NextToken
	}
}

// Present reads r back from its own service by its ARN. A kind with no
// readback is present: an unknown never counts as absent.
func (p *Provider) Present(ctx context.Context, ids provider.Identifiers, r provider.Resource) (bool, error) {
	service, kind, name, ok := splitARN(r.ID)
	if !ok {
		return true, nil
	}
	entry, ok := readbacks[[2]string{service, kind}]
	if !ok || name == "" {
		return true, nil
	}
	var body json.RawMessage
	found, err := p.read(ctx, &body, ids[RegionKey], entry.missing, append([]string{service}, entry.command(r.ID, name)...)...)
	if err != nil {
		return false, fmt.Errorf("%w: aws %s %s readback was refused or answered malformed JSON", provider.ErrUnavailable, service, kind)
	}
	if !found {
		return false, nil
	}
	gone, err := entry.gone(body)
	if err != nil {
		return false, fmt.Errorf("%w: aws %s %s readback answered an incomplete document", provider.ErrUnavailable, service, kind)
	}
	return !gone, nil
}

// splitARN is an ARN's service, its resource type and what follows the
// type; ok is false for a string that is not an ARN.
func splitARN(arn string) (service, kind, name string, ok bool) {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 {
		return "", "", "", false
	}
	kind, name, _ = strings.Cut(parts[5], "/")
	return parts[2], kind, name, true
}

// kindOf is a resource's kind, its service and resource type.
func kindOf(arn string) string {
	service, kind, _, ok := splitARN(arn)
	if !ok {
		return arn
	}
	return service + ":" + kind
}
