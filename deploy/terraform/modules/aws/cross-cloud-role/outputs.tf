# Each identity's role ARN, by name: cloud.aws.role_arn of a server, and
# launcher.cloud.aws.role_arn of a launcher.
output "role_arns" {
  value = { for name, role in aws_iam_role.this : name => role.arn }
}

# Each identity's role's one inline policy, by name, as the JSON IAM
# holds: what the role may do beyond its trust.
output "policies" {
  value = { for name, policy in aws_iam_role_policy.integration : name => policy.policy }
}

# The IAM OIDC provider each azure identity's role trusts, by issuer: the
# module's own or the existing one it was given. Another installation
# identity of the same tenant in this account passes these as its
# existing_oidc_provider_arns.
output "oidc_provider_arns" {
  value = local.provider_arns
}
