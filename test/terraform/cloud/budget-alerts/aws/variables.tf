variable "region" {
  description = "The provider's region. The AWS Budgets API is global, so no budget lives in it."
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

variable "monthly_limit_usd" {
  description = "The monthly cost budget, in US dollars."
  type        = number
  default     = 50

  validation {
    condition     = var.monthly_limit_usd > 0
    error_message = "monthly_limit_usd must be greater than zero."
  }
}

variable "daily_limit_usd" {
  description = "The daily cost budget, in US dollars."
  type        = number
  default     = 15

  validation {
    condition     = var.daily_limit_usd > 0
    error_message = "daily_limit_usd must be greater than zero."
  }
}

variable "alert_thresholds_percent" {
  description = "The percentages of the monthly budget's actual spend at which an e-mail is sent."
  type        = list(number)
  default     = [50, 80, 100]

  validation {
    condition     = length(var.alert_thresholds_percent) > 0 && alltrue([for p in var.alert_thresholds_percent : p >= 1 && p <= 200])
    error_message = "alert_thresholds_percent must hold at least one percentage, each from 1 to 200."
  }
}

variable "forecast_threshold_percent" {
  description = "The percentage of the monthly budget at which forecast spend sends an e-mail."
  type        = number
  default     = 100
}

variable "notification_emails" {
  description = "The addresses every budget notification goes to. The value lives in this root's terraform.tfvars, which stays out of the repository."
  type        = list(string)

  validation {
    condition     = length(var.notification_emails) >= 1 && length(var.notification_emails) <= 10 && alltrue([for e in var.notification_emails : can(regex("^[^@\\s]+@[^@\\s]+$", e))])
    error_message = "notification_emails must hold 1 to 10 e-mail addresses."
  }
}
