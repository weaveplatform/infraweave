output "config" {
  value = jsonencode({
    identifiers = {
      account_id = local.account
      region     = var.region
    }
    variables = {
      test_roles = { for name, role in aws_iam_role.tester : name => role.arn }
    }
    provisioner = aws_iam_role.provisioner.arn
  })
}
