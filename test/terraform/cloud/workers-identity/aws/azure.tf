# The AWS roles of infraweave processes hosted on Azure: a server or a
# launcher whose only identity is a managed identity, or an AKS workload
# identity, assumes its role with the identity's token for an Entra
# application, through an IAM OIDC provider of the tenant's v2.0 issuer
# that lists the application's client ID, so neither holds an AWS key.
# Each role trusts one identity by its object ID and may only assume the
# roles of azure_assumable_roles from its session, chained, so for an
# hour at most.
#
# The provider pins the v2.0 issuer, the form a token carries when the
# application asks for v2.0 access tokens; that form is what the
# real-cloud proof confirms.
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  azure_issuer     = var.azure_tenant_id == null ? null : "https://login.microsoftonline.com/${var.azure_tenant_id}/v2.0"
  azure_issuer_key = var.azure_tenant_id == null ? null : "login.microsoftonline.com/${var.azure_tenant_id}/v2.0"
  azure_assumable  = coalescelist(var.azure_assumable_roles, ["${local.iam}:role/iwlab-*"])
  azure_identities = var.azure_tenant_id == null ? {} : var.azure_managed_identities
}

resource "aws_iam_openid_connect_provider" "azure" {
  count          = var.azure_tenant_id == null || length(var.azure_managed_identities) == 0 ? 0 : 1
  url            = local.azure_issuer
  client_id_list = [var.azure_application_client_id]
}

data "aws_iam_policy_document" "azure_trust" {
  for_each = local.azure_identities

  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]

    principals {
      type        = "Federated"
      identifiers = [aws_iam_openid_connect_provider.azure[0].arn]
    }

    condition {
      test     = "StringEquals"
      variable = "${local.azure_issuer_key}:sub"
      values   = [each.value]
    }

    condition {
      test     = "StringEquals"
      variable = "${local.azure_issuer_key}:aud"
      values   = [var.azure_application_client_id]
    }
  }
}

resource "aws_iam_role" "azure" {
  for_each             = local.azure_identities
  name                 = "infraweave-azure-${each.key}"
  path                 = "/infraweave-azure/"
  description          = "The AWS identity of the infraweave ${each.key} hosted on Azure as the managed identity ${each.value}."
  assume_role_policy   = data.aws_iam_policy_document.azure_trust[each.key].json
  max_session_duration = 3600
}

data "aws_iam_policy_document" "azure_assume" {
  statement {
    actions   = ["sts:AssumeRole", "sts:TagSession"]
    resources = local.azure_assumable
  }
}

resource "aws_iam_role_policy" "azure" {
  for_each = local.azure_identities
  name     = "assume-integration-roles"
  role     = aws_iam_role.azure[each.key].id
  policy   = data.aws_iam_policy_document.azure_assume.json
}

# The roles of infraweave processes hosted on AWS sign in to Entra ID
# with web identity tokens of their own, which the account's outbound
# identity federation issues, so they hold no Entra client secret: the
# server and launcher roles always, and the roles entra_web_identity_roles
# adds. Each may ask only for tokens whose audience is Entra's token
# exchange.
resource "aws_iam_outbound_web_identity_federation" "this" {}

# The federation is a single per-account setting, whatever address a
# state holds it at.
moved {
  from = aws_iam_outbound_web_identity_federation.this[0]
  to   = aws_iam_outbound_web_identity_federation.this
}

locals {
  web_identity_roles = distinct(concat([aws_iam_role.server.name, aws_iam_role.launcher.name], var.entra_web_identity_roles))
}

data "aws_iam_policy_document" "web_identity" {
  statement {
    actions   = ["sts:GetWebIdentityToken"]
    resources = ["*"]

    condition {
      test     = "ForAllValues:StringEquals"
      variable = "sts:IdentityTokenAudience"
      values   = ["api://AzureADTokenExchange"]
    }
  }
}

resource "aws_iam_role_policy" "web_identity" {
  for_each = toset(local.web_identity_roles)
  name     = "entra-web-identity"
  role     = each.value
  policy   = data.aws_iam_policy_document.web_identity.json
}
