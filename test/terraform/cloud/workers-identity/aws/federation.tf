# What applying and destroying credential-federation/aws takes: the IAM
# OIDC provider of the deployment's issuer, the roles <owner>-fed-<key>
# under iam_path, which must carry the permissions boundary, and the String
# parameters /<owner>/federation/<key>. An owner is iw-lab-<hex>, so every
# grant here matches iw-lab-* and no one-time root's resource.
#
# A provider's ARN is its issuer's host, which no name pattern here can
# know, so the owner tag scopes it: it is created only carrying the tag,
# and read, changed and deleted only while it carries it.
#
# A managed policy, not inline: the inline policies already fill most of a
# role's 10,240 characters.

locals {
  federation_roles      = "${local.iam}:role${var.iam_path}iw-lab-*-fed-*"
  federation_parameters = "arn:${local.partition}:ssm:${var.region}:${local.account}:parameter/iw-lab-*/federation/*"
  federation_providers  = "${local.iam}:oidc-provider/*"
}

data "aws_iam_policy_document" "federation" {
  statement {
    sid       = "CreateOwnedFederationProviders"
    actions   = ["iam:CreateOpenIDConnectProvider", "iam:TagOpenIDConnectProvider"]
    resources = [local.federation_providers]
    condition {
      test     = "Null"
      variable = "aws:RequestTag/${local.owner_tag}"
      values   = ["false"]
    }
  }

  statement {
    sid = "ManageOwnedFederationProviders"
    actions = [
      "iam:GetOpenIDConnectProvider",
      "iam:ListOpenIDConnectProviderTags",
      "iam:TagOpenIDConnectProvider",
      "iam:UntagOpenIDConnectProvider",
      "iam:AddClientIDToOpenIDConnectProvider",
      "iam:RemoveClientIDFromOpenIDConnectProvider",
      "iam:UpdateOpenIDConnectProviderThumbprint",
      "iam:DeleteOpenIDConnectProvider",
    ]
    resources = [local.federation_providers]
    condition {
      test     = "Null"
      variable = "aws:ResourceTag/${local.owner_tag}"
      values   = ["false"]
    }
  }

  # As ManageBoundedStageRoles: a role is created, and its policy put, only
  # with the boundary.
  statement {
    sid = "ManageBoundedFederationRoles"
    actions = [
      "iam:CreateRole",
      "iam:PutRolePermissionsBoundary",
      "iam:PutRolePolicy",
      "iam:DeleteRolePolicy",
    ]
    resources = [local.federation_roles]
    condition {
      test     = "StringEquals"
      variable = "iam:PermissionsBoundary"
      values   = [aws_iam_policy.boundary.arn]
    }
  }

  statement {
    sid = "MaintainFederationRoles"
    actions = [
      "iam:GetRole",
      "iam:GetRolePolicy",
      "iam:ListRolePolicies",
      "iam:ListAttachedRolePolicies",
      "iam:ListInstanceProfilesForRole",
      "iam:ListRoleTags",
      "iam:DeleteRole",
      "iam:TagRole",
      "iam:UntagRole",
      "iam:UpdateRole",
      "iam:UpdateRoleDescription",
      "iam:UpdateAssumeRolePolicy",
    ]
    resources = [local.federation_roles]
  }

  statement {
    sid = "ManageFederationParameters"
    actions = [
      "ssm:PutParameter",
      "ssm:GetParameter",
      "ssm:GetParameters",
      "ssm:DeleteParameter",
      "ssm:AddTagsToResource",
      "ssm:RemoveTagsFromResource",
      "ssm:ListTagsForResource",
    ]
    resources = [local.federation_parameters]
  }

  # A run looks up its own sign-ins, which CloudTrail authorizes against no
  # resource. Launchers outside AWS sign in through us-east-1.
  statement {
    sid       = "ReadSignIns"
    actions   = ["cloudtrail:LookupEvents"]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = distinct(concat(local.region.values, ["us-east-1"]))
    }
  }

  # SSM authorizes the listing Terraform reads a parameter's metadata with
  # against no resource.
  statement {
    sid       = "DescribeParameters"
    actions   = ["ssm:DescribeParameters"]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
  }
}

resource "aws_iam_policy" "federation" {
  name        = "${local.self}-federation"
  description = "What the managed cloud worker CI role needs to apply and destroy credential-federation/aws."
  policy      = data.aws_iam_policy_document.federation.json
}

resource "aws_iam_role_policy_attachment" "federation" {
  role       = aws_iam_role.ci.name
  policy_arn = aws_iam_policy.federation.arn
}
