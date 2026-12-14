terraform {
  required_version = ">= 1.16.0"

  # The state bucket that state/aws creates, in the lab management account,
  # reached as the operator's profile whatever credentials the provider
  # uses. The key must match this root's key in ../../bootstrap.yaml. The
  # bucket is named at init, as a backend block takes no variables:
  # bootstrap passes -backend-config=bucket=<its state bucket setting>, and
  # a maintainer who runs the root by hand passes the same flag.
  backend "s3" {
    key          = "workers-identity/aws/terraform.tfstate"
    region       = "eu-north-1"
    profile      = "infraweave-lab"
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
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
}
