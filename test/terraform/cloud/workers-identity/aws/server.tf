# The infraweave server's identity on every aws hosting deployment: one
# role from the product's aws/server-identity module that outlives every
# run, so the Entra federated credential and the Google Cloud provider
# that trust it each name one ARN, and Entra matches a credential's
# subject exactly. ECS tasks of the account assume it. Its one module
# policy lets it assume the credential federation roles and ask STS for
# web identity tokens for Entra's token exchange and, with
# gcp_server_provider, that Google provider alone. Each run attaches its
# own grants to it as one inline policy named for its owner,
# iw-lab-<hex>, which the run's teardown removes, so two runs on the
# hosting environment never remove each other's grants.
#
# Its name, path and boundary make it a stage role, so the CI role can
# already read it and change its inline policies; the managed policy below
# names what a hosting apply does with it, and denies whatever would
# delete, retrust or relabel it. IAM keys no condition on an inline
# policy's name, so the iw-lab-* names are the hosting root's and the
# reaper's rule rather than this grant's.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

# On a server hosted on aws, cloud.gcp.identity aws exchanges the role's
# web identity token at Google's Security Token Service, whose provider
# expects the audience https://iam.googleapis.com/ and its own name.
locals {
  gcp_server_audience = var.gcp_server_provider == null ? null : "https://iam.googleapis.com/${var.gcp_server_provider}"
  server_role_arn     = module.server_identity.identities.server.role_arn
  server_role_name    = module.server_identity.identities.server.role_name
}

module "server_identity" {
  source = "../../../../../deploy/terraform/modules/aws/server-identity"

  name_prefix       = var.name_prefix
  process_modes     = ["server"]
  service_principal = "ecs-tasks.amazonaws.com"
  role_scope = {
    path                 = var.iam_path
    name_prefix          = var.name_prefix
    permissions_boundary = aws_iam_policy.boundary.arn
  }
  integration_role_arns        = [local.federation_roles]
  outbound_web_identity        = true
  web_identity_token_audiences = compact(["api://AzureADTokenExchange", local.gcp_server_audience])

  # The module reads the account's outbound identity federation, which
  # azure.tf enables.
  depends_on = [aws_iam_outbound_web_identity_federation.this]
}

moved {
  from = aws_iam_role.server
  to   = module.server_identity.aws_iam_role.this["server"]
}

data "aws_iam_policy_document" "server" {
  statement {
    sid       = "PassServerRole"
    actions   = ["iam:PassRole"]
    resources = [local.server_role_arn]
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
    resources = [local.server_role_arn]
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
    resources = [local.server_role_arn]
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

