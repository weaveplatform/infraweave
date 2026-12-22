variable "region" {
  description = "The one region the cloud runs use; every regional delete is limited to it."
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

variable "github_oidc_provider_arn" {
  description = "The account's IAM OIDC provider for token.actions.githubusercontent.com: workers-identity/aws's github_oidc_provider_arn output. Null looks the provider up by its URL. An account holds one provider per issuer, and workers-identity/aws owns it, so this root never creates one."
  type        = string
  default     = null

  validation {
    condition     = var.github_oidc_provider_arn == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:oidc-provider/token\\.actions\\.githubusercontent\\.com$", var.github_oidc_provider_arn))
    error_message = "github_oidc_provider_arn must be the ARN of the IAM OIDC provider for token.actions.githubusercontent.com."
  }
}

variable "subject" {
  description = "The token subject that may assume the role: the repository's immutable prefix (owner and repository IDs) and the main branch: the reaper's job waits on no environment, so its token names the ref it ran from."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:ref:refs/heads/main"
}

variable "lab_zone_id" {
  description = "dns/aws's zone_id: the zone whose records the role may delete, and no other."
  type        = string

  validation {
    condition     = can(regex("^Z[A-Z0-9]{1,31}$", var.lab_zone_id))
    error_message = "lab_zone_id must be a Route 53 hosted zone ID."
  }
}

variable "run_state_role_arn" {
  description = "workers-identity/aws's run_state_role_arn output: the one role the reaper assumes to read and delete run state under the state bucket's runs/ prefix."
  type        = string

  validation {
    condition     = can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$", var.run_state_role_arn))
    error_message = "run_state_role_arn must be an IAM role ARN."
  }
}

variable "server_role_arn" {
  description = "workers-identity/aws's server_role.arn: the one role whose runs' inline policies the reaper may list and delete. Null grants nothing on it."
  type        = string
  default     = null

  validation {
    condition     = var.server_role_arn == null || can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$", var.server_role_arn))
    error_message = "server_role_arn must be an IAM role ARN."
  }
}
