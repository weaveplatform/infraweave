variable "region" {
  description = "The key's region."
  type        = string
  default     = "eu-north-1"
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

variable "subject" {
  description = "The token subject that may assume the CI role: the repository's immutable prefix (owner and repository IDs) and the key-encryption-keys environment, whose deployment branch rule admits main and cloud-run/*."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:environment:key-encryption-keys"
}
