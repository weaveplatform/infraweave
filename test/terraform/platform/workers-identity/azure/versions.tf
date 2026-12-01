terraform {
  required_version = ">= 1.16.0"

  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.15.0"
    }
    azuread = {
      source  = "hashicorp/azuread"
      version = "3.10.0"
    }
  }
}

# The tenant of the signed-in principal, which google.tf changes only
# when entra_application_object_id is set.
provider "azuread" {}

provider "azurerm" {
  features {}
  subscription_id = var.subscription_id
  # The worker identity cannot register resource providers, so the stages
  # and platform/azure register none and applying this root registers the
  # ones they use.
  resource_providers_to_register = [
    "Microsoft.App",
    "Microsoft.Compute",
    "Microsoft.ContainerService",
    "Microsoft.DBforPostgreSQL",
    "Microsoft.KeyVault",
    "Microsoft.ManagedIdentity",
    "Microsoft.Network",
    "Microsoft.OperationalInsights",
  ]
}
