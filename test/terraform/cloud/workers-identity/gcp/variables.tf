variable "project_id" {
  description = "The dedicated lab project the managed cloud worker runs use: landing-zone/gcp's project_id output. The service account's GKE and network roles reach every cluster and network in it."
  type        = string
}

variable "repository" {
  description = "The GitHub repository whose workflow may federate, as owner/name."
  type        = string
  default     = "weaveplatform/infraweave"
}

variable "repository_id" {
  description = "The repository's numeric ID, which survives a rename or transfer that its name does not."
  type        = string
  default     = "1436683462"
}

variable "workflow" {
  description = "The one workflow file that may federate."
  type        = string
  default     = ".github/workflows/cloud-hosting-environments.yml"
}

variable "environment" {
  description = "The GitHub environment the workflow's job runs in."
  type        = string
  default     = "managed-cloud-platform"
}

variable "subject" {
  description = "The token subject that may impersonate the service account: the repository's immutable prefix (owner and repository IDs) and the managed-cloud-platform environment, whose deployment branch rule admits main and cloud-run/*."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:environment:managed-cloud-platform"
}

variable "grantable_roles" {
  description = "Project roles the service account may grant and revoke, for a stage that gives a Kubernetes service account Google Cloud access through Workload Identity Federation for GKE. Empty grants it no project IAM rights at all."
  type        = list(string)
  default     = []

  validation {
    condition     = length(var.grantable_roles) <= 10 && alltrue([for r in var.grantable_roles : can(regex("^roles/[A-Za-z0-9_.]+$", r))])
    error_message = "grantable_roles takes at most ten predefined roles, as roles/<name>."
  }

  validation {
    condition     = !anytrue([for r in var.grantable_roles : can(regex("(?i)(owner|editor|admin|setiampolicy|tokencreator|serviceaccountuser|workloadidentityuser)", r))])
    error_message = "grantable_roles must not name a role that grants access, administers a service or impersonates a service account."
  }
}

variable "lab_dns_managed_zone" {
  description = "dns/gcp's dns_managed_zone, where platform applies create their A records. Null grants no record changes, so platform/gcp applies only with its dns_managed_zone null."
  type        = string
  default     = null
}

variable "platform_region" {
  description = "The region of the platform network's subnet: platform/gcp's region, where its Cloud Run services egress."
  type        = string
  default     = "europe-north1"
}

variable "platform_subnet_cidr" {
  description = "The subnet Cloud Run's Direct VPC egress takes its addresses from. Each instance uses addresses from it, and Google recommends at least a /26."
  type        = string
  default     = "10.20.0.0/24"

  validation {
    condition     = can(cidrnetmask(var.platform_subnet_cidr)) && tonumber(split("/", var.platform_subnet_cidr)[1]) <= 26
    error_message = "platform_subnet_cidr must be an IPv4 CIDR block of /26 or larger."
  }
}

variable "aws_web_identity_issuer" {
  description = "The AWS account's outbound identity federation issuer, https://<id>.tokens.sts.global.api.aws: workers-identity/aws's web_identity_issuer. With aws_server_role_arn, creates the servers pool's aws provider."
  type        = string
  default     = null

  validation {
    condition     = var.aws_web_identity_issuer == null || can(regex("^https://[a-z0-9-]+\\.tokens\\.sts\\.global\\.api\\.aws$", var.aws_web_identity_issuer))
    error_message = "aws_web_identity_issuer must be an AWS outbound identity federation issuer."
  }
}

variable "aws_server_role_arn" {
  description = "The role every aws hosting deployment's server runs as: workers-identity/aws's server_role.arn. Its ARN is the only subject the aws provider admits."
  type        = string
  default     = null

  validation {
    condition     = var.aws_server_role_arn == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$", var.aws_server_role_arn))
    error_message = "aws_server_role_arn must be an IAM role ARN."
  }
}

variable "azure_tenant_id" {
  description = "The Entra tenant of the server identity, whose v2.0 issuer the servers pool's azure provider trusts. With azure_operator_application_client_id and azure_server_principal_id, creates that provider."
  type        = string
  default     = null

  validation {
    condition     = var.azure_tenant_id == null || can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.azure_tenant_id))
    error_message = "azure_tenant_id must be a lowercase GUID."
  }
}

variable "azure_operator_application_client_id" {
  description = "The client ID of the Entra operator application, the audience of the server identity's tokens and the azure provider's one allowed audience: workers-identity/azure's operator_application.client_id."
  type        = string
  default     = null

  validation {
    condition     = var.azure_operator_application_client_id == null || can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.azure_operator_application_client_id))
    error_message = "azure_operator_application_client_id must be a lowercase GUID."
  }
}

variable "azure_server_principal_id" {
  description = "The principal ID of the identity every azure hosting deployment's server runs as: workers-identity/azure's server_identity.principal_id. It is the only subject the azure provider admits."
  type        = string
  default     = null

  validation {
    condition     = var.azure_server_principal_id == null || can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.azure_server_principal_id))
    error_message = "azure_server_principal_id must be a lowercase GUID."
  }
}

variable "integration_project_id" {
  description = "landing-zone/gcp's integration_project_id output: the servers' cloud.gcp.project, where they create Google Cloud integrations' service accounts and hold Service Account Admin and Token Creator."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.integration_project_id)) && var.integration_project_id != var.project_id
    error_message = "integration_project_id must be a project ID other than project_id."
  }
}

variable "federation_project_id" {
  description = "landing-zone/gcp's federation_project_id output: the project of the credential federation relying parties, where the service account administers workload identity pools, service accounts and buckets."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.federation_project_id)) && var.federation_project_id != var.project_id
    error_message = "federation_project_id must be a project ID other than project_id."
  }
}
