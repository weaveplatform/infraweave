data "aws_caller_identity" "current" {}

data "aws_iam_openid_connect_provider" "github" {
  url = "https://token.actions.githubusercontent.com"
}

locals {
  account            = data.aws_caller_identity.current.account_id
  repository_subject = "repo:weaveplatform@336817058/infraweave@1436683462"
}

data "aws_iam_policy_document" "trust" {
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]

    principals {
      type        = "Federated"
      identifiers = [data.aws_iam_openid_connect_provider.github.arn]
    }

    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }

    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = ["${local.repository_subject}:environment:${local.environment}"]
    }
  }
}

resource "aws_iam_role" "provisioner" {
  name                 = "infraweave-${local.environment}-provisioner"
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  max_session_duration = 7200
}
