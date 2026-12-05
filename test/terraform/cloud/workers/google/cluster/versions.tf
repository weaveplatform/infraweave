terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, profile and run-specific key at init.
  backend "s3" {
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
  }
}

# The caller's own credentials, pinned to the lab project: the coordinator's
# preflight requires the project to resolve to cloud.identifiers'
# project_number, every resource names the project explicitly, and the
# module refuses a project whose number differs before it changes anything.
# The module labels each resource with the batch's ownership and expiry.
provider "google" {
  project = var.cloud.identifiers.project_id
  region  = var.cloud.identifiers.location
}
