variable "region" {
  description = "The bucket's region."
  type        = string
  default     = "eu-north-1"
}

variable "github_oidc_provider_arn" {
  description = "The account's IAM OIDC provider for token.actions.githubusercontent.com: workers-identity/aws's github_oidc_provider_arn output. An account holds one provider per issuer, and workers-identity/aws owns it, so this root never creates one."
  type        = string

  validation {
    condition     = can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:oidc-provider/token\\.actions\\.githubusercontent\\.com$", var.github_oidc_provider_arn))
    error_message = "github_oidc_provider_arn must be the ARN of the IAM OIDC provider for token.actions.githubusercontent.com."
  }
}

variable "subject" {
  description = "The token subject that may assume the roles: the repository's immutable prefix (owner and repository IDs) and the object-storage-drivers environment, whose deployment branch rule admits main and cloud-run/*."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:environment:object-storage-drivers"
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
