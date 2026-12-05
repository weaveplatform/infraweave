locals {
  environment = "objectstore-cloud"
  buckets     = "arn:aws:s3:::iw-obj-*"
  test_roles  = toset(["writer", "deleter"])
}

resource "aws_iam_role" "tester" {
  for_each             = local.test_roles
  name                 = "infraweave-objectstore-fixture-${each.key}"
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  max_session_duration = 7200
}

data "aws_iam_policy_document" "provisioner" {
  statement {
    sid       = "CreateRunBucket"
    actions   = ["s3:CreateBucket"]
    resources = [local.buckets]
    condition {
      test     = "StringEquals"
      variable = "aws:RequestedRegion"
      values   = [var.region]
    }
  }

  statement {
    sid = "ManageAndVerifyRunBucket"
    actions = [
      "s3:DeleteBucket",
      "s3:DeleteBucketPolicy",
      "s3:GetBucket*",
      "s3:GetAccelerateConfiguration",
      "s3:GetEncryptionConfiguration",
      "s3:GetLifecycleConfiguration",
      "s3:GetReplicationConfiguration",
      "s3:ListBucket",
      "s3:ListBucketMultipartUploads",
      "s3:ListBucketVersions",
      "s3:PutBucketOwnershipControls",
      "s3:PutBucketPolicy",
      "s3:PutBucketPublicAccessBlock",
      "s3:PutBucketTagging",
    ]
    resources = [local.buckets]
    condition {
      test     = "StringEquals"
      variable = "s3:ResourceAccount"
      values   = [local.account]
    }
  }

  statement {
    sid       = "VerifyRunBucketAbsence"
    actions   = ["s3:GetBucketTagging"]
    resources = [local.buckets]
    condition {
      test     = "StringEqualsIfExists"
      variable = "s3:ResourceAccount"
      values   = [local.account]
    }
  }

  statement {
    sid       = "EmptyRunBucket"
    actions   = ["s3:AbortMultipartUpload", "s3:DeleteObject", "s3:DeleteObjectVersion"]
    resources = ["${local.buckets}/*"]
    condition {
      test     = "StringEquals"
      variable = "s3:ResourceAccount"
      values   = [local.account]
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
