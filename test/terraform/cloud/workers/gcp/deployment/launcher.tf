# The launchers run as the launcher service account the gcp inputs name:
# its iam.gke.io/gcp-service-account annotation on the controller's
# service account, which holds roles/iam.workloadIdentityUser on it
# through the project's workload pool, lets the GKE metadata server give
# the controller the account's ID token. The launchers assume their AWS
# role, the aws inputs' launcherIdentity.hostRoleArns.gcp, with that token,
# and every pool declares the account as a GCP_SERVICE_ACCOUNT by its
# unique ID.

locals {
  launcher_identity = var.launcher == null ? null : {
    service_account_annotations = { "iam.gke.io/gcp-service-account" = var.launcher.service_account }
    aws = {
      identity = "gcp"
      role_arn = var.launcher.aws_role_arn
    }
    pool_identity = {
      provider = "GCP_SERVICE_ACCOUNT"
      issuer   = "https://accounts.google.com"
      subject  = var.launcher.unique_id
    }
  }
}
