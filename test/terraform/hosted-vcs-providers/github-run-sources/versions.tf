terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, key, region, lock and role at init,
  # as it does for every stage of a cloud run.
  backend "s3" {}

  # The version is the github root's, so both share one lock entry.
  required_providers {
    github = {
      source  = "integrations/github"
      version = "6.13.0"
    }
  }
}

provider "github" {
  owner = var.organization
  token = var.token
}
