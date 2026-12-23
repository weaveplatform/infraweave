variable "region" {
  description = "The one region the managed cloud worker runs use; every regional grant is limited to it."
  type        = string
  default     = "eu-north-1"
}

variable "subject" {
  description = "The token subject that may assume the role: the repository's immutable prefix (owner and repository IDs) and the managed-cloud-platform environment, whose deployment branch rule admits main and cloud-run/*."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:environment:managed-cloud-platform"
}

variable "name_prefix" {
  description = "The prefix of every EKS cluster, IAM role, IAM policy and EKS log group the worker stages create; the role may change nothing else of those kinds."
  type        = string
  default     = "iw-workers-"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{2,19}$", var.name_prefix))
    error_message = "name_prefix must be 3 to 20 lowercase letters, digits or hyphens, starting with a letter."
  }
}

variable "iam_path" {
  description = "The IAM path of every role and policy the worker stages create. EKS access entries accept a role ARN with a path; aws-auth ConfigMap entries do not, so the stages map roles through access entries."
  type        = string
  default     = "/infraweave-workers/"

  validation {
    condition     = can(regex("^/([A-Za-z0-9_+=,.@-]+/)+$", var.iam_path))
    error_message = "iam_path must start and end with a slash and name at least one segment."
  }
}

variable "existing_cluster_names" {
  description = "EKS clusters outside name_prefix that existing-cluster runs deploy onto; the role may manage Pod Identity associations on them and nothing else."
  type        = list(string)
  default     = []
}

variable "landing_zone_role_arn" {
  description = "The role the provider assumes in the dedicated lab account: landing-zone/aws's role_arn output. Null applies into the account of the caller's own credentials."
  type        = string
  default     = null

  validation {
    condition     = var.landing_zone_role_arn == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$", var.landing_zone_role_arn))
    error_message = "landing_zone_role_arn must be an IAM role ARN."
  }
}

variable "lab_zone_id" {
  description = "dns/aws's zone_id: the lab zone platform applies create their certificate validation and alias records in. Null grants no record changes, so the role cannot apply platform/aws."
  type        = string
  default     = null

  validation {
    condition     = var.lab_zone_id == null || can(regex("^Z[A-Z0-9]{1,31}$", var.lab_zone_id))
    error_message = "lab_zone_id must be a Route 53 hosted zone ID."
  }
}

variable "gcp_service_accounts" {
  description = "The Google service accounts of infraweave processes hosted on Google Cloud, by the name of their role (infraweave-gcp-<name>), as unique IDs: platform/gcp's identity.unique_id under server, and workers-identity/gcp's launcher_service_account.unique_id under launcher. Empty creates no role."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for name, id in var.gcp_service_accounts : can(regex("^[a-z][a-z0-9-]{0,40}$", name)) && can(regex("^[0-9]{21}$", id))
    ])
    error_message = "gcp_service_accounts maps lowercase role names to 21-digit service account unique IDs."
  }
}

variable "gcp_assumable_roles" {
  description = "The role ARNs, patterns allowed, that the Google-hosted roles may assume from their sessions: the AWS integrations' roles. Empty allows credential-federation/aws's <owner>-fed-<key> roles under iam_path."
  type        = list(string)
  default     = []
}

variable "azure_tenant_id" {
  description = "The Entra tenant of the managed identities of infraweave processes hosted on Azure, whose v2.0 issuer the IAM OIDC provider trusts. Null creates no provider or role."
  type        = string
  default     = null

  validation {
    condition     = var.azure_tenant_id == null || can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.azure_tenant_id))
    error_message = "azure_tenant_id must be a lowercase GUID."
  }
}

variable "azure_application_client_id" {
  description = "The client ID of the Entra operator application the managed identities' tokens are for: the audience each role's trust holds oaud to and the processes' cloud.aws.audience, workers-identity/azure's operator_application.client_id. It issues v2.0 access tokens."
  type        = string
  default     = null

  validation {
    condition     = var.azure_application_client_id == null || can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.azure_application_client_id))
    error_message = "azure_application_client_id must be a lowercase GUID."
  }
}

variable "azure_managed_identities" {
  description = "The managed identities of infraweave processes hosted on Azure, by the name of their role (infraweave-azure-<name>), as object IDs: workers-identity/azure's server_identity.principal_id under server, and its launcher_identity.principal_id under launcher. Empty, or a null azure_tenant_id, creates no role."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for name, id in var.azure_managed_identities : can(regex("^[a-z][a-z0-9-]{0,40}$", name)) && can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", id))
    ])
    error_message = "azure_managed_identities maps lowercase role names to lowercase object ID GUIDs."
  }
}

variable "azure_managed_identity_client_ids" {
  description = "The client IDs of azure_managed_identities, by the same names, which the IAM OIDC provider lists: workers-identity/azure's server_identity.client_id under server, and its launcher_identity.client_id under launcher. A v2.0 token names its identity's client ID as azp, which STS matches instead of aud."
  type        = map(string)
  default     = {}

  validation {
    condition = toset(keys(var.azure_managed_identity_client_ids)) == toset(keys(var.azure_managed_identities)) && alltrue([
      for id in values(var.azure_managed_identity_client_ids) : can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", id))
    ])
    error_message = "azure_managed_identity_client_ids maps exactly the names of azure_managed_identities to lowercase client ID GUIDs."
  }
}

variable "azure_assumable_roles" {
  description = "The role ARNs, patterns allowed, that the Azure-hosted roles may assume from their sessions: the AWS integrations' roles. Empty allows credential-federation/aws's <owner>-fed-<key> roles under iam_path."
  type        = list(string)
  default     = []
}

variable "entra_web_identity_roles" {
  description = "The names of the roles of infraweave processes hosted on AWS, besides the server role server.tf makes and the launcher role launcher.tf makes, that sign in to Entra ID with their web identity tokens. Those two always do, so the account's outbound identity federation is always on."
  type        = list(string)
  default     = []
}

variable "launcher_assumable_roles" {
  description = "The role ARNs, patterns allowed, that the EKS launchers' role may assume from its Pod Identity session: the AWS integrations' roles. Empty allows credential-federation/aws's <owner>-fed-<key> roles under iam_path, the integration roles of the cloud runs."
  type        = list(string)
  default     = []
}

variable "federation_project_number" {
  description = "landing-zone/gcp's federation_project_number output: the project of credential-federation/gcp's iwfed-<owner> pools, whose worker-aws providers the EKS launchers' role may ask web identity tokens for. Null grants no Google audience."
  type        = string
  default     = null

  validation {
    condition     = var.federation_project_number == null || can(regex("^[0-9]{6,20}$", var.federation_project_number))
    error_message = "federation_project_number must be a Google Cloud project number."
  }
}

variable "gcp_server_provider" {
  description = "workers-identity/gcp's server_providers.aws: the workload identity pool provider whose audience the server role may ask its web identity tokens for, so a server hosted on aws reaches Google Cloud. Null grants no such token."
  type        = string
  default     = null

  validation {
    condition     = var.gcp_server_provider == null || can(regex("^projects/[0-9]+/locations/global/workloadIdentityPools/[a-z0-9-]+/providers/[a-z0-9-]+$", var.gcp_server_provider))
    error_message = "gcp_server_provider must be a workload identity pool provider's full resource name."
  }
}

variable "state_bucket" {
  description = "The state bucket whose runs/ prefix the run-state role reaches: state/aws's bucket. Null is state.bucket in ../../bootstrap.yaml."
  type        = string
  default     = null

  validation {
    condition     = var.state_bucket == null || can(regex("^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$", var.state_bucket))
    error_message = "state_bucket must be an S3 bucket name: 3 to 63 lowercase letters, digits, dots and hyphens, starting and ending with a letter or digit."
  }
}
