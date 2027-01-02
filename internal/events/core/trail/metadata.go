package trail

import (
	"cmp"
	"encoding/json"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// kind is the API's metadata type of a resource type, with its fields.
type kind struct {
	name   string
	fields []string
}

var named = []string{"id", "name"}

// kinds are the metadata types of the resource types an account's entries
// name. NOTIFICATION has none.
//
// ref: report 19 § "Resource types and metadata"
var kinds = map[string]kind{
	"ACCOUNT":                          {"AuditTrailAccountMetadata", []string{"subdomain"}},
	"API_KEY":                          {"AuditTrailAPIKeyMetadata", []string{"id"}},
	"API_KEY_ROLE_BINDING":             {"AuditTrailAPIKeyRoleBindingMetadata", []string{"apiKeyULID", "roleULID", "spaceULID"}},
	"AWS_INTEGRATION":                  {"AuditTrailAWSIntegrationMetadata", named},
	"AZURE_DEVOPS_REPO_INTEGRATION":    {"AuditTrailAzureDevOpsRepoIntegrationMetadata", named},
	"AZURE_INTEGRATION":                {"AuditTrailAzureIntegrationMetadata", named},
	"BITBUCKET_CLOUD_INTEGRATION":      {"AuditTrailBitbucketCloudIntegrationMetadata", named},
	"BITBUCKET_DATACENTER_INTEGRATION": {"AuditTrailBitbucketDatacenterIntegrationMetadata", named},
	"CONTEXT":                          {"AuditTrailContextMetadata", named},
	"DRIFT_DETECTION_INTEGRATION":      {"AuditTrailDriftDetectionIntegrationMetadata", []string{"id", "stackId"}},
	"EXTERNAL_INTEGRATION":             {"AuditTrailExternalIntegrationMetadata", named},
	"GITHUB_ENTERPRISE_INTEGRATION":    {"AuditTrailGithubEnterpriseIntegrationMetadata", named},
	"GITLAB_INTEGRATION":               {"AuditTrailGitlabIntegrationMetadata", named},
	"GPG_KEY":                          {"AuditTrailGPGKeyMetadata", named},
	"MODULE":                           {"AuditTrailModuleMetadata", named},
	"NAMED_WEBHOOKS_INTEGRATION":       {"AuditTrailNamedWebhooksIntegrationMetadata", named},
	"POLICY":                           {"AuditTrailPolicyMetadata", named},
	"ROLE":                             {"AuditTrailRoleMetadata", []string{"id", "name", "slug"}},
	"RUN":                              {"AuditTrailRunMetadata", []string{"id", "stackId"}},
	"SCHEDULED_DELETE":                 {"AuditTrailScheduledDeleteMetadata", []string{"id", "stackId"}},
	"SCHEDULED_RUN":                    {"AuditTrailScheduledRunMetadata", []string{"id", "stackId"}},
	"SCHEDULED_TASK":                   {"AuditTrailScheduledTaskMetadata", []string{"id", "stackId"}},
	"SESSION":                          {"AuditTrailSessionMetadata", []string{"id"}},
	"SPACE":                            {"AuditTrailSpaceMetadata", named},
	"STACK":                            {"AuditTrailStackMetadata", named},
	"STACK_DEPENDENCY":                 {"AuditTrailStackDependencyMetadata", []string{"id", "stackId", "stackName", "dependsOnStackId", "dependsOnStackName"}},
	"STACK_ROLE_BINDING":               {"AuditTrailStackRoleBindingMetadata", []string{"id", "roleULID", "spaceID", "stackID", "stackName"}},
	"TASK":                             {"AuditTrailTaskMetadata", []string{"id", "stackId"}},
	"TERRAFORM_PROVIDER":               {"AuditTrailTerraformProviderMetadata", []string{"type"}},
	"TERRAFORM_PROVIDER_VERSION":       {"AuditTrailTerraformProviderVersionMetadata", []string{"id", "type", "versionNumber"}},
	"USER":                             {"AuditTrailUserMetadata", []string{"username"}},
	"USER_GROUP":                       {"AuditTrailUserGroupMetadata", named},
	"USER_GROUP_INTEGRATION":           {"AuditTrailUserGroupIntegrationMetadata", named},
	"USER_GROUP_ROLE_BINDING":          {"AuditTrailUserGroupRoleBindingMetadata", []string{"id", "roleULID", "spaceID", "userGroupID", "userGroupName"}},
	"USER_ROLE_BINDING":                {"AuditTrailUserRoleBindingMetadata", []string{"id", "roleULID", "spaceID", "username"}},
	"VERSION":                          {"AuditTrailVersionMetadata", []string{"id", "moduleId"}},
	"WEBHOOK":                          {"AuditTrailWebhookMetadata", []string{"id", "moduleId", "stackId"}},
	"WORKER":                           {"AuditTrailWorkerMetadata", []string{"id", "workerPoolId"}},
	"WORKER_POOL":                      {"AuditTrailWorkerPoolMetadata", named},
}

// owners are the fields that name the other resource of an entry, by its
// type.
var owners = map[string]string{"stackId": "STACK", "moduleId": "MODULE", "workerPoolId": "WORKER_POOL"}

// owned reports whether field of a resource of type typ names one of type
// owner. A module's run has the module as its stack, as Spacelift's has.
func owned(typ, field, owner string) bool {
	return owners[field] == owner || field == "stackId" && owner == "MODULE" && typ == "RUN"
}

// ID is r's ID as the API gives it, such as a stack's slug.
func ID(r kernel.AuditResource) string { return cmp.Or(recorded(r)["id"], r.ID) }

// Metadata describes r, a resource of an entry whose other resource, if any,
// is other, as the API's AuditTrailResourceMetadata, or nil when r's type has
// no metadata. subdomain is the account's. A field that wasn't recorded and
// is required is empty.
func Metadata(r kernel.AuditResource, other *kernel.AuditResource, subdomain string) json.RawMessage {
	k, ok := kinds[r.Type]
	if !ok {
		return nil
	}
	known := recorded(r)
	out := map[string]string{"kind": k.name}
	for _, field := range k.fields {
		value := known[field]
		switch {
		case value != "":
		case field == "id", field == "type", field == "username":
			value = ID(r)
		case field == "subdomain":
			value = subdomain
		case field == "slug":
			value = known["id"]
		case other != nil && owned(r.Type, field, other.Type):
			value = ID(*other)
		}
		// Of a webhook's two owners it has one, and both are optional.
		if value == "" && r.Type == "WEBHOOK" {
			continue
		}
		out[field] = value
	}
	// A map of strings always marshals.
	b, _ := json.Marshal(out)
	return b
}

// recorded are the strings among r's recorded metadata.
func recorded(r kernel.AuditResource) map[string]string {
	var all map[string]any
	// Metadata that isn't an object names nothing.
	_ = json.Unmarshal(r.Metadata, &all)
	out := make(map[string]string, len(all))
	for k, v := range all {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}
