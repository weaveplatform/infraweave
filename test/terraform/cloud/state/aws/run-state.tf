locals {
  repository_subject = "repo:weaveplatform@336817058/infraweave@1436683462"
  github_oidc_arn    = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:oidc-provider/token.actions.githubusercontent.com"
}

data "aws_iam_policy_document" "run_state_trust" {
  count = var.run_state_github_oidc_provider_arn == null ? 0 : 1

  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = [var.run_state_github_oidc_provider_arn]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = [for name in var.run_state_environments : "${local.repository_subject}:environment:${name}"]
    }
  }
}

resource "aws_iam_role" "run_state" {
  count = var.run_state_github_oidc_provider_arn == null ? 0 : 1

  name                 = "infraweave-lab-run-state"
  assume_role_policy   = data.aws_iam_policy_document.run_state_trust[0].json
  max_session_duration = 21600

  lifecycle {
    precondition {
      condition     = var.run_state_github_oidc_provider_arn == local.github_oidc_arn
      error_message = "Run state must use the GitHub Actions OIDC provider in the state bucket's account."
    }
  }
}

# Keep current objects available for recovery. Only versions already
# superseded by newer state or retired after verified cleanup expire.
resource "aws_s3_bucket_lifecycle_configuration" "run_state" {
  bucket = aws_s3_bucket.state.id

  rule {
    id     = "retire-superseded-run-state"
    status = "Enabled"

    filter {
      prefix = "runs/"
    }

    noncurrent_version_expiration {
      noncurrent_days = 7
    }

    expiration {
      expired_object_delete_marker = true
    }
  }

  depends_on = [aws_s3_bucket_versioning.state]
}
