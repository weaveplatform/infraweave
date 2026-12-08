terraform {
  required_version = ">= 1.16.0"

  # The vcs platform supplies the stage's private state path, which
  # Terraform ignores for a root without this block, keeping the state
  # beside the root where the destroy never looks.
  backend "local" {}

  required_providers {
    azuredevops = {
      source  = "microsoft/azuredevops"
      version = "1.16.0"
    }
  }
}

# AZDO_ORG_SERVICE_URL names the lab organization and
# AZDO_PERSONAL_ACCESS_TOKEN holds a token that creates and deletes the
# project's repositories.
provider "azuredevops" {}
