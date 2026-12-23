variable "launcher" {
  description = "The launchers' user-assigned managed identity: its name, and its resource group and location, by default the cluster's resource group and location."
  type = object({
    name                = optional(string, "infraweave-worker-launcher")
    resource_group_name = optional(string)
    location            = optional(string)
  })
  default = {}
}

variable "aws_role" {
  description = "The AWS role the launchers assume with their managed identity's token, for a pool that serves AWS integrations: the role's account, the region the provider uses, the role's name prefix and scope (aws/cross-cloud-role's), worker_integration_role_arns, the roles of the AWS integrations whose runs this pool serves, the only roles it may assume, and existing_oidc_provider_arn, the IAM OIDC provider the account already holds for the tenant, such as an Azure-hosted server's, which must list the launcher identity's own client ID, launcher_client_id; null creates the tenant's provider. Null for a pool that reaches no AWS integration."
  type = object({
    account_id  = string
    region      = optional(string, "us-east-1")
    name_prefix = optional(string, "infraweave-worker-")
    role_scope = optional(object({
      path                 = optional(string, "/")
      name_prefix          = optional(string, "")
      permissions_boundary = optional(string)
    }))
    worker_integration_role_arns = list(string)
    existing_oidc_provider_arn   = optional(string)
  })
  default = null

  validation {
    condition     = var.aws_role == null || try(length(var.aws_role.worker_integration_role_arns) > 0 && alltrue([for arn in var.aws_role.worker_integration_role_arns : can(regex("^arn:aws[a-z-]*:iam::([0-9]{12}|\\*):role/.+$", arn))]), false)
    error_message = "aws_role.worker_integration_role_arns must list at least one IAM role ARN."
  }
}

variable "entra_audience_client_id" {
  description = "The client ID of the Entra application the launchers ask their managed identity's token for, the audience the AWS role's trust holds the token to: any application of the tenant, such as the installation's operator application. Required with aws_role."
  type        = string
  default     = null

  validation {
    condition     = var.entra_audience_client_id == null || can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", coalesce(var.entra_audience_client_id, "-")))
    error_message = "entra_audience_client_id must be an application's client ID."
  }
  validation {
    condition     = var.aws_role == null || var.entra_audience_client_id != null
    error_message = "aws_role needs entra_audience_client_id, the audience of the managed identity's tokens for AWS."
  }
}
