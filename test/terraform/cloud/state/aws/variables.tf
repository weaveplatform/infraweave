variable "region" {
  description = "The state bucket's region; every root's backend block names it too."
  type        = string
  default     = "eu-north-1"
}

variable "admin_principal_arns" {
  description = "The management account's principals that apply this root and landing-zone/aws, such as an SSO administrator role."
  type        = list(string)

  validation {
    condition     = length(var.admin_principal_arns) > 0 && alltrue([for a in var.admin_principal_arns : can(regex("^arn:aws[a-z-]*:(iam|sts)::[0-9]{12}:.+$", a))])
    error_message = "admin_principal_arns must name at least one IAM principal ARN."
  }
}

variable "run_state_github_oidc_provider_arn" {
  description = "ARN of this account's GitHub Actions OIDC provider. Setting it enables the cloud suites' run-state role."
  type        = string
  default     = null
}

variable "run_state_environments" {
  description = "Cloud suite GitHub environments trusted after branch protection and required reviewers are in place."
  type        = set(string)
  default     = ["workers-cloud"]

  validation {
    condition     = length(var.run_state_environments) > 0 && length(setsubtract(var.run_state_environments, ["workers-cloud", "objectstore-cloud", "kek-cloud"])) == 0
    error_message = "Run state can trust only the workers-cloud, objectstore-cloud and kek-cloud environments."
  }
}
