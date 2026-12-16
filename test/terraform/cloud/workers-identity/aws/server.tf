# The infraweave server's identity on every aws hosting deployment: one
# role that outlives every run, so the Entra federated credential and the
# Google Cloud provider that trust it each name one ARN, and Entra matches
# a credential's subject exactly. ECS tasks of the account and region
# assume it. Each run attaches its own grants to it as one inline policy
# named for its owner, iw-lab-<hex>, which the run's teardown removes, so
# two runs on the hosting environment never remove each other's grants.
#
# Its name, path and boundary make it a stage role, so the CI role can
# already read it and change its inline policies; the managed policy below
# names what a hosting apply does with it, and denies whatever would
# delete, retrust or relabel it. IAM keys no condition on an inline
# policy's name, so the iw-lab-* names are the hosting root's and the
# reaper's rule rather than this grant's.
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  server_role_name = "${var.name_prefix}server"
}

data "aws_iam_policy_document" "server_trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["ecs-tasks.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account]
    }
    condition {
      test     = "ArnLike"
      variable = "aws:SourceArn"
      values   = ["arn:${local.partition}:ecs:${var.region}:${local.account}:*"]
    }
  }
}

resource "aws_iam_role" "server" {
  name                 = local.server_role_name
  path                 = var.iam_path
  permissions_boundary = aws_iam_policy.boundary.arn
  description          = "The infraweave server of every aws hosting deployment; each run's grants are its own inline policy."
  assume_role_policy   = data.aws_iam_policy_document.server_trust.json
}

data "aws_iam_policy_document" "server" {
  statement {
    sid       = "PassServerRole"
    actions   = ["iam:PassRole"]
    resources = [aws_iam_role.server.arn]
    condition {
      test     = "StringEquals"
      variable = "iam:PassedToService"
      values   = ["ecs-tasks.amazonaws.com"]
    }
  }

  statement {
    sid = "ManageRunPolicies"
    actions = [
      "iam:GetRole",
      "iam:PutRolePolicy",
      "iam:DeleteRolePolicy",
      "iam:GetRolePolicy",
      "iam:ListRolePolicies",
    ]
    resources = [aws_iam_role.server.arn]
  }

  # A tag would let the reaper's owner-tagged grant delete the role, and a
  # changed trust or boundary would hand it to another principal.
  statement {
    sid    = "KeepServerRole"
    effect = "Deny"
    actions = [
      "iam:DeleteRole",
      "iam:UpdateAssumeRolePolicy",
      "iam:UpdateRole",
      "iam:UpdateRoleDescription",
      "iam:TagRole",
      "iam:UntagRole",
      "iam:AttachRolePolicy",
      "iam:DetachRolePolicy",
      "iam:PutRolePermissionsBoundary",
      "iam:DeleteRolePermissionsBoundary",
    ]
    resources = [aws_iam_role.server.arn]
  }
}

resource "aws_iam_policy" "server" {
  name        = "${local.self}-server"
  description = "What the managed cloud worker CI role does with the server role when it applies platform/aws."
  policy      = data.aws_iam_policy_document.server.json
}

resource "aws_iam_role_policy_attachment" "server" {
  role       = aws_iam_role.ci.name
  policy_arn = aws_iam_policy.server.arn
}

# On a server hosted on aws, cloud.gcp.identity aws exchanges the role's
# web identity token at Google's Security Token Service, whose provider
# expects the audience https://iam.googleapis.com/ and its own name.
locals {
  gcp_server_audience = var.gcp_server_provider == null ? null : "https://iam.googleapis.com/${var.gcp_server_provider}"
}

data "aws_iam_policy_document" "server_gcp_web_identity" {
  count = var.gcp_server_provider == null ? 0 : 1

  statement {
    actions   = ["sts:GetWebIdentityToken"]
    resources = ["*"]

    condition {
      test     = "ForAllValues:StringEquals"
      variable = "sts:IdentityTokenAudience"
      values   = [local.gcp_server_audience]
    }
  }
}

resource "aws_iam_role_policy" "server_gcp_web_identity" {
  count  = var.gcp_server_provider == null ? 0 : 1
  name   = "gcp-web-identity"
  role   = aws_iam_role.server.name
  policy = data.aws_iam_policy_document.server_gcp_web_identity[0].json
}
