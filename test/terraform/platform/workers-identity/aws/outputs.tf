# The values the managed-cloud-workers workflow reads as its environment's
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
output "google_role_arns" {
  value = { for name, r in aws_iam_role.google : name => r.arn }
}
