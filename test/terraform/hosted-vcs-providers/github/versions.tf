terraform {
  required_version = ">= 1.16.0"

  # The vcs platform supplies the stage's private state path, which
  # Terraform ignores for a root without this block, keeping the state
  # beside the root where the destroy never looks.
  backend "local" {}

  required_providers {
    github = {
      source  = "integrations/github"
      version = "6.13.0"
    }
  }
}

provider "github" {
  owner = var.organization
  token = var.token
}
