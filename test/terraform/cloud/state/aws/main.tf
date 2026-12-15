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
  # The run-state role, when workers-identity/aws has created it, and the
  # one prefix it reaches: each cloud run's state and journal.
  run_state = var.run_state_role_arn == null ? [] : [var.run_state_role_arn]
  runs      = "${aws_s3_bucket.state.arn}/runs/*"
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

# A cloud run's state outlives the run only as long as its readback and a
# rerun of its cleanup need; the one-time roots' state, outside runs/,
# keeps every version.
resource "aws_s3_bucket_lifecycle_configuration" "runs" {
  bucket = aws_s3_bucket.state.id

  rule {
    id     = "runs"
    status = "Enabled"
    filter {
      prefix = "runs/"
    }
    noncurrent_version_expiration {
      noncurrent_days = 14
    }
    abort_incomplete_multipart_upload {
      days_after_initiation = 1
    }
    expiration {
      expired_object_delete_marker = true
    }
  }

  depends_on = [aws_s3_bucket_versioning.state]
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
      values   = concat([local.operator_arn], var.admin_principal_arns, local.run_state)
    }
  }

  # The run-state role is exempt from the statement above only so these
  # can bound it: objects and listings under runs/, and no change to the
  # bucket itself. A wrong ARN locks nobody out, because the operator and
  # the administrators stay exempt.
  dynamic "statement" {
    for_each = local.run_state
    content {
      sid           = "DenyRunStateOutsideRuns"
      effect        = "Deny"
      actions       = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:GetObjectVersion", "s3:DeleteObjectVersion"]
      not_resources = [local.runs]
      principals {
        type        = "*"
        identifiers = ["*"]
      }
      condition {
        test     = "ArnEquals"
        variable = "aws:PrincipalArn"
        values   = [statement.value]
      }
    }
  }

  # A listing without a prefix has no s3:prefix, which StringNotLike
  # matches, so it is denied too.
  dynamic "statement" {
    for_each = local.run_state
    content {
      sid       = "DenyRunStateListingOutsideRuns"
      effect    = "Deny"
      actions   = ["s3:ListBucket", "s3:ListBucketVersions"]
      resources = [aws_s3_bucket.state.arn]
      principals {
        type        = "*"
        identifiers = ["*"]
      }
      condition {
        test     = "ArnEquals"
        variable = "aws:PrincipalArn"
        values   = [statement.value]
      }
      condition {
        test     = "StringNotLike"
        variable = "s3:prefix"
        values   = ["runs/*"]
      }
    }
  }

  dynamic "statement" {
    for_each = local.run_state
    content {
      sid       = "DenyRunStateBucketChanges"
      effect    = "Deny"
      actions   = ["s3:PutBucket*", "s3:DeleteBucket*", "s3:PutLifecycleConfiguration", "s3:PutEncryptionConfiguration"]
      resources = [aws_s3_bucket.state.arn]
      principals {
        type        = "*"
        identifiers = ["*"]
      }
      condition {
        test     = "ArnEquals"
        variable = "aws:PrincipalArn"
        values   = [statement.value]
      }
    }
  }

  # The role lives in the dedicated account and the bucket in the
  # management account, so the bucket must allow what the role's own
  # policy grants.
  dynamic "statement" {
    for_each = local.run_state
    content {
      sid       = "AllowRunStateObjects"
      effect    = "Allow"
      actions   = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"]
      resources = [local.runs]
      principals {
        type        = "AWS"
        identifiers = [statement.value]
      }
    }
  }

  dynamic "statement" {
    for_each = local.run_state
    content {
      sid       = "AllowRunStateListing"
      effect    = "Allow"
      actions   = ["s3:ListBucket"]
      resources = [aws_s3_bucket.state.arn]
      principals {
        type        = "AWS"
        identifiers = [statement.value]
      }
      condition {
        test     = "StringLike"
        variable = "s3:prefix"
        values   = ["runs/*"]
      }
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
