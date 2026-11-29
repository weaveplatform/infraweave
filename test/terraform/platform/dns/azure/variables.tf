variable "subscription_id" {
  description = "landing-zone/azure's subscription_id."
  type        = string
}

variable "location" {
  description = "The region of the zone's resource group. Azure DNS is global."
  type        = string
  default     = "uksouth"
}

variable "domain" {
  description = "The Azure platform's zone, one label below dns/aws's domain, which delegates it through its child_zones."
  type        = string
  default     = "azure.infraweave-lab.weaveplatform.run"

  validation {
    condition     = can(regex("^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.)+[a-z]{2,63}$", var.domain))
    error_message = "domain must be a lower-case DNS name."
  }
}
