# The bucket every one-time root's backend block names.
output "bucket" {
  value = aws_s3_bucket.state.id
}

output "region" {
  value = var.region
}
output "run_state_role_arn" {
  description = "The role the protected GitHub environments use for run state."
  value       = one(aws_iam_role.run_state[*].arn)
}
