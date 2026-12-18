variable "project_id" {
  description = "The dedicated lab project the reaper reads and cleans: landing-zone/gcp's project_id output."
  type        = string
}

variable "project_number" {
  description = "The project's number, which the reaper's identifiers name: landing-zone/gcp's project_number output."
  type        = string

  validation {
    condition     = can(regex("^[0-9]+$", var.project_number))
    error_message = "project_number must be the project's numeric ID."
  }
}

variable "location" {
  description = "The region the reaper's identifiers name."
  type        = string
  default     = "us-central1"
}

variable "repository" {
  description = "The GitHub repository whose workflow may federate, as owner/name."
  type        = string
  default     = "weaveplatform/infraweave"
}

variable "repository_id" {
  description = "The repository's numeric ID, which survives a rename or transfer that its name does not."
  type        = string
  default     = "1436683462"
}

variable "workflow" {
  description = "The one workflow file that may federate. Renaming the file takes a re-apply, since the provider's condition names it."
  type        = string
  default     = ".github/workflows/cloud-resource-reaper.yml"
}

variable "environment" {
  description = "The GitHub environment the reaper's job runs in, whose deployment branch rule admits main alone."
  type        = string
  default     = "cloud-cleanup"
}

variable "lab_dns_managed_zone" {
  description = "dns/gcp's dns_managed_zone, whose record sets the reaper may delete."
  type        = string
}

variable "protected_bucket_names" {
  description = "The buckets of one-time roots the reaper may never delete or empty: objectstore/gcp's bucket output."
  type        = list(string)

  validation {
    condition     = length(var.protected_bucket_names) > 0 && alltrue([for name in var.protected_bucket_names : can(regex("^[a-z0-9][a-z0-9._-]{1,220}[a-z0-9]$", name))])
    error_message = "protected_bucket_names must name at least one bucket, each a Cloud Storage bucket name."
  }
}

variable "protected_key_ring" {
  description = "kek/gcp's key ring, whose key versions the reaper may never destroy."
  type        = string
  default     = "infraweave-ci"
}

variable "federation_project_id" {
  description = "The project of the credential federation relying parties, which the reaper reads and cleans too: landing-zone/gcp's federation_project_id output."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.federation_project_id)) && var.federation_project_id != var.project_id
    error_message = "federation_project_id must be a project ID other than project_id."
  }
}

variable "federation_project_number" {
  description = "The federation project's number, which the reaper's identifiers name: landing-zone/gcp's federation_project_number output."
  type        = string

  validation {
    condition     = can(regex("^[0-9]+$", var.federation_project_number))
    error_message = "federation_project_number must be the project's numeric ID."
  }
}

variable "integration_project_id" {
  description = "The project the runs' servers create stacks' integration service accounts in, whose service accounts the reaper reads and deletes too: landing-zone/gcp's integration_project_id output."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.integration_project_id)) && !contains([var.project_id, var.federation_project_id], var.integration_project_id)
    error_message = "integration_project_id must be a project ID other than project_id and federation_project_id."
  }
}
