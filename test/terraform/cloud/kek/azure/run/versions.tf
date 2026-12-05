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
  features {
    key_vault {
      purge_soft_delete_on_destroy       = false
      purge_soft_deleted_keys_on_destroy = false
      recover_soft_deleted_key_vaults    = false
      recover_soft_deleted_keys          = false
    }
  }
  tenant_id                       = var.cloud.identifiers.tenant_id
  subscription_id                 = var.cloud.identifiers.subscription_id
  resource_provider_registrations = "none"
}
