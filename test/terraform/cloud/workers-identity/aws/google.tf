# The AWS roles of infraweave processes hosted on Google Cloud: a server
# or a launcher whose only identity is a Google service account assumes
# its role with the account's ID token for sts.amazonaws.com, through
# Google's built-in provider, so neither holds an AWS key. Each role
# trusts one service account by its unique ID, which no other account
# can take even after the first is deleted, and may only assume the
# roles of google_assumable_roles from its session, chained, so for an
# hour at most.
#
# accounts.google.com:aud is the token's azp, the service account's
# unique ID, when it has one, and oaud its aud; that mapping is what the
# real-cloud proof confirms.
# ref: decision 0020 § "Hosting on Google Cloud"

locals {
  google_assumable = coalescelist(var.google_assumable_roles, ["${local.iam}:role/iwlab-*"])
}

data "aws_iam_policy_document" "google_trust" {
  for_each = var.google_service_accounts

  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]

    principals {
      type        = "Federated"
      identifiers = ["accounts.google.com"]
    }

    condition {
      test     = "StringEquals"
      variable = "accounts.google.com:sub"
      values   = [each.value]
    }

    condition {
      test     = "StringEquals"
      variable = "accounts.google.com:aud"
      values   = [each.value]
    }

    condition {
      test     = "StringEquals"
      variable = "accounts.google.com:oaud"
      values   = ["sts.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "google" {
  for_each             = var.google_service_accounts
  name                 = "infraweave-gcp-${each.key}"
  path                 = "/infraweave-gcp/"
  description          = "The AWS identity of the infraweave ${each.key} hosted on Google Cloud as the service account ${each.value}."
  assume_role_policy   = data.aws_iam_policy_document.google_trust[each.key].json
  max_session_duration = 3600
}

data "aws_iam_policy_document" "google_assume" {
  statement {
    actions   = ["sts:AssumeRole", "sts:TagSession"]
    resources = local.google_assumable
  }
}

resource "aws_iam_role_policy" "google" {
  for_each = var.google_service_accounts
  name     = "assume-integration-roles"
  role     = aws_iam_role.google[each.key].id
  policy   = data.aws_iam_policy_document.google_assume.json
}
