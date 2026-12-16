variable "project_id" {
  description = "The lab project's ID, landing-zone/gcp's project_id output."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be 6 to 30 lowercase letters, digits or hyphens, starting with a letter and not ending with a hyphen."
  }
}

variable "project_number" {
  description = "The lab project's number, landing-zone/gcp's project_number output. The budget filters on projects/<number>."
  type        = string

  validation {
    condition     = can(regex("^[0-9]+$", var.project_number))
    error_message = "project_number must be the project's numeric ID."
  }
}

variable "federation_project_number" {
  description = "The credential federation project's number, landing-zone/gcp's federation_project_number output. The budget filters on projects/<number> of both projects."
  type        = string

  validation {
    condition     = can(regex("^[0-9]+$", var.federation_project_number)) && var.federation_project_number != var.project_number
    error_message = "federation_project_number must be the federation project's numeric ID, not project_number."
  }
}

variable "billing_account" {
  description = "The billing account the budget is created in, as its ID (XXXXXX-XXXXXX-XXXXXX). The same account landing-zone/gcp links the project to."
  type        = string

  validation {
    condition     = can(regex("^[0-9A-F]{6}-[0-9A-F]{6}-[0-9A-F]{6}$", var.billing_account))
    error_message = "billing_account must be a billing account ID, XXXXXX-XXXXXX-XXXXXX."
  }
}

variable "monthly_limit" {
  description = "The monthly cost budget, in currency_code units."
  type        = number
  default     = 50

  validation {
    condition     = var.monthly_limit > 0
    error_message = "monthly_limit must be greater than zero."
  }
}

variable "currency_code" {
  description = "The currency of monthly_limit. It must be the billing account's currency, or Google rejects the budget."
  type        = string
  default     = "USD"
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
  description = "The addresses every budget notification goes to. The value lives in this root's terraform.tfvars, which stays out of the repository. A budget takes at most five notification channels, so this holds at most five addresses."
  type        = list(string)

  validation {
    condition     = length(var.notification_emails) >= 1 && length(var.notification_emails) <= 5 && alltrue([for e in var.notification_emails : can(regex("^[^@\\s]+@[^@\\s]+$", e))])
    error_message = "notification_emails must hold 1 to 5 e-mail addresses."
  }
}
