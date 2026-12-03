# The bucket every one-time root's backend block names.
output "bucket" {
  value = aws_s3_bucket.state.id
}

output "region" {
  value = var.region
}
