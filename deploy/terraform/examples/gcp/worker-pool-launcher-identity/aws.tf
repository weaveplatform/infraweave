# The launchers' AWS role, for a pool that serves AWS integrations: it
# trusts Google's accounts.google.com for exactly the service account's
# unique ID, as both the token's sub and its azp, and may only assume the
# worker integrations' roles.
module "aws_role" {
  count  = var.aws_role == null ? 0 : 1
  source = "../../../modules/aws/cross-cloud-role"

  name_prefix           = var.aws_role.name_prefix
  role_scope            = var.aws_role.role_scope
  integration_role_arns = var.aws_role.worker_integration_role_arns
  identities = {
    launcher = {
      provider = "gcp"
      issuer   = "https://accounts.google.com"
      subject  = google_service_account.launcher.unique_id
      audience = google_service_account.launcher.unique_id
    }
  }
}
