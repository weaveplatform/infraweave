variable "region" {
  description = "The state bucket's region; every root's backend block names it too."
  type        = string
  default     = "eu-north-1"
}

variable "admin_principal_arns" {
  description = "The management account's principals that apply this root and landing-zone/aws, such as an SSO administrator role; with the operator, the only principals the bucket admits."
  type        = list(string)

  validation {
    condition     = length(var.admin_principal_arns) > 0 && alltrue([for a in var.admin_principal_arns : can(regex("^arn:aws[a-z-]*:(iam|sts)::[0-9]{12}:.+$", a))])
    error_message = "admin_principal_arns must name at least one IAM principal ARN."
  }
}

variable "bucket" {
  description = "The state bucket's name, unique across S3, which bootstrap's state-bucket setting and every root's init must name too. Null is state.bucket in ../../bootstrap.yaml."
  type        = string
  default     = null

  validation {
    condition     = var.bucket == null || can(regex("^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$", var.bucket))
    error_message = "bucket must be an S3 bucket name: 3 to 63 lowercase letters, digits, dots and hyphens, starting and ending with a letter or digit."
  }
}
