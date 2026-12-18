variable "name_prefix" {
  description = "The prefix of each role's name, which ends with the identity's name."
  type        = string

  validation {
    condition     = can(regex("^[\\w+=,.@-]*$", var.name_prefix))
    error_message = "name_prefix may hold only the characters an IAM role name admits."
  }
}

variable "role_scope" {
  description = "Optional constraints every role carries: its IAM path, a prefix its name must start with, and a permissions boundary."
  type = object({
    path                 = optional(string, "/")
    name_prefix          = optional(string, "")
    permissions_boundary = optional(string)
  })
  default = null
}

variable "integration_role_arns" {
  description = "The roles each role may assume: the AWS integrations' roles. Every role in every account by default, because customers' integration roles live in their own accounts and each names the role in its trust."
  type        = list(string)
  default     = ["arn:aws:iam::*:role/*"]

  validation {
    condition     = length(var.integration_role_arns) > 0
    error_message = "integration_role_arns must name at least one role pattern."
  }
}

variable "identities" {
  description = "The foreign identities to give an AWS role, by name: a server's or launcher's identity on Azure (provider azure: the tenant's v2.0 issuer, the identity's object ID and the Entra application its tokens are issued for) or on Google Cloud (provider gcp: https://accounts.google.com and the service account's unique ID as both subject and audience), as their hosting modules output them."
  type = map(object({
    provider = string
    issuer   = string
    subject  = string
    audience = string
  }))

  validation {
    condition     = alltrue([for id in values(var.identities) : contains(["azure", "gcp"], id.provider)])
    error_message = "Every identity's provider must be azure or gcp."
  }
  validation {
    condition     = alltrue([for id in values(var.identities) : startswith(id.issuer, "https://")])
    error_message = "Every identity's issuer must be an https URL."
  }
  validation {
    condition     = alltrue([for id in values(var.identities) : id.provider != "azure" || can(regex("^https://login\\.microsoftonline\\.com/[^/]+/v2\\.0$", id.issuer))])
    error_message = "An azure identity's issuer must be its tenant's v2.0 issuer, https://login.microsoftonline.com/<tenant>/v2.0."
  }
  validation {
    condition     = alltrue([for id in values(var.identities) : id.provider != "gcp" || id.issuer == "https://accounts.google.com"])
    error_message = "A gcp identity's issuer must be https://accounts.google.com."
  }
  validation {
    condition     = alltrue([for id in values(var.identities) : id.subject != "" && id.audience != ""])
    error_message = "Every identity needs a subject and an audience."
  }
}
