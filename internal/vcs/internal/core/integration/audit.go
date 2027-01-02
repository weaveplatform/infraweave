package integration

import (
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// resourceTypes are the audit trail's resource types of the integrations, by
// provider.
var resourceTypes = map[string]string{
	AzureDevOps: "AZURE_DEVOPS_REPO_INTEGRATION", BitbucketCloud: "BITBUCKET_CLOUD_INTEGRATION",
	BitbucketDC: "BITBUCKET_DATACENTER_INTEGRATION", GitHubEnterprise: "GITHUB_ENTERPRISE_INTEGRATION",
	GitLab: "GITLAB_INTEGRATION",
}

// AuditResource names the integration id of provider in an audit entry of an
// operation that every provider shares.
func AuditResource(provider string, id kernel.ULID, name string) kernel.AuditResource {
	return audit.Resource(resourceTypes[provider], id, "", name)
}

// actions are the audit actions of a write to an integration, by provider:
// the API has one operation of each kind for every provider.
var actions = map[string]struct{ create, update, delete string }{
	AzureDevOps:      {audit.AzureDevopsRepoIntegrationCreate, audit.AzureDevopsRepoIntegrationUpdate, audit.AzureDevopsRepoIntegrationDelete},
	BitbucketCloud:   {audit.BitbucketCloudIntegrationCreate, audit.BitbucketCloudIntegrationUpdate, audit.BitbucketCloudIntegrationDelete},
	BitbucketDC:      {audit.BitbucketDatacenterIntegrationCreate, audit.BitbucketDatacenterIntegrationUpdate, audit.BitbucketDatacenterIntegrationDelete},
	GitHubEnterprise: {audit.GithubEnterpriseIntegrationCreate, audit.GithubEnterpriseIntegrationUpdate, audit.GithubEnterpriseIntegrationDelete},
	GitLab:           {audit.GitlabIntegrationCreate, audit.GitlabIntegrationUpdate, audit.GitlabIntegrationDelete},
}
