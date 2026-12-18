variable "launcher" {
  description = "The launchers' Google service account: its account ID, and its project, by default the cluster's."
  type = object({
    account_id = optional(string, "infraweave-worker-launcher")
    project    = optional(string)
  })
  default = {}

  validation {
    condition     = can(regex("^[a-z][-a-z0-9]{4,28}[a-z0-9]$", var.launcher.account_id))
    error_message = "launcher.account_id must be a service account ID: 6 to 30 lower-case letters, digits and hyphens."
  }
}

variable "aws_role" {
  description = "The AWS role the launchers assume with their service account's ID token, for a pool that serves AWS integrations: the role's account, the region the provider uses, the role's name prefix and scope (aws/cross-cloud-role's), and worker_integration_role_arns, the roles of the AWS integrations whose runs this pool serves, the only roles it may assume. Null for a pool that reaches no AWS integration."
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
  })
  default = null

  validation {
    condition     = var.aws_role == null || try(length(var.aws_role.worker_integration_role_arns) > 0 && alltrue([for arn in var.aws_role.worker_integration_role_arns : can(regex("^arn:aws[a-z-]*:iam::([0-9]{12}|\\*):role/.+$", arn))]), false)
    error_message = "aws_role.worker_integration_role_arns must list at least one IAM role ARN."
  }
}
