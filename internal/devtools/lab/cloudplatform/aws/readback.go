package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/arn"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/internal/cloudcli"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

var _ cloudplatform.ReadbackProvider = Provider{}

var (
	eksMissing    = regexp.MustCompile(`(?m)^An error occurred \(ResourceNotFoundException\) when calling the DescribeCluster operation:`)
	kmsMissing    = regexp.MustCompile(`(?m)^An error occurred \(NotFoundException\) when calling the DescribeKey operation:`)
	secretMissing = regexp.MustCompile(`(?m)^An error occurred \(ResourceNotFoundException\) when calling the DescribeSecret operation:`)
	bucketMissing = regexp.MustCompile(`(?m)^An error occurred \(NoSuchBucket\) when calling the GetBucketTagging operation:`)
	fixtureBucket = regexp.MustCompile(`^iw-obj-[a-f0-9]{32}$`)
	hostBucket    = regexp.MustCompile(`^iwlab-[a-f0-9]{10}$`)
	gatewayAbsent = regexp.MustCompile(`(?m)^An error occurred \(NotFoundException\) when calling the Get(?:Api|VpcLink) operation:`)
	gatewayID     = regexp.MustCompile(`^[a-z0-9]{1,32}$`)
)

// FindOwned searches the selected region for resources with the run's tag.
func (p Provider) FindOwned(ctx context.Context, ids map[string]string, owner string) ([]string, error) {
	if err := journal.CheckOwner(owner); err != nil {
		return nil, fmt.Errorf("invalid owner filter: %w", err)
	}
	var response struct {
		Resources []struct {
			ARN string `json:"ResourceARN"` //nolint:tagliatelle // AWS CLI key
		} `json:"ResourceTagMappingList"` //nolint:tagliatelle // AWS CLI key
		Next string `json:"PaginationToken"` //nolint:tagliatelle // AWS CLI key
	}
	if err := p.read(ctx, &response, "resourcegroupstaggingapi", "get-resources", "--region", ids["region"],
		"--tag-filters", "Key="+journal.OwnerLabel+",Values="+owner); err != nil {
		return nil, err
	}
	if response.Resources == nil || response.Next != "" {
		return nil, fmt.Errorf("%w: incomplete AWS owner search", cloudcli.ErrReply)
	}
	owned := make([]string, 0, len(response.Resources))
	for _, resource := range response.Resources {
		id, err := arn.Parse(resource.ARN)
		if err != nil || id.AccountID != "" && id.AccountID != ids["account_id"] {
			return nil, fmt.Errorf("%w: unexpected resource in AWS owner search", cloudcli.ErrReply)
		}
		owned = append(owned, resource.ARN)
	}
	return owned, nil
}

// ClusterPresent reads the exact EKS cluster independently of its tags.
func (p Provider) ClusterPresent(ctx context.Context, ids map[string]string, name string) (bool, error) {
	var response struct {
		Cluster struct {
			Name string `json:"name"`
		} `json:"cluster"`
	}
	present, err := p.probe(ctx, eksMissing, &response, "eks", "describe-cluster", "--region", ids["region"], "--name", name)
	if present && response.Cluster.Name != name {
		return false, fmt.Errorf("%w: the EKS response did not identify the cluster", cloudcli.ErrReply)
	}
	return present, err
}

// ResourceState directly verifies buckets and deferred deletion of keys and secrets.
func (p Provider) ResourceState(ctx context.Context, ids map[string]string, kind, id string) (cloudplatform.DeletionState, error) {
	switch kind {
	case "s3:bucket":
		name, ok := strings.CutPrefix(id, "arn:aws:s3:::")
		host, scoped := strings.CutSuffix(name, "-"+ids["account_id"]+"-"+ids["region"])
		hostMatches := scoped && hostBucket.MatchString(host)
		if !ok || (!fixtureBucket.MatchString(name) && !hostMatches) {
			return "", fmt.Errorf("%w: malformed S3 lab bucket ARN", cloudcli.ErrReply)
		}
		return p.bucketState(ctx, ids, name)
	case "kms:key":
		if !regionalARN(id, ids, "kms", "key/") {
			return "", fmt.Errorf("%w: KMS key is outside the explicit account or region", cloudcli.ErrReply)
		}
		return p.keyState(ctx, ids["region"], id)
	case "secretsmanager:secret":
		if !regionalARN(id, ids, "secretsmanager", "secret:") {
			return "", fmt.Errorf("%w: secret is outside the explicit account or region", cloudcli.ErrReply)
		}
		return p.secretState(ctx, ids["region"], id)
	case "apigateway:api":
		return p.gatewayState(ctx, ids["region"], id, "/apis/", "get-api", "--api-id")
	case "apigateway:vpc-link":
		return p.gatewayState(ctx, ids["region"], id, "/vpclinks/", "get-vpc-link", "--vpc-link-id")
	default:
		return cloudplatform.ByOwnerTag, nil
	}
}

func (p Provider) gatewayState(ctx context.Context, region, id, path, operation, flag string) (cloudplatform.DeletionState, error) {
	resource, err := arn.Parse(id)
	name, ok := strings.CutPrefix(resource.Resource, path)
	if err != nil || !ok || !gatewayID.MatchString(name) || resource.Service != "apigateway" || resource.Region != region || resource.AccountID != "" {
		return "", fmt.Errorf("%w: API Gateway resource is outside the selected region or path", cloudcli.ErrReply)
	}
	var response struct {
		API     string `json:"ApiId"`     //nolint:tagliatelle // AWS CLI key
		VPCLink string `json:"VpcLinkId"` //nolint:tagliatelle // AWS CLI key
	}
	present, err := p.probe(ctx, gatewayAbsent, &response, "apigatewayv2", operation, "--region", region, flag, name)
	if err != nil {
		return "", err
	}
	if !present {
		return cloudplatform.Absent, nil
	}
	actual := response.API
	if operation == "get-vpc-link" {
		actual = response.VPCLink
	}
	if actual != name {
		return "", fmt.Errorf("%w: API Gateway did not identify the requested resource", cloudcli.ErrReply)
	}
	return cloudplatform.Present, nil
}

func (p Provider) bucketState(ctx context.Context, ids map[string]string, name string) (cloudplatform.DeletionState, error) {
	var reply struct {
		Tags []json.RawMessage `json:"TagSet"` //nolint:tagliatelle // AWS CLI key
	}
	present, err := p.probe(ctx, bucketMissing, &reply, "s3api", "get-bucket-tagging", "--region", ids["region"],
		"--bucket", name, "--expected-bucket-owner", ids["account_id"])
	if err != nil {
		return "", err
	}
	if !present {
		return cloudplatform.Absent, nil
	}
	if reply.Tags == nil {
		return "", fmt.Errorf("%w: incomplete S3 bucket tag response", cloudcli.ErrReply)
	}
	return cloudplatform.Present, nil
}

func regionalARN(raw string, ids map[string]string, service, prefix string) bool {
	id, err := arn.Parse(raw)
	return err == nil && id.AccountID == ids["account_id"] && id.Region == ids["region"] &&
		id.Service == service && strings.HasPrefix(id.Resource, prefix) && len(id.Resource) > len(prefix)
}

func (p Provider) keyState(ctx context.Context, region, id string) (cloudplatform.DeletionState, error) {
	var response struct {
		Key struct {
			ARN        string           `json:"Arn"`          //nolint:tagliatelle // AWS CLI key
			State      string           `json:"KeyState"`     //nolint:tagliatelle // AWS CLI key
			DeleteDate *json.RawMessage `json:"DeletionDate"` //nolint:tagliatelle // AWS CLI key
		} `json:"KeyMetadata"` //nolint:tagliatelle // AWS CLI key
	}
	present, err := p.probe(ctx, kmsMissing, &response, "kms", "describe-key", "--region", region, "--key-id", id)
	if err != nil {
		return "", err
	}
	if !present {
		return cloudplatform.Absent, nil
	}
	if response.Key.ARN != id || response.Key.State == "" {
		return "", fmt.Errorf("%w: KMS response did not identify the key", cloudcli.ErrReply)
	}
	if response.Key.State == "PendingDeletion" {
		return deletionState(response.Key.DeleteDate)
	}
	return cloudplatform.Present, nil
}

func (p Provider) secretState(ctx context.Context, region, id string) (cloudplatform.DeletionState, error) {
	var response struct {
		ARN        string           `json:"ARN"`         //nolint:tagliatelle // AWS CLI key
		DeleteDate *json.RawMessage `json:"DeletedDate"` //nolint:tagliatelle // AWS CLI key
	}
	present, err := p.probe(ctx, secretMissing, &response, "secretsmanager", "describe-secret", "--region", region, "--secret-id", id)
	if err != nil {
		return "", err
	}
	if !present {
		return cloudplatform.Absent, nil
	}
	if response.ARN != id {
		return "", fmt.Errorf("%w: Secrets Manager response did not identify the secret", cloudcli.ErrReply)
	}
	return deletionState(response.DeleteDate)
}

// The AWS CLI defaults to ISO 8601 and can also return wire-format Unix
// seconds. Only an explicit, valid timestamp proves scheduled deletion.
func deletionState(raw *json.RawMessage) (cloudplatform.DeletionState, error) {
	if raw == nil {
		return cloudplatform.Present, nil
	}
	var timestamp time.Time
	if json.Unmarshal(*raw, &timestamp) == nil && timestamp.Unix() > 0 {
		return cloudplatform.Scheduled, nil
	}
	var seconds float64
	const latestUnixTimestamp = 253402300800 // First second of year 10000.
	if json.Unmarshal(*raw, &seconds) == nil && seconds > 0 && seconds < latestUnixTimestamp {
		return cloudplatform.Scheduled, nil
	}
	return "", fmt.Errorf("%w: AWS returned an invalid scheduled deletion timestamp", cloudcli.ErrReply)
}

func (p Provider) probe(ctx context.Context, missing *regexp.Regexp, reply any, args ...string) (bool, error) {
	args = append(args, "--output", "json", "--no-cli-pager")
	return cloudcli.Probe(ctx, p.Runner, "aws", missing, reply, args...) //nolint:wrapcheck // Probe names the provider and command
}
