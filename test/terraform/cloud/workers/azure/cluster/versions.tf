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

# The caller's own Azure CLI sign-in, which must already resolve to the lab
# tenant and subscription: the coordinator's preflight checks the CLI's
# account against cloud.identifiers, the provider asks for no other, and
# the module refuses a sign-in that resolves elsewhere before it changes
# anything. The workers identity cannot register resource providers, so
# none is; applying workers-identity/azure registers them.
provider "azurerm" {
  features {}
  tenant_id                       = var.cloud.identifiers.tenant_id
  subscription_id                 = var.cloud.identifiers.subscription_id
  resource_provider_registrations = "none"
}
