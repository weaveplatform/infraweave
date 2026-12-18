# The AWS roles of infraweave processes hosted on Azure or Google Cloud: a
# server or a launcher whose only identity is a managed identity, an AKS
# workload identity or a Google service account assumes its role with
# that identity's token, so it holds no AWS key. Each role trusts exactly
# one subject and audience, and may only assume and tag sessions of the
# AWS integrations' roles from its session. That is role chaining, which
# AWS caps at one hour, so an integration's durationSeconds above 3600
# fails from these roles.
#
# An Azure identity's token comes through an IAM OIDC provider of its
# tenant's v2.0 issuer, which lists the Entra applications the tokens are
# issued for; the provider never pins the v1 https://sts.windows.net/
# form. A Google service account's token comes through Google's built-in
# provider, accounts.google.com, which needs no OIDC provider: its aud is
# the token's azp, the account's unique ID, and its oaud the token's aud,
# sts.amazonaws.com.
#
# The policies are written with jsonencode rather than
# aws_iam_policy_document, so terraform test reads them as planned rather
# than as a mock provider's invented JSON.
# ref: decision 0020 § "Hosting on Google Cloud"
# ref: decision 0020 § "Hosting across AWS and Azure"
# ref: decision 0020 § "Installation identities"

locals {
  scope = var.role_scope == null ? { path = "/", name_prefix = "", permissions_boundary = null } : var.role_scope

  azure = { for name, id in var.identities : name => id if id.provider == "azure" }
  # One OIDC provider per tenant, listing every audience its identities'
  # tokens carry.
  azure_issuers = {
    for issuer in distinct([for id in values(local.azure) : id.issuer]) : issuer => sort(distinct([
      for id in values(local.azure) : id.audience if id.issuer == issuer
    ]))
  }

  trust = {
    for name, id in var.identities : name => {
      Version = "2012-10-17"
      Statement = [{
        Effect = "Allow"
        Action = "sts:AssumeRoleWithWebIdentity"
        Principal = {
          Federated = id.provider == "gcp" ? "accounts.google.com" : aws_iam_openid_connect_provider.azure[id.issuer].arn
        }
        Condition = {
          StringEquals = id.provider == "gcp" ? {
            "accounts.google.com:sub"  = id.subject
            "accounts.google.com:aud"  = id.audience
            "accounts.google.com:oaud" = "sts.amazonaws.com"
            } : {
            "${trimprefix(id.issuer, "https://")}:sub" = id.subject
            "${trimprefix(id.issuer, "https://")}:aud" = id.audience
          }
        }
      }]
    }
  }

  integration = {
    Version = "2012-10-17"
    Statement = [{
      Sid      = "AssumeIntegrationRoles"
      Effect   = "Allow"
      Action   = ["sts:AssumeRole", "sts:TagSession"]
      Resource = var.integration_role_arns
    }]
  }
}

resource "aws_iam_openid_connect_provider" "azure" {
  for_each       = local.azure_issuers
  url            = each.key
  client_id_list = each.value
}

resource "aws_iam_role" "this" {
  for_each             = var.identities
  name                 = "${var.name_prefix}${each.key}"
  path                 = local.scope.path
  permissions_boundary = local.scope.permissions_boundary
  description          = "The AWS identity of the infraweave process hosted on ${each.value.provider == "gcp" ? "Google Cloud" : "Azure"} as ${each.value.subject}."
  assume_role_policy   = jsonencode(local.trust[each.key])
  max_session_duration = 3600

  lifecycle {
    precondition {
      condition     = startswith("${var.name_prefix}${each.key}", local.scope.name_prefix)
      error_message = "Each role's name, name_prefix followed by the identity's name, must start with role_scope.name_prefix."
    }
  }
}

resource "aws_iam_role_policy" "integration" {
  for_each = var.identities
  name     = "infraweave-integrations"
  role     = aws_iam_role.this[each.key].name
  policy   = jsonencode(local.integration)
}
