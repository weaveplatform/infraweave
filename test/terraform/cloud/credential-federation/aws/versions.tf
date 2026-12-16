terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, key, region, lock and role at init.
  backend "s3" {}

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.9.1"
    }
  }
}

provider "aws" {
  region = var.region
  # Credentials that resolve to any account other than the landing zone's
  # fail before Terraform reads or changes anything.
  allowed_account_ids = var.landing_zone_role_arn == null ? null : [split(":", var.landing_zone_role_arn)[4]]

  dynamic "assume_role" {
    for_each = var.landing_zone_role_arn == null ? [] : [var.landing_zone_role_arn]
    content {
      role_arn = assume_role.value
    }
  }

  # The provider, the roles and the parameters carry the run's ownership
  # labels, which the reaper's owner search and its tag-conditioned deletes
  # read, and the owner's expiry.
  default_tags {
    tags = merge(var.ownership.labels, { "io.infraweave.lab.expires-at" = var.ownership.expires_at })
  }
}
