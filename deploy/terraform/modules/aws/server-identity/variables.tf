variable "name_prefix" {
  description = "The prefix of each created role's name, which ends with its process mode."
  type        = string

  validation {
    condition     = can(regex("^[\\w+=,.@-]*$", var.name_prefix))
    error_message = "name_prefix may hold only the characters an IAM role name admits."
  }
}

variable "process_modes" {
  description = "The server's process modes, one identity each."
  type        = list(string)
  default     = ["serve", "scheduler"]

  validation {
    condition     = length(var.process_modes) > 0 && length(distinct(var.process_modes)) == length(var.process_modes)
    error_message = "process_modes must name at least one process mode, each once."
  }
}

variable "service_principal" {
  description = "The AWS service whose compute assumes the roles: EKS Pod Identity by default, or another service such as ecs-tasks.amazonaws.com."
  type        = string
  default     = "pods.eks.amazonaws.com"

  validation {
    condition     = can(regex("^[a-z0-9.-]+\\.amazonaws\\.com$", var.service_principal))
    error_message = "service_principal must be an AWS service principal, such as pods.eks.amazonaws.com."
  }
}

variable "roles" {
  description = "Existing roles to take, by process mode, as role ARNs; the module then creates no role and only attaches the integration grants. Null creates one role per process mode."
  type        = map(string)
  default     = null

  validation {
    condition     = var.roles == null || alltrue([for arn in values(var.roles) : can(regex("^arn:aws[\\w-]*:iam::\\d{12}:role/[\\w+=,.@/-]+$", arn))])
    error_message = "Every entry of roles must be an IAM role ARN."
  }
  validation {
    condition     = var.roles == null || toset(keys(var.roles)) == toset(var.process_modes)
    error_message = "roles must name exactly the process modes."
  }
}

variable "role_scope" {
  description = "Optional constraints every created role carries: its IAM path, a prefix its name must start with, and a permissions boundary."
  type = object({
    path                 = optional(string, "/")
    name_prefix          = optional(string, "")
    permissions_boundary = optional(string)
  })
  default = null
}

variable "integration_role_arns" {
  description = "The roles the server may assume for AWS integrations. Every role in every account by default, because customers' integration roles live in their own accounts and each names the server's role in its trust."
  type        = list(string)
  default     = ["arn:aws:iam::*:role/*"]

  validation {
    condition     = length(var.integration_role_arns) > 0
    error_message = "integration_role_arns must name at least one role pattern."
  }
}

variable "outbound_web_identity" {
  description = "Whether the roles may call sts:GetWebIdentityToken, which cloud.azure.identity aws and cloud.gcp.identity aws need. The account's outbound identity federation must already be enabled: the module reads its issuer and does not enable it."
  type        = bool
  default     = false
}

variable "web_identity_token_audiences" {
  description = "The only sts:IdentityTokenAudience values the roles may ask STS for a web identity token of, such as api://AzureADTokenExchange and the full names of Google workload identity pool providers. Null allows every audience."
  type        = list(string)
  default     = null

  validation {
    condition     = var.web_identity_token_audiences == null || length(coalesce(var.web_identity_token_audiences, [])) > 0
    error_message = "web_identity_token_audiences must name at least one audience, or be null to allow every audience."
  }
  validation {
    condition     = var.web_identity_token_audiences == null || var.outbound_web_identity
    error_message = "web_identity_token_audiences needs outbound_web_identity: without it the roles may ask for no web identity token."
  }
}
