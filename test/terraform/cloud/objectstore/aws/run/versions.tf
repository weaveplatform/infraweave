terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, profile and run-specific key at init.
  backend "s3" {
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.74.0"
    }
  }
}

# The provider and the state backend use separate identities.
provider "aws" {
  region              = var.cloud.identifiers.region
  allowed_account_ids = [var.cloud.identifiers.account_id]

  default_tags {
    tags = merge(var.ownership.labels, { "io.infraweave.lab.expires-at" = var.ownership.expires_at })
  }
}
