terraform {
  required_version = ">= 1.16.0"

  # The vcs platform supplies the stage's private state path, which
  # Terraform ignores for a root without this block, keeping the state
  # beside the root where the destroy never looks.
  backend "local" {}

  required_providers {
    gitlab = {
      source  = "gitlabhq/gitlab"
      version = "19.7.0"
    }
    time = {
      source  = "hashicorp/time"
      version = "0.14.2"
    }
  }
}

# GITLAB_TOKEN holds the container's administrator's token, which the
# job makes for the run, or on gitlab.com the parent group's owner's. The
# container's certificate is the job's own, which cacert_file trusts;
# gitlab.com's chains to the system's roots, which an empty ca_file leaves
# trusted alone.
provider "gitlab" {
  base_url    = "${var.host}/api/v4/"
  cacert_file = var.ca_file == "" ? null : var.ca_file
}
