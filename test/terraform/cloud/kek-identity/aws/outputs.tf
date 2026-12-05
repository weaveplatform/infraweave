output "config" {
  value = jsonencode({
    identifiers = {
      account_id = local.account
      region     = var.region
    }
    variables = {
      tester_role      = aws_iam_role.tester.arn
      provisioner_role = aws_iam_role.provisioner.arn
    }
    provisioner = aws_iam_role.provisioner.arn
  })
}
