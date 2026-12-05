locals {
  actions = {
    writer  = ["s3:GetObject", "s3:PutObject", "s3:AbortMultipartUpload"]
    deleter = ["s3:GetObject", "s3:PutObject", "s3:AbortMultipartUpload", "s3:DeleteObject"]
  }
}

resource "aws_s3_bucket" "fixture" {
  bucket        = "iw-obj-${substr(sha256("${var.cloud.identifiers.account_id}/${var.ownership.owner}"), 0, 32)}"
  force_destroy = true

  lifecycle {
    precondition {
      condition = var.test_roles.writer != var.test_roles.deleter && alltrue([
        for role in var.test_roles : can(regex("^arn:aws:iam::${var.cloud.identifiers.account_id}:role/[^ ]+$", role))
      ])
      error_message = "The writer and deleter must name distinct roles in the lab account."
    }
  }
}

resource "aws_s3_bucket_public_access_block" "fixture" {
  bucket                  = aws_s3_bucket.fixture.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_ownership_controls" "fixture" {
  bucket = aws_s3_bucket.fixture.id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

data "aws_iam_policy_document" "fixture" {
  # ListBucket is needed for S3 to report a missing key as 404.
  statement {
    actions   = ["s3:ListBucket"]
    resources = [aws_s3_bucket.fixture.arn]
    principals {
      type        = "AWS"
      identifiers = values(var.test_roles)
    }
  }

  dynamic "statement" {
    for_each = local.actions
    content {
      actions   = statement.value
      resources = ["${aws_s3_bucket.fixture.arn}/*"]
      principals {
        type        = "AWS"
        identifiers = [var.test_roles[statement.key]]
      }
    }
  }
}

resource "aws_s3_bucket_policy" "fixture" {
  bucket = aws_s3_bucket.fixture.id
  policy = data.aws_iam_policy_document.fixture.json

  depends_on = [aws_s3_bucket_public_access_block.fixture, aws_s3_bucket_ownership_controls.fixture]
}

output "test_environment" {
  value = {
    INFRAWEAVE_TEST_S3_BUCKET = aws_s3_bucket.fixture.bucket
    INFRAWEAVE_TEST_S3_REGION = var.cloud.identifiers.region
  }
}
