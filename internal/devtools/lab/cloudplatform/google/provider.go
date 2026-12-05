package google

import (
	"context"
	"regexp"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/internal/cloudcli"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

// Provider checks one Google Cloud project using gcloud.
type Provider struct{ Runner command.Runner }

var _ cloudplatform.Provider = Provider{}

var (
	projectID     = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	projectNumber = regexp.MustCompile(`^[0-9]{6,20}$`)
	location      = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]$`)
)

// Identifiers returns the required Google Cloud identifiers and their syntax.
func (Provider) Identifiers() map[string]*regexp.Regexp {
	return map[string]*regexp.Regexp{"project_id": projectID, "project_number": projectNumber, "location": location}
}

// ValidFixtureCredential checks the test identity's private ADC file.
func (Provider) ValidFixtureCredential(ref string) bool {
	return cloudcli.PrivateCredentialPath(ref, false)
}

// ClusterCredential uses the GKE exec plugin with the cluster's CA and URL.
func (Provider) ClusterCredential(_ map[string]string, _ string) kube.Credential {
	return kube.Credential{Command: "gke-gcloud-auth-plugin", ProvideClusterInfo: true}
}

// CheckIdentity confirms the caller can describe the explicit active project.
func (p Provider) CheckIdentity(ctx context.Context, ids map[string]string) error {
	var reply struct {
		Number string `json:"projectNumber"`
		State  string `json:"lifecycleState"`
	}
	if err := p.read(ctx, &reply, "projects", "describe", ids["project_id"]); err != nil {
		return err
	}
	if reply.Number == "" || reply.Number != ids["project_number"] || reply.State != "ACTIVE" {
		return cloudcli.ErrAccount
	}
	return nil
}

// CheckQuota requires enough unused regional vCPUs for the suite.
func (p Provider) CheckQuota(ctx context.Context, ids map[string]string, vcpus int, _ bool) error {
	var reply struct {
		Quotas []struct {
			Metric string   `json:"metric"`
			Limit  *float64 `json:"limit"`
			Usage  *float64 `json:"usage"`
		} `json:"quotas"`
	}
	if err := p.read(ctx, &reply, "compute", "regions", "describe", ids["location"], "--project", ids["project_id"]); err != nil {
		return err
	}
	var found bool
	for _, q := range reply.Quotas {
		if q.Metric != "CPUS" {
			continue
		}
		if found || q.Limit == nil || q.Usage == nil || *q.Usage < 0 || *q.Limit-*q.Usage < float64(vcpus) {
			return cloudcli.ErrQuota
		}
		found = true
	}
	if !found {
		return cloudcli.ErrQuota
	}
	return nil
}

// CheckCluster confirms that the exact borrowed GKE cluster is running.
func (p Provider) CheckCluster(ctx context.Context, ids map[string]string, cluster cloudplatform.ClusterRequest) error {
	name := "projects/" + ids["project_id"] + "/locations/" + ids["location"] + "/clusters/" + cluster.Name
	if cluster.ExistingID == nil || *cluster.ExistingID != name {
		return cloudcli.ErrCluster
	}
	var reply struct {
		Status string `json:"status"`
	}
	if err := p.read(ctx, &reply, "container", "clusters", "describe", cluster.Name, "--location", ids["location"], "--project", ids["project_id"]); err != nil {
		return err
	}
	if reply.Status != "RUNNING" {
		return cloudcli.ErrCluster
	}
	return nil
}

func (p Provider) read(ctx context.Context, reply any, args ...string) error {
	args = append(args, "--format=json", "--quiet")
	return cloudcli.Read(ctx, p.Runner, "gcloud", reply, args...) //nolint:wrapcheck // Read names the provider and command
}
