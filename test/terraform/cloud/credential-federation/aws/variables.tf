variable "region" {
  description = "The region of the parameters, and the region a run's credentials name."
  type        = string
  default     = "eu-north-1"
}

variable "landing_zone_role_arn" {
  description = "The role the provider assumes in the dedicated account: landing-zone/aws's role_arn output. Null applies into the account of the caller's own credentials."
  type        = string
  default     = null

  validation {
    condition     = var.landing_zone_role_arn == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$", var.landing_zone_role_arn))
    error_message = "landing_zone_role_arn must be an IAM role ARN."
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

  # The reaper's and the CI role's grants match iw-lab-*, and the longest
  # role name, <owner>-fed-server-other-stack, must fit IAM's 64 characters.
  validation {
    condition     = can(regex("^iw-lab-[a-z0-9-]{1,34}$", var.ownership.owner)) && var.ownership.hosting_environment != ""
    error_message = "ownership.owner must be iw-lab- and 1 to 34 lowercase letters, digits or hyphens, and ownership.hosting_environment must be set."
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

variable "role_scope" {
  description = "workers-identity/aws's stage_scope, when that root's CI role applies this one: the roles then sit under its IAM path and carry its permissions boundary, as the CI role requires. Their names stay <owner>-fed-<key>, which the CI role's federation grant matches; name_prefix is not used. Null creates them at / without a boundary, for an apply with administrator credentials."
  type = object({
    iam_path             = string
    permissions_boundary = string
  })
  default = null

  validation {
    condition = var.role_scope == null || (
      can(regex("^/([A-Za-z0-9_+=,.@-]+/)+$", var.role_scope.iam_path)) &&
      can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:policy/.+$", var.role_scope.permissions_boundary))
    )
    error_message = "role_scope.iam_path must start and end with a slash, and role_scope.permissions_boundary must be an IAM policy ARN."
  }
}

variable "issuer" {
  description = "The deployment's OIDC federation issuer, its public URL (auth.federation.issuer): the IAM OIDC provider's URL."
  type        = string

  # A wildcard or a colon in the host would change what the trust's
  # <issuer>:sub pattern and condition keys match.
  validation {
    condition     = can(regex("^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(/[A-Za-z0-9._~-]+)*$", var.issuer))
    error_message = "issuer must be an https URL of a lower-case host, with an optional path, and no trailing slash, query or fragment."
  }
}

variable "account_slug" {
  description = "The slug of the account the runs belong to: the last part of every token's aud and the first of every external ID."
  type        = string

  # The slug stands in a StringLike pattern, where * and ? are wildcards.
  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]*$", var.account_slug))
    error_message = "account_slug must be lowercase letters, digits and hyphens, starting with a letter or digit."
  }
}

variable "audience" {
  description = "The aud of the account's tokens: the issuer's host, \"/\" and account_slug, which the OIDC provider lists as its one client ID."
  type        = string

  validation {
    condition     = var.audience == "${split("/", trimprefix(var.issuer, "https://"))[0]}/${var.account_slug}"
    error_message = "audience must be the issuer's host, \"/\" and account_slug."
  }
}

variable "space_id" {
  description = "The space the runs are in: the spaceId of the token subjects the token role trusts."
  type        = string

  # The ID stands in a StringLike pattern, where * and ? are wildcards, and a
  # colon would end the subject's space part.
  validation {
    condition     = can(regex("^[A-Za-z0-9][A-Za-z0-9_-]*$", var.space_id))
    error_message = "space_id must be letters, digits, underscores and hyphens, starting with a letter or digit."
  }
}

variable "server_principal_arn" {
  description = "The IAM role the server's sessions come from on this hosting environment: on aws the stable server role, on azure and gcp the role of workers-identity/aws the server reaches with its host identity."
  type        = string

  validation {
    condition     = can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$", var.server_principal_arn))
    error_message = "server_principal_arn must be an IAM role ARN."
  }
}

variable "worker_principal_arns" {
  description = "The IAM role the launchers of each worker pool cloud assume roles as, by worker pool cloud: exactly the keys aws, azure and gcp. A null value is a pool that is not attached, whose worker role is not created."
  type        = map(string)

  validation {
    condition     = join(",", sort(keys(var.worker_principal_arns))) == "aws,azure,gcp"
    error_message = "worker_principal_arns must have exactly the keys aws, azure and gcp."
  }

  validation {
    condition = length([
      for arn in values(var.worker_principal_arns) : arn
      if arn != null && !can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$", arn))
    ]) == 0
    error_message = "Each worker_principal_arns value must be null or an IAM role ARN."
  }
}
