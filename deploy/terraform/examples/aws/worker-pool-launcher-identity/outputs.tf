# The identity each pool declares, and each relying party a run's
# WORKER_IDENTITY reaches trusts: provider, issuer and subject.
output "pool_identity" {
  value = local.launcher_identity.pool_identity
}

# The role the launchers run as, which each AWS integration this pool
# serves names in its role's trust, with the integration's external ID.
output "aws_role_arn" {
  value = aws_iam_role.launcher.arn
}

# What the example gives the worker module as launcher_identity.
output "launcher_identity" {
  value = local.launcher_identity
}

output "hosting" {
  value = module.workers.hosting
}
