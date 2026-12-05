terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, profile and run-specific key at init.
  backend "s3" {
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
  tenant_id                       = var.cloud.identifiers.tenant_id
  subscription_id                 = var.cloud.identifiers.subscription_id
  resource_provider_registrations = "none"
  storage_use_azuread             = true
}
