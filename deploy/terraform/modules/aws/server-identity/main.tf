# The infraweave server's AWS identity: one IAM role per process mode,
# which the compute of service_principal assumes, or the roles the
# operator gives it. Either way each role gets the integration grants as
# its one inline policy: it may assume and tag sessions of the AWS
# integrations' roles, which name it in their trust with the
# integration's external ID, and, with outbound_web_identity, ask STS for
# web identity tokens, the client assertion it signs in to Entra ID and
# Google Cloud with, for every audience or only those of
# web_identity_token_audiences. The storage, database and key grants are the hosting
# module's, which attaches them to the roles this module outputs.
#
# The role's ARN is the subject of its web identity tokens, so the
# operator application's federated credential and a Google Cloud
# workload identity provider name it exactly.
#
# The policies are written with jsonencode rather than
# aws_iam_policy_document, so terraform test reads them as planned rather
# than as a mock provider's invented JSON.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

data "aws_caller_identity" "current" {}

# The account's outbound identity federation, enabled once per account
# outside this module, names the issuer of the roles' web identity tokens.
data "aws_iam_outbound_web_identity_federation" "account" {
  count = var.outbound_web_identity ? 1 : 0
}

locals {
  create = var.roles == null
  scope  = var.role_scope == null ? { path = "/", name_prefix = "", permissions_boundary = null } : var.role_scope
  # EKS Pod Identity tags each session with the Pod's attributes, so its
  # trust needs sts:TagSession; any other service is held to this
  # account's resources.
  pod_identity = var.service_principal == "pods.eks.amazonaws.com"
  role_arns    = local.create ? { for mode, role in aws_iam_role.this : mode => role.arn } : var.roles
  # A taken role's name is its ARN's last path segment.
  role_names = local.create ? { for mode, role in aws_iam_role.this : mode => role.name } : {
    for mode, arn in var.roles : mode => element(split("/", arn), length(split("/", arn)) - 1)
  }
  issuer = var.outbound_web_identity ? data.aws_iam_outbound_web_identity_federation.account[0].issuer_identifier : ""

  trust = {
    Version = "2012-10-17"
    Statement = [merge(
      {
        Effect    = "Allow"
        Principal = { Service = var.service_principal }
        Action    = local.pod_identity ? ["sts:AssumeRole", "sts:TagSession"] : ["sts:AssumeRole"]
      },
      local.pod_identity ? {} : {
        Condition = { StringEquals = { "aws:SourceAccount" = data.aws_caller_identity.current.account_id } }
      },
    )]
  }

  integration = {
    Version = "2012-10-17"
    Statement = concat(
      [{
        Sid      = "AssumeIntegrationRoles"
        Effect   = "Allow"
        Action   = ["sts:AssumeRole", "sts:TagSession"]
        Resource = var.integration_role_arns
      }],
      var.outbound_web_identity ? [merge(
        {
          Sid      = "GetWebIdentityToken"
          Effect   = "Allow"
          Action   = ["sts:GetWebIdentityToken"]
          Resource = "*"
        },
        # ForAllValues holds for a request without the key, so the
        # request must also name an audience.
        var.web_identity_token_audiences == null ? {} : {
          Condition = {
            "ForAllValues:StringEquals" = { "sts:IdentityTokenAudience" = var.web_identity_token_audiences }
            Null                        = { "sts:IdentityTokenAudience" = "false" }
          }
        },
      )] : [],
    )
  }
}

resource "aws_iam_role" "this" {
  for_each             = toset(local.create ? var.process_modes : [])
  name                 = "${var.name_prefix}${each.key}"
  path                 = local.scope.path
  permissions_boundary = local.scope.permissions_boundary
  description          = "The infraweave server's ${each.key} process mode."
  assume_role_policy   = jsonencode(local.trust)

  lifecycle {
    precondition {
      condition     = startswith("${var.name_prefix}${each.key}", local.scope.name_prefix)
      error_message = "Each role's name, name_prefix followed by the process mode, must start with role_scope.name_prefix."
    }
  }
}

resource "aws_iam_role_policy" "integration" {
  for_each = toset(var.process_modes)
  name     = "infraweave-integrations"
  role     = local.role_names[each.key]
  policy   = jsonencode(local.integration)
}
