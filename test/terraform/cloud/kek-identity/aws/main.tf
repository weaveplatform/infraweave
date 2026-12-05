locals {
  environment = "kek-cloud"
}

resource "aws_iam_role" "tester" {
  name                 = "infraweave-kek-cloud-tester"
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  max_session_duration = 7200
}

data "aws_iam_policy_document" "provisioner" {
  # Each key's own policy grants permission to manage it. This policy
  # permits creation of tagged fixture signing keys in the lab region.
  statement {
    sid       = "CreateRunSigningKeys"
    actions   = ["kms:CreateKey"]
    resources = ["*"]
    condition {
      test     = "StringEquals"
      variable = "aws:RequestedRegion"
      values   = [var.region]
    }
    condition {
      test     = "StringEquals"
      variable = "kms:KeyUsage"
      values   = ["SIGN_VERIFY"]
    }
    condition {
      test     = "StringEquals"
      variable = "kms:KeySpec"
      values   = ["ECC_NIST_P256", "RSA_3072"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:RequestTag/io.infraweave.lab.batch"
      values   = [local.environment]
    }
    condition {
      test     = "StringLike"
      variable = "aws:RequestTag/io.infraweave.lab.owner"
      values   = ["iw-lab-*"]
    }
  }

  statement {
    sid       = "TagRunSigningKeys"
    actions   = ["kms:TagResource"]
    resources = ["arn:aws:kms:${var.region}:${local.account}:key/*"]
    condition {
      test     = "StringEquals"
      variable = "aws:RequestTag/io.infraweave.lab.batch"
      values   = [local.environment]
    }
    condition {
      test     = "StringLike"
      variable = "aws:RequestTag/io.infraweave.lab.owner"
      values   = ["iw-lab-*"]
    }
  }

  statement {
    sid       = "FindTaggedResources"
    actions   = ["tag:GetResources"]
    resources = ["*"]
  }
}

resource "aws_iam_role_policy" "provisioner" {
  name   = "fixture-provisioner"
  role   = aws_iam_role.provisioner.id
  policy = data.aws_iam_policy_document.provisioner.json
}
