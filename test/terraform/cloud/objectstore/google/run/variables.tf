variable "ownership" {
  description = "Supplied by the lab coordinator: owner, batch, RFC 3339 expires_at and the io.infraweave.lab.* labels."
  type = object({
    owner      = string
    batch      = string
    expires_at = string
    labels     = map(string)
  })

  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", "") == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with the owner's value."
  }
}

variable "cloud" {
  description = "The Google Cloud project and location reserved for this fixture."
  type = object({
    identifiers = object({
      project_id     = string
      project_number = string
      location       = string
    })
  })
}

data "google_project" "fixture" {
  project_id = var.cloud.identifiers.project_id
}

locals {
  labels = {
    io_infraweave_lab_owner      = var.ownership.owner
    io_infraweave_lab_managed_by = "terraform"
    io_infraweave_lab_expires_at = formatdate("YYYYMMDDhhmmss", var.ownership.expires_at)
  }
}

variable "test_service_accounts" {
  description = "The standing writer and deleter service account emails in the lab project."
  type = object({
    writer  = string
    deleter = string
  })
}

variable "test_roles" {
  description = "The writer and deleter custom role resource IDs in the lab project."
  type = object({
    writer  = string
    deleter = string
  })
}
