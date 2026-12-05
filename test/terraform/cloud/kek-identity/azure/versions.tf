terraform {
  required_version = ">= 1.16.0"

  # The state bucket that state/aws creates, in the lab management account,
  # reached as the operator's profile whatever credentials the provider
  # uses. The key must match this root's key in ../../bootstrap.yaml.
  backend "s3" {
    bucket       = "infraweave-lab-tfstate"
    key          = "kek-identity/azure/terraform.tfstate"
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
  features {
    key_vault {
      # A destroyed vault is purged, so a later apply can take its name.
      purge_soft_delete_on_destroy = true
    }
  }
  subscription_id = var.subscription_id
  # The provider's default registrations leave out Key Vault, which a
  # subscription that has never held a vault has not registered.
  resource_providers_to_register = ["Microsoft.KeyVault"]
}
