variable "project_id" {
  description = "landing-zone/google's project_id."
  type        = string
}

variable "domain" {
  description = "The Google platform's zone, one label below dns/aws's domain, which delegates it through its child_zones."
  type        = string
  default     = "gcp.infraweave-lab.weaveplatform.run"

  validation {
    condition     = can(regex("^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.)+[a-z]{2,63}$", var.domain))
    error_message = "domain must be a lower-case DNS name."
  }
}
