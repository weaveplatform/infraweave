data "aws_caller_identity" "current" {}

locals {
  assumed_provisioner = "arn:aws:sts::${var.cloud.identifiers.account_id}:assumed-role/${basename(var.provisioner_role)}/"
}

data "aws_iam_policy_document" "fixture" {
  # Retain emergency access by the account root. Key management by the
  # provisioner is authorized individually on each owned fixture key.
  statement {
    actions   = ["kms:*"]
    resources = ["*"]
    principals {
      type        = "AWS"
      identifiers = ["arn:aws:iam::${var.cloud.identifiers.account_id}:root"]
    }
    condition {
      test     = "ArnEquals"
      variable = "aws:PrincipalArn"
      values   = ["arn:aws:iam::${var.cloud.identifiers.account_id}:root"]
    }
  }

  statement {
    actions = [
      "kms:DescribeKey",
      "kms:GetKeyPolicy",
      "kms:GetKeyRotationStatus",
      "kms:ListResourceTags",
      "kms:PutKeyPolicy",
      "kms:ScheduleKeyDeletion",
    ]
    resources = ["*"]
    principals {
      type        = "AWS"
      identifiers = [var.provisioner_role]
    }
  }

  statement {
    actions   = ["kms:GetPublicKey", "kms:Sign"]
    resources = ["*"]
    principals {
      type        = "AWS"
      identifiers = [var.tester_role]
    }
  }
}

resource "aws_kms_key" "fixture" {
  for_each = {
    signing    = "ECC_NIST_P256"
    federation = "RSA_3072"
  }

  description              = "InfraWeave lab ${var.ownership.owner} ${each.key}"
  customer_master_key_spec = each.value
  key_usage                = "SIGN_VERIFY"
  deletion_window_in_days  = 7
  policy                   = data.aws_iam_policy_document.fixture.json

  lifecycle {
    precondition {
      condition = var.tester_role != var.provisioner_role && alltrue([
        for role in [var.provisioner_role, var.tester_role] : can(regex("^arn:aws:iam::${var.cloud.identifiers.account_id}:role/[^ ]+$", role))
      ])
      error_message = "The tester and provisioner must name distinct roles in the lab account."
    }
    precondition {
      condition     = startswith(data.aws_caller_identity.current.arn, local.assumed_provisioner)
      error_message = "Use an assumed session of the fixture provisioner to apply these keys."
    }
  }
}

output "test_environment" {
  value = {
    INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY    = aws_kms_key.fixture["signing"].arn
    INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY = aws_kms_key.fixture["federation"].arn
  }
}
