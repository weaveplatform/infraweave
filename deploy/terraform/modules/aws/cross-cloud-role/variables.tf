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
  description = "The foreign identities to give an AWS role, by name: a server's or launcher's identity on Azure (provider azure: the tenant's v2.0 issuer, the identity's object ID, its own client ID as client_id, and as audience the Entra application its tokens are issued for) or on Google Cloud (provider gcp: https://accounts.google.com and the service account's unique ID as both subject and audience), as their hosting modules output them."
  type = map(object({
    provider  = string
    issuer    = string
    subject   = string
    client_id = optional(string)
    audience  = string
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
  validation {
    condition     = alltrue([for id in values(var.identities) : id.provider != "azure" || try(length(id.client_id) > 0, false)])
    error_message = "An azure identity needs its client_id, the azp of its v2.0 tokens, which STS matches against the OIDC provider's client IDs."
  }
}

variable "existing_oidc_provider_arns" {
  description = "IAM OIDC providers the account already holds, by the azure issuer they serve, https://login.microsoftonline.com/<tenant>/v2.0, as another module's oidc_provider_arns output gives them: the module creates no provider for these issuers and trusts these. Each must already list the client ID of each of its tenant's identities here."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for issuer, arn in var.existing_oidc_provider_arns :
      can(regex("^arn:aws[\\w-]*:iam::\\d{12}:oidc-provider/", arn)) && endswith(arn, ":oidc-provider/${trimprefix(issuer, "https://")}")
    ])
    error_message = "Every existing_oidc_provider_arns entry must be the ARN of the IAM OIDC provider of the issuer it is keyed by."
  }
  validation {
    condition     = alltrue([for issuer in keys(var.existing_oidc_provider_arns) : contains([for id in values(var.identities) : id.issuer if id.provider == "azure"], issuer)])
    error_message = "Every existing_oidc_provider_arns entry must name the issuer of an azure identity."
  }
}

variable "further_client_ids" {
  description = "Client IDs the module's own IAM OIDC providers list besides their identities', by azure issuer: those of the tenant's other installation identities in this account, whose roles another call creates with this one's oidc_provider_arns."
  type        = map(list(string))
  default     = {}

  validation {
    condition = alltrue([
      for issuer in keys(var.further_client_ids) :
      contains([for id in values(var.identities) : id.issuer if id.provider == "azure"], issuer) && !contains(keys(var.existing_oidc_provider_arns), issuer)
    ])
    error_message = "Every further_client_ids entry must name the issuer of an azure identity whose provider the module creates."
  }
}
