terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, key, region, lock and role at init.
  backend "s3" {}

  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.16.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.9.1"
    }
  }
}

provider "azurerm" {
  features {}
  subscription_id = var.subscription_id
  # The storage account allows no shared keys, so the provider writes the
  # blobs through Entra ID.
  storage_use_azuread = true
  # A lab CI identity may register no resource provider; the storage and
  # managed identity providers are registered when workers-identity/azure
  # is applied.
  resource_provider_registrations = "none"
}
