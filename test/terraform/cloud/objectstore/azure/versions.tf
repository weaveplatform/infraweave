terraform {
  required_version = ">= 1.16.0"

  # The state bucket that state/aws creates, in the lab management account,
  # reached as the operator's profile whatever credentials the provider
  # uses. The key must match this root's key in ../../bootstrap.yaml.
  backend "s3" {
    bucket       = "infraweave-lab-tfstate"
    key          = "objectstore/azure/terraform.tfstate"
    region       = "eu-north-1"
    profile      = "infraweave-lab"
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.15.0"
    }
  }
}

provider "azurerm" {
  features {}
  subscription_id = var.subscription_id
  # The storage account allows no shared keys, so the provider manages its
  # container and lifecycle through Entra ID like the job does.
  storage_use_azuread = true
}
