terraform {
  required_version = ">= 1.16.0"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
    time = {
      source  = "hashicorp/time"
      version = "0.14.2"
    }
  }

  # The cloud run supplies an owner-private state path at init.
  backend "local" {}
}

provider "google" {
  project = var.project_id
  region  = var.region
}
