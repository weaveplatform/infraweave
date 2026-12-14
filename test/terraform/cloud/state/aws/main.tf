data "aws_caller_identity" "current" {}

data "aws_partition" "current" {}

locals {
  # Every one-time root's backend takes this bucket from init's
  # -backend-config, which bootstrap fills from the same default, the
  # state.bucket of ../../bootstrap.yaml, so one committed value names the
  # lab's bucket. S3 bucket names are global, so a second lab sets this
  # root's bucket input and bootstrap's state-bucket setting to its own name.
  bucket = coalesce(var.bucket, yamldecode(file("${path.module}/../../bootstrap.yaml")).state.bucket)
  # The IAM user the maintainer's infraweave-lab profile signs in as,
  # created outside Terraform so neither it nor its key is in any state.
  operator_arn = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:user/infraweave-lab-operator"
}

resource "aws_s3_bucket" "state" {
  bucket = local.bucket

  # Every one-time root's state, and every earlier version of it, lives
  # here; losing the bucket orphans every lab account's resources.
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_ownership_controls" "state" {
  bucket = aws_s3_bucket.state.id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

resource "aws_s3_bucket_public_access_block" "state" {
  bucket                  = aws_s3_bucket.state.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

# Each apply's state stays as a version, so a bad apply can be rolled back.
resource "aws_s3_bucket_versioning" "state" {
  bucket = aws_s3_bucket.state.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "state" {
  bucket = aws_s3_bucket.state.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

data "aws_iam_policy_document" "state" {
  # Nobody but the operator and the administrators reaches the bucket, even
  # with s3:* in an identity policy of the same account.
  statement {
    sid       = "OnlyOperatorAndAdministrators"
    effect    = "Deny"
    actions   = ["s3:*"]
    resources = [aws_s3_bucket.state.arn, "${aws_s3_bucket.state.arn}/*"]
    principals {
      type        = "*"
      identifiers = ["*"]
    }
    condition {
      test     = "ArnNotLike"
      variable = "aws:PrincipalArn"
      values   = concat([local.operator_arn], var.admin_principal_arns)
    }
  }

  statement {
    sid       = "TLSOnly"
    effect    = "Deny"
    actions   = ["s3:*"]
    resources = [aws_s3_bucket.state.arn, "${aws_s3_bucket.state.arn}/*"]
    principals {
      type        = "*"
      identifiers = ["*"]
    }
    condition {
      test     = "Bool"
      variable = "aws:SecureTransport"
      values   = ["false"]
    }
  }

  # The operator's only IAM policy is assume-lab, so this grant is all it
  # has here: reading and writing state and its .tflock lock files.
  statement {
    sid       = "OperatorListsState"
    effect    = "Allow"
    actions   = ["s3:ListBucket"]
    resources = [aws_s3_bucket.state.arn]
    principals {
      type        = "AWS"
      identifiers = [local.operator_arn]
    }
  }

  statement {
    sid       = "OperatorReadsAndWritesState"
    effect    = "Allow"
    actions   = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"]
    resources = ["${aws_s3_bucket.state.arn}/*"]
    principals {
      type        = "AWS"
      identifiers = [local.operator_arn]
    }
  }
}

resource "aws_s3_bucket_policy" "state" {
  bucket = aws_s3_bucket.state.id
  policy = data.aws_iam_policy_document.state.json

  depends_on = [aws_s3_bucket_public_access_block.state]
}
