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
# issued for: the module's own, or one the account already holds for
# another installation identity of the tenant. No provider pins the v1
# https://sts.windows.net/ form. A Google service account's token comes through Google's built-in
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
  # tokens carry. Each is keyed by the first, in lexical order, of its
  # tenant's identity names: a static key, so neither the state address
  # nor a moved block into it holds a tenant ID. An identity whose name
  # sorts before its tenant's others therefore moves the tenant's
  # provider to its own key.
  azure_issuers = {
    for issuer in distinct([for id in values(local.azure) : id.issuer]) : issuer => {
      key = sort([for name, id in local.azure : name if id.issuer == issuer])[0]
      audiences = sort(distinct([
        for id in values(local.azure) : id.audience if id.issuer == issuer
      ]))
    }
  }
  # A tenant whose provider already exists in the account, as another
  # installation identity's, gets no second one: the account holds one
  # provider per issuer URL.
  created_providers = {
    for issuer, p in local.azure_issuers : p.key => { url = issuer, audiences = p.audiences }
    if !contains(keys(var.existing_oidc_provider_arns), issuer)
  }
  existing_providers = {
    for issuer, p in local.azure_issuers : p.key => { arn = var.existing_oidc_provider_arns[issuer], audiences = p.audiences }
    if contains(keys(var.existing_oidc_provider_arns), issuer)
  }
  provider_arns = {
    for issuer, p in local.azure_issuers : issuer => (
      contains(keys(var.existing_oidc_provider_arns), issuer)
      ? data.aws_iam_openid_connect_provider.existing[p.key].arn
      : aws_iam_openid_connect_provider.azure[p.key].arn
    )
  }

  trust = {
    for name, id in var.identities : name => {
      Version = "2012-10-17"
      Statement = [{
        Effect = "Allow"
        Action = "sts:AssumeRoleWithWebIdentity"
        Principal = {
          Federated = id.provider == "gcp" ? "accounts.google.com" : local.provider_arns[id.issuer]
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
  for_each       = local.created_providers
  url            = each.value.url
  client_id_list = each.value.audiences
}

# The module leaves an existing provider's client IDs to its owner, so it
# refuses one that does not already admit every audience of its tenant's
# identities here: their tokens would be refused at sign-in, not at plan.
data "aws_iam_openid_connect_provider" "existing" {
  for_each = local.existing_providers
  arn      = each.value.arn

  lifecycle {
    postcondition {
      condition     = length(setsubtract(each.value.audiences, self.client_id_list)) == 0
      error_message = "An existing OIDC provider must already list every audience of its tenant's identities among its client IDs."
    }
  }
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
