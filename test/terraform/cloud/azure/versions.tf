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
    time = {
      source  = "hashicorp/time"
      version = "0.14.2"
    }
  }
}

provider "azurerm" {
  features {
    key_vault {
      # A destroyed vault is purged, so its name and keys leave nothing
      # behind for cleanup's readback to find.
      purge_soft_delete_on_destroy = true
    }
  }
  subscription_id = var.subscription_id
  # The storage account allows no shared keys, so the provider reads it
  # through Entra ID like the server does.
  storage_use_azuread = true
  # The provider's default registrations leave out these services, which a
  # subscription that has never held one has not registered. A lab CI
  # identity may register nothing; workers-identity/azure registers them.
  resource_provider_registrations = var.register_resource_providers ? null : "none"
  resource_providers_to_register = var.register_resource_providers ? [
    "Microsoft.App",
    "Microsoft.DBforPostgreSQL",
    "Microsoft.KeyVault",
    "Microsoft.OperationalInsights",
  ] : []
}
