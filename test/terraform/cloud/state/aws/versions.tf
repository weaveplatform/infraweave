terraform {
  required_version = ">= 1.16.0"

  # The bucket this root creates holds its own state too. The first apply
  # runs on a local backend_override.tf, then init -migrate-state moves the
  # state in (docs/testing/bootstrap.md, "Runbook"). The bucket is named at
  # init with -backend-config=bucket=<name>, as a backend block takes no
  # variables.
  backend "s3" {
    key          = "state/aws/terraform.tfstate"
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

# The lab management account, as one of admin_principal_arns: the operator
# may read and write state but cannot change the bucket.
provider "aws" {
  region = var.region
}
