data "aws_caller_identity" "current" {}

data "aws_partition" "current" {}

locals {
  # Every one-time root's backend block names this bucket literally, as a
  # backend block takes no variables.
  bucket = "infraweave-lab-tfstate"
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
  # Admit only the maintainer principals and the role scoped to run state.
  statement {
    sid       = "OnlyStatePrincipals"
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
      values   = concat([local.operator_arn], var.admin_principal_arns, aws_iam_role.run_state[*].arn)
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

  dynamic "statement" {
    for_each = aws_iam_role.run_state
    content {
      sid       = "RunRoleListsRunState"
      effect    = "Allow"
      actions   = ["s3:ListBucket"]
      resources = [aws_s3_bucket.state.arn]
      principals {
        type        = "AWS"
        identifiers = [statement.value.arn]
      }
      condition {
        test     = "StringLike"
        variable = "s3:prefix"
        values   = ["runs/*"]
      }
    }
  }

  dynamic "statement" {
    for_each = aws_iam_role.run_state
    content {
      sid       = "RunRoleManagesRunState"
      effect    = "Allow"
      actions   = ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"]
      resources = ["${aws_s3_bucket.state.arn}/runs/*"]
      principals {
        type        = "AWS"
        identifiers = [statement.value.arn]
      }
    }
  }
}

resource "aws_s3_bucket_policy" "state" {
  bucket = aws_s3_bucket.state.id
  policy = data.aws_iam_policy_document.state.json

  depends_on = [aws_s3_bucket_public_access_block.state]
}
