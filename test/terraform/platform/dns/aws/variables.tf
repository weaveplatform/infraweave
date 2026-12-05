variable "region" {
  description = "The provider's region. Route 53 is global, so it decides only where API calls go."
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

variable "domain" {
  description = "The lab zone every cloud platform answers under. The organization's registrar delegates it to this zone's name servers once."
  type        = string
  default     = "infraweave-lab.weaveplatform.run"

  validation {
    condition     = can(regex("^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.)+[a-z]{2,63}$", var.domain))
    error_message = "domain must be a lower-case DNS name."
  }
}

variable "child_zones" {
  description = "The name servers of each other cloud's zone below domain, by its first label: dns/azure's and dns/google's name_servers outputs under azure and gcp. Each becomes an NS delegation here, so the registrar holds a single delegation."
  type        = map(list(string))
  default     = {}

  validation {
    condition = alltrue([for label, servers in var.child_zones :
    can(regex("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$", label)) && length(servers) > 0])
    error_message = "child_zones keys must be single DNS labels, each with at least one name server."
  }
}
