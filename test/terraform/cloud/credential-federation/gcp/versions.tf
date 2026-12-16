terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, key, region, lock and role at init.
  backend "s3" {}

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.9.1"
    }
  }
}

provider "google" {
  project = var.project_id
  region  = var.region
}
