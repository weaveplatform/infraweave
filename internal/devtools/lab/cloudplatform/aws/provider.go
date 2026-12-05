package aws

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/internal/cloudcli"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

// Provider checks one AWS account using the AWS CLI.
type Provider struct{ Runner command.Runner }

var _ cloudplatform.Provider = Provider{}

var (
	accountID = regexp.MustCompile(`^[0-9]{12}$`)
	region    = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)
	profile   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
)

// Identifiers returns the required AWS identifiers and their syntax.
func (Provider) Identifiers() map[string]*regexp.Regexp {
	return map[string]*regexp.Regexp{"account_id": accountID, "region": region}
}

// ValidFixtureCredential accepts a named AWS CLI profile.
func (Provider) ValidFixtureCredential(ref string) bool { return profile.MatchString(ref) }

// ClusterCredential uses the current AWS identity for each EKS token.
func (Provider) ClusterCredential(ids map[string]string, cluster string) kube.Credential {
	return kube.Credential{Command: "aws", Args: []string{
		"eks", "get-token", "--cluster-name", cluster, "--region", ids["region"],
		"--output", "json", "--no-cli-pager",
	}}
}

// CheckIdentity confirms the AWS CLI is authenticated to the suite's account.
func (p Provider) CheckIdentity(ctx context.Context, ids map[string]string) error {
	var reply struct {
		Account string `json:"Account"` //nolint:tagliatelle // AWS CLI key
	}
	if err := p.read(ctx, &reply, "sts", "get-caller-identity", "--region", ids["region"]); err != nil {
		return err
	}
	if reply.Account == "" || reply.Account != ids["account_id"] {
		return cloudcli.ErrAccount
	}
	return nil
}

// CheckQuota checks the regional On-Demand Standard vCPU allocation and,
// for a new cluster, the EKS cluster quota.
func (p Provider) CheckQuota(ctx context.Context, ids map[string]string, vcpus int, createCluster bool) error {
	region := ids["region"]
	limit, err := p.quota(ctx, region, "ec2", "L-1216C47A")
	if err != nil {
		return err
	}
	if limit < float64(vcpus) {
		return cloudcli.ErrQuota
	}
	if !createCluster {
		return nil
	}
	limit, err = p.quota(ctx, region, "eks", "L-1194D53C")
	if err != nil {
		return err
	}
	var reply struct {
		Clusters *[]string `json:"clusters"`
	}
	if err := p.read(ctx, &reply, "eks", "list-clusters", "--region", region); err != nil {
		return err
	}
	if reply.Clusters == nil || limit-float64(len(*reply.Clusters)) < 1 {
		return errClusterQuota
	}
	return nil
}

var errClusterQuota = errors.New("the regional EKS cluster quota has no headroom")

func (p Provider) quota(ctx context.Context, region, service, code string) (float64, error) {
	var reply struct {
		Quota struct {
			Value *float64 `json:"Value"` //nolint:tagliatelle // AWS CLI key
		} `json:"Quota"` //nolint:tagliatelle // AWS CLI key
	}
	if err := p.read(ctx, &reply, "service-quotas", "get-service-quota", "--service-code", service,
		"--quota-code", code, "--region", region); err != nil {
		return 0, err
	}
	if reply.Quota.Value == nil {
		return 0, fmt.Errorf("%w: quota value missing", cloudcli.ErrReply)
	}
	return *reply.Quota.Value, nil
}

// CheckCluster confirms that the exact borrowed EKS cluster is active.
func (p Provider) CheckCluster(ctx context.Context, ids map[string]string, cluster cloudplatform.ClusterRequest) error {
	var reply struct {
		Cluster struct {
			ARN    string `json:"arn"`
			Status string `json:"status"`
		} `json:"cluster"`
	}
	if err := p.read(ctx, &reply, "eks", "describe-cluster", "--name", cluster.Name, "--region", ids["region"]); err != nil {
		return err
	}
	if cluster.ExistingID == nil || reply.Cluster.ARN != *cluster.ExistingID || reply.Cluster.Status != "ACTIVE" {
		return cloudcli.ErrCluster
	}
	return nil
}

func (p Provider) read(ctx context.Context, reply any, args ...string) error {
	args = append(args, "--output", "json", "--no-cli-pager")
	return cloudcli.Read(ctx, p.Runner, "aws", reply, args...) //nolint:wrapcheck // Read names the provider and command
}
