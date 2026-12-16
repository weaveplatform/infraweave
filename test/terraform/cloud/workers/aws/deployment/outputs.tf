# The coordinator validates this output against the inputs and the cluster
# stage, then writes its workers entry into the deployment manifest.
output "hosting" {
  value = module.workers.hosting
}

# The identity every pool declares, which the coordinator writes into the
# deployment manifest's workers entry: provider, issuer and subject, and
# the ARN of the AWS role the launchers present to AWS. Null without a
# launcher identity.
output "launcher_identity" {
  value = var.launcher == null ? null : {
    provider          = local.launcher_identity.pool_identity.provider
    issuer            = local.launcher_identity.pool_identity.issuer
    subject           = local.launcher_identity.pool_identity.subject
    aws_principal_arn = aws_eks_pod_identity_association.launcher[0].role_arn
  }
}
