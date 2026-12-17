# The values the object-storage-drivers capability profile files of
# cloud-hosting-environments.yml read as their environment's secrets.

output "bucket" {
  value = aws_s3_bucket.objectstore.bucket
}

output "region" {
  value = var.region
}

output "roles" {
  value = { for k, r in aws_iam_role.objectstore : k => r.arn }
}
