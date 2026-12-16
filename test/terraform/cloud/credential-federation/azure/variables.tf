variable "subscription_id" {
  description = "The dedicated lab subscription the relying parties live in: landing-zone/azure's subscription_id output. It has no default, so the root never applies into a subscription nobody named."
  type        = string

  validation {
    condition     = can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.subscription_id))
    error_message = "subscription_id must be a subscription ID, a lower-case GUID."
  }
}

variable "resource_group_name" {
  description = "The existing resource group every resource of the root lives in: workers-identity/azure's resource_group_name output, the worker stages' group, where its CI identity may build and the reaper may delete. The root reads it and never changes it."
  type        = string

  validation {
    condition     = can(regex("^[-\\w._()]{1,89}[-\\w_()]$", var.resource_group_name))
    error_message = "resource_group_name must be a resource group name: 2 to 90 letters, digits, underscores, hyphens, periods and parentheses, not ending in a period."
  }

  # The one-time roots keep the identities runs sign in as in groups named
  # *-ci-rg, which neither the CI identity nor the reaper may change.
  validation {
    condition     = !can(regex("(?i)-ci-rg$", var.resource_group_name))
    error_message = "resource_group_name must not name a one-time root's *-ci-rg group."
  }
}

variable "applier_principal_type" {
  description = "The principal type of whoever applies the root, which its Storage Blob Data Contributor assignment on the account names: ServicePrincipal for workers-identity/azure's CI identity, whose assignment right requires it, or User for a person."
  type        = string
  default     = "ServicePrincipal"

  validation {
    condition     = can(regex("^(ServicePrincipal|User)$", var.applier_principal_type))
    error_message = "applier_principal_type must be ServicePrincipal or User."
  }
}

variable "ownership" {
  description = "The run that owns these relying parties, as the cloud run supplies it to every stage: owner, hosting_environment, an RFC 3339 expires_at, and the io.infraweave.lab.* labels every resource is tagged with."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })

  # The owner is a run's, as the reaper requires before it deletes. The
  # longest name it makes, the identity <owner>-fed-token-other-stack, is
  # then 89 characters, within the 128 of an identity.
  validation {
    condition     = can(regex("^iw-lab-[a-z0-9-]{1,60}$", var.ownership.owner)) && var.ownership.hosting_environment != ""
    error_message = "ownership.owner must be iw-lab- and 1 to 60 lowercase letters, digits or hyphens, and ownership.hosting_environment must be set."
  }

  validation {
    condition     = can(timeadd(var.ownership.expires_at, "0s"))
    error_message = "ownership.expires_at must be an RFC 3339 timestamp."
  }

  # The reaper finds what is left by this tag, so a label naming another
  # owner would hide these resources from it.
  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", null) == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with ownership.owner's value."
  }
}

variable "issuer" {
  description = "The deployment's OIDC federation issuer, its public URL (auth.federation.issuer): the issuer of every federated credential, which Entra compares with a token's iss exactly."
  type        = string

  # Entra takes only an https issuer, and compares it as written, so a
  # trailing slash would never match the token's iss.
  validation {
    condition     = can(regex("^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(/[A-Za-z0-9._~-]+)*$", var.issuer))
    error_message = "issuer must be an https URL of a lower-case host, with an optional path, and no trailing slash, query or fragment."
  }

  validation {
    condition     = length(var.issuer) <= 600
    error_message = "issuer must be at most 600 characters, Entra's limit on a federated credential's issuer."
  }
}

variable "audience" {
  description = "The aud of the account's tokens: the issuer's host, \"/\" and the account's slug, the one audience of every federated credential."
  type        = string

  validation {
    condition = (
      trimprefix(var.audience, "${split("/", trimprefix(var.issuer, "https://"))[0]}/") != var.audience &&
      can(regex("^[a-z0-9][a-z0-9-]*$", trimprefix(var.audience, "${split("/", trimprefix(var.issuer, "https://"))[0]}/")))
    )
    error_message = "audience must be the issuer's host, \"/\" and an account slug of lowercase letters, digits and hyphens."
  }

  validation {
    condition     = length(var.audience) <= 600
    error_message = "audience must be at most 600 characters, Entra's limit on a federated credential's audience."
  }
}

variable "space_id" {
  description = "The space the runs are in: the spaceId of the token subjects the token identities trust."
  type        = string

  # A colon would end the subject's space part.
  validation {
    condition     = can(regex("^[A-Za-z0-9][A-Za-z0-9_-]*$", var.space_id))
    error_message = "space_id must be letters, digits, underscores and hyphens, starting with a letter or digit."
  }

  # Entra takes a subject of at most 600 characters, and the longest one
  # here, space:<space_id>:stack:fed-azure-elsewhere:run_type:TRACKED:
  # scope:write, is 61 characters beside the space.
  validation {
    condition     = length(var.space_id) <= 539
    error_message = "space_id must be at most 539 characters, so every subject fits Entra's 600."
  }
}
