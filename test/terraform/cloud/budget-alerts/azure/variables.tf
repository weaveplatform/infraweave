variable "subscription_id" {
  description = "The dedicated lab subscription the budget covers: landing-zone/azure's subscription_id output. The value lives in this root's terraform.tfvars, which stays out of the repository."
  type        = string

  validation {
    condition     = can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.subscription_id))
    error_message = "subscription_id must be a lowercase subscription ID (a UUID)."
  }
}

variable "monthly_limit" {
  description = "The monthly cost budget, in the subscription's billing currency. The owner's amount is 50 USD; terraform.tfvars sets its equivalent when the subscription bills in another currency."
  type        = number
  default     = 50

  validation {
    condition     = var.monthly_limit > 0
    error_message = "monthly_limit must be greater than zero."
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

variable "start_date" {
  description = "The budget's first period, as an RFC 3339 timestamp on the first day of a month: Azure accepts no other day."
  type        = string
  default     = "2026-12-01T00:00:00Z"

  validation {
    condition     = can(regex("^\\d{4}-\\d{2}-01T00:00:00Z$", var.start_date))
    error_message = "start_date must be the first day of a month at 00:00:00Z."
  }
}

variable "notification_emails" {
  description = "The addresses every budget notification goes to. The value lives in this root's terraform.tfvars, which stays out of the repository."
  type        = list(string)

  validation {
    condition     = length(var.notification_emails) >= 1 && length(var.notification_emails) <= 10 && alltrue([for e in var.notification_emails : can(regex("^[^@\\s]+@[^@\\s]+$", e))])
    error_message = "notification_emails must hold 1 to 10 e-mail addresses."
  }
}
