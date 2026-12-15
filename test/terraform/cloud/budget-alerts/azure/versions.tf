terraform {
  required_version = ">= 1.16.0"

  # The state bucket that state/aws creates, in the lab management account,
  # reached as the operator's profile whatever credentials the provider
  # uses. The key must match this root's key in ../../bootstrap.yaml. The
  # bucket is named at init, as a backend block takes no variables:
  # bootstrap passes -backend-config=bucket=<its state bucket setting>, and
  # a maintainer who runs the root by hand passes the same flag.
  backend "s3" {
    key          = "budget-alerts/azure/terraform.tfstate"
    region       = "eu-north-1"
    profile      = "infraweave-lab"
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.16.0"
    }
  }
}

provider "azurerm" {
  features {}
  # Set from a required variable, not the signed-in CLI's default
  # subscription, so a run cannot apply into a subscription nobody named.
  subscription_id = var.subscription_id
}
