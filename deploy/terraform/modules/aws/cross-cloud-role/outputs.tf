# Each identity's role ARN, by name: cloud.aws.role_arn of a server, and
# launcher.cloud.aws.role_arn of a launcher.
output "role_arns" {
  value = { for name, role in aws_iam_role.this : name => role.arn }
}
