# The launchers' AWS role, for a pool that serves AWS integrations: the
# identity's role trusts exactly its principal ID, through an IAM OIDC
# provider of the tenant's v2.0 issuer that lists the identity's
# client ID, for tokens issued for the Entra application
# entra_audience_client_id names, the module's own provider or the existing one
# aws_role.existing_oidc_provider_arn names, and may only assume the
# worker integrations' roles.
module "aws_role" {
  count  = var.aws_role == null ? 0 : 1
  source = "../../../modules/aws/cross-cloud-role"

  name_prefix           = var.aws_role.name_prefix
  role_scope            = var.aws_role.role_scope
  integration_role_arns = var.aws_role.worker_integration_role_arns
  # An account holds one OIDC provider per issuer, so an account whose
  # Azure-hosted server already trusts the tenant passes that provider,
  # which must list the identity's client ID.
  existing_oidc_provider_arns = var.aws_role.existing_oidc_provider_arn == null ? {} : { (local.issuer) = var.aws_role.existing_oidc_provider_arn }
  identities = {
    launcher = {
      provider  = "azure"
      issuer    = local.issuer
      subject   = azurerm_user_assigned_identity.launcher.principal_id
      client_id = azurerm_user_assigned_identity.launcher.client_id
      audience  = var.entra_audience_client_id
    }
  }
}
