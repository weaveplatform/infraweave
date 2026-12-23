# The identity each pool declares, and each relying party a run's
# WORKER_IDENTITY reaches trusts: provider, issuer and subject.
output "pool_identity" {
  value = local.launcher_identity.pool_identity
}

# The role the launchers assume, which each AWS integration this pool
# serves names in its role's trust, with the integration's external ID.
# Null without aws_role.
output "aws_role_arn" {
  value = var.aws_role == null ? null : module.aws_role[0].role_arns.launcher
}

# The identity's client ID, the azp of its tokens, which the tenant's IAM
# OIDC provider lists: with aws_role.existing_oidc_provider_arn, its owner
# adds it there.
output "launcher_client_id" {
  value = azurerm_user_assigned_identity.launcher.client_id
}

# What the example gives the worker module as launcher_identity.
output "launcher_identity" {
  value = local.launcher_identity
}

output "hosting" {
  value = module.workers.hosting
}
