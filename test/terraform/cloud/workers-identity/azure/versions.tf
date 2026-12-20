terraform {
  required_version = ">= 1.16.0"

  # The state bucket that state/aws creates, in the lab management account,
  # reached as the operator's profile whatever credentials the provider
  # uses. The key must match this root's key in ../../bootstrap.yaml. The
  # bucket is named at init, as a backend block takes no variables:
  # bootstrap passes -backend-config=bucket=<its state bucket setting>, and
  # a maintainer who runs the root by hand passes the same flag.
  backend "s3" {
    key          = "workers-identity/azure/terraform.tfstate"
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
    azuread = {
      source  = "hashicorp/azuread"
      version = "3.10.0"
    }
  }
}

# The tenant of the signed-in principal, a tenant administrator:
# operator.tf registers the operator application and grants it, and
# server.tf the server identity, a Microsoft Graph permission, gcp.tf,
# aws.tf and server.tf add federated credentials to the application, and
# grant.tf registers the grant principal and its custom directory role.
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
