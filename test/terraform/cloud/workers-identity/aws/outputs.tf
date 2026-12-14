# The values a cloud run's workflow reads as its environment's
# secrets.

output "role_arn" {
  value = aws_iam_role.ci.arn
}

output "region" {
  value = var.region
}

# What the worker stages must use for every role and policy they create;
# they belong in the stage variables of WORKERS_AWS_INPUTS.
output "stage_scope" {
  value = {
    name_prefix          = var.name_prefix
    iam_path             = var.iam_path
    permissions_boundary = aws_iam_policy.boundary.arn
  }
}

# The roles Google-hosted processes assume, by name: the server's
# cloud.aws.role_arn and the launchers' launcher.cloud.aws.role_arn.
output "gcp_role_arns" {
  value = { for name, r in aws_iam_role.gcp : name => r.arn }
}

# The roles Azure-hosted processes assume, by name: the server's
# cloud.aws.role_arn and the launchers' launcher.cloud.aws.role_arn.
output "azure_role_arns" {
  value = { for name, r in aws_iam_role.azure : name => r.arn }
}

# The account's outbound identity federation issuer: the issuer of the
# Entra federated credentials and AWS_IAM_ROLE pools that trust the
# AWS-hosted roles, null while the federation is off.
output "web_identity_issuer" {
  value = one(aws_iam_outbound_web_identity_federation.this[*].issuer_identifier)
}

# The account's GitHub OIDC provider, which this root owns: objectstore/aws
# trusts it through its github_oidc_provider_arn input, because an account
# holds one provider per issuer.
output "github_oidc_provider_arn" {
  value = local.oidc_provider_arn
}

# The one role that reaches the state bucket's runs/ prefix: state/aws's
# run_state_role_arn input, so the bucket admits it.
output "run_state_role_arn" {
  value = aws_iam_role.run_state.arn
}
