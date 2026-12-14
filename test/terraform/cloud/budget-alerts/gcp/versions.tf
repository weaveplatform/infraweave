terraform {
  required_version = ">= 1.16.0"

  # The state bucket that state/aws creates, in the lab management account,
  # reached as the operator's profile whatever credentials the provider
  # uses. The key must match this root's key in ../../bootstrap.yaml. The
  # bucket is named at init, as a backend block takes no variables:
  # bootstrap passes -backend-config=bucket=<its state bucket setting>, and
  # a maintainer who runs the root by hand passes the same flag.
  backend "s3" {
    key          = "budget-alerts/gcp/terraform.tfstate"
    region       = "eu-north-1"
    profile      = "infraweave-lab"
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
  }
}

# The Budgets API bills its quota to a project. user_project_override sends
# the project as the quota project, so the request does not fall back to
# the quota project of the caller's application default credentials.
provider "google" {
  project               = var.project_id
  billing_project       = var.project_id
  user_project_override = true
}
