terraform {
  required_version = ">= 1.16.0"

  # The vcs platform supplies the stage's private state path, which
  # Terraform ignores for a root without this block, keeping the state
  # beside the root where the destroy never looks.
  backend "local" {}

  required_providers {
    bitbucket = {
      source  = "DrFaust92/bitbucket"
      version = "2.57.0"
    }
  }
}

# BITBUCKET_USERNAME and BITBUCKET_PASSWORD hold the lab account's e-mail
# and an API token that creates and deletes the workspace's repositories.
provider "bitbucket" {}
