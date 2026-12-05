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
