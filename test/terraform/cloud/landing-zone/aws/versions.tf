terraform {
  required_version = ">= 1.16.0"

  # The state bucket that state/aws creates, in the lab management account,
  # reached as the operator's profile whatever credentials the provider
  # uses. The key must match this root's key in ../../bootstrap.yaml.
  backend "s3" {
    bucket       = "infraweave-lab-tfstate"
    key          = "landing-zone/aws/terraform.tfstate"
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

# The account that becomes the Organization's management account; only its
# credentials may create the Organization and a member account.
provider "aws" {
  region = var.region
}
