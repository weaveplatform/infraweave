package azure

import (
	"context"
	"regexp"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/internal/cloudcli"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

// Provider checks one Azure subscription using the Azure CLI.
type Provider struct {
	Runner               command.Runner
	FixtureResourceGroup bool
}

var _ cloudplatform.Provider = Provider{}

var (
	id            = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	location      = regexp.MustCompile(`^[a-z0-9]{2,40}$`)
	resourceGroup = regexp.MustCompile(`^[A-Za-z0-9._()-]{1,90}$`)
	aksID         = regexp.MustCompile(`(?i)^/subscriptions/([^/]+)/resourceGroups/([^/]+)/providers/Microsoft\.ContainerService/managedClusters/([^/]+)$`)
)

// Identifiers returns the required Azure identifiers and their syntax.
func (Provider) Identifiers() map[string]*regexp.Regexp {
	return map[string]*regexp.Regexp{"tenant_id": id, "subscription_id": id, "location": location, "resource_group_name": resourceGroup}
}

// ValidFixtureCredential checks the test identity's private Azure CLI directory.
func (Provider) ValidFixtureCredential(ref string) bool {
	return cloudcli.PrivateCredentialPath(ref, true)
}

// ClusterCredential obtains an Entra token for AKS from the Azure CLI login.
func (Provider) ClusterCredential(_ map[string]string, _ string) kube.Credential {
	// ref: https://learn.microsoft.com/en-us/azure/aks/kubelogin-authentication
	const aksServerID = "6dae42f8-4368-4678-94ff-3960e28e3630"
	return kube.Credential{Command: "kubelogin", Args: []string{"get-token", "--login", "azurecli", "--server-id", aksServerID}}
}

// CheckIdentity confirms the subscription and tenant seen by the Azure CLI.
func (p Provider) CheckIdentity(ctx context.Context, ids map[string]string) error {
	var reply struct {
		ID     string `json:"id"`
		Tenant string `json:"tenantId"`
	}
	if err := p.read(ctx, &reply, "account", "show", "--subscription", ids["subscription_id"]); err != nil {
		return err
	}
	if reply.ID == "" || reply.Tenant == "" || reply.ID != ids["subscription_id"] || reply.Tenant != ids["tenant_id"] {
		return cloudcli.ErrAccount
	}
	return nil
}

// CheckQuota requires enough unused regional vCPUs for the suite.
func (p Provider) CheckQuota(ctx context.Context, ids map[string]string, vcpus int, _ bool) error {
	var reply []struct {
		Name struct {
			Value string `json:"value"`
		} `json:"name"`
		Limit *int `json:"limit"`
		Usage *int `json:"currentValue"`
	}
	if err := p.read(ctx, &reply, "vm", "list-usage", "--location", ids["location"], "--subscription", ids["subscription_id"]); err != nil {
		return err
	}
	var found bool
	for _, q := range reply {
		if q.Name.Value != "cores" {
			continue
		}
		if found || q.Limit == nil || q.Usage == nil || *q.Usage < 0 || *q.Limit < *q.Usage || *q.Limit-*q.Usage < vcpus {
			return cloudcli.ErrQuota
		}
		found = true
	}
	if !found {
		return cloudcli.ErrQuota
	}
	return nil
}

// CheckCluster confirms that the exact borrowed AKS cluster is running.
func (p Provider) CheckCluster(ctx context.Context, ids map[string]string, cluster cloudplatform.ClusterRequest) error {
	if cluster.ExistingID == nil {
		return cloudcli.ErrCluster
	}
	parts := aksID.FindStringSubmatch(*cluster.ExistingID)
	if parts == nil || !strings.EqualFold(parts[1], ids["subscription_id"]) || !resourceGroup.MatchString(parts[2]) ||
		!strings.EqualFold(parts[3], cluster.Name) {
		return cloudcli.ErrCluster
	}
	var reply struct {
		ID    string `json:"id"`
		State string `json:"provisioningState"`
		Power struct {
			Code string `json:"code"`
		} `json:"powerState"`
	}
	if err := p.read(ctx, &reply, "aks", "show", "--subscription", ids["subscription_id"], "--resource-group", parts[2], "--name", cluster.Name); err != nil {
		return err
	}
	if !strings.EqualFold(reply.ID, *cluster.ExistingID) || reply.State != "Succeeded" || reply.Power.Code != "Running" {
		return cloudcli.ErrCluster
	}
	return nil
}

func (p Provider) read(ctx context.Context, reply any, args ...string) error {
	args = append(args, "--output", "json", "--only-show-errors")
	return cloudcli.Read(ctx, p.Runner, "az", reply, args...) //nolint:wrapcheck // Read names the provider and command
}
