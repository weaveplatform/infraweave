# The launchers' cloud identity on EKS: one IAM role, which EKS Pod
# Identity gives the controller's service account and the launchers run
# as. The Pod Identity session is the role's own, so the web identity
# tokens the account's outbound identity federation issues to it name the
# role's ARN as sub, which every pool declares as its AWS_IAM_ROLE
# identity.
#
# The role may assume the worker integrations' roles, and ask AWS for a
# web identity token only for Entra ID and the Google providers named. It
# holds nothing else: no secret, storage, database, key or IAM
# administration grant. Run Pods get no identity.
#
# The policies are written with jsonencode rather than
# aws_iam_policy_document, so terraform test reads them as planned rather
# than as a mock provider's invented JSON.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

data "aws_caller_identity" "current" {}

# Turning outbound identity federation on is an account-wide setting the
# account's administrator makes once; reading its issuer fails until then.
data "aws_iam_outbound_web_identity_federation" "account" {}

locals {
  # The chart names it <release>-worker-controller, cut to 63 characters.
  controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")

  token_audiences = concat(["api://AzureADTokenExchange"], var.google_provider_audiences)

  # EKS Pod Identity assumes the role for a Pod of this cluster alone.
  trust = {
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Action    = ["sts:AssumeRole", "sts:TagSession"]
      Principal = { Service = "pods.eks.amazonaws.com" }
      Condition = {
        StringEquals = { "aws:SourceAccount" = data.aws_caller_identity.current.account_id }
        ArnEquals    = { "aws:SourceArn" = var.cluster_stage.id }
      }
    }]
  }

  policy = {
    Version = "2012-10-17"
    Statement = [
      {
        Sid      = "AssumeWorkerIntegrationRoles"
        Effect   = "Allow"
        Action   = ["sts:AssumeRole", "sts:TagSession"]
        Resource = var.worker_integration_role_arns
      },
      {
        # ForAllValues holds for a request without the key, so the
        # request must also name an audience.
        Sid      = "GetWebIdentityTokensForNamedAudiences"
        Effect   = "Allow"
        Action   = "sts:GetWebIdentityToken"
        Resource = "*"
        Condition = {
          "ForAllValues:StringEquals" = { "sts:IdentityTokenAudience" = local.token_audiences }
          Null                        = { "sts:IdentityTokenAudience" = "false" }
        }
      },
    ]
  }

  launcher_identity = {
    aws = { identity = "default" }
    pool_identity = {
      provider = "AWS_IAM_ROLE"
      issuer   = data.aws_iam_outbound_web_identity_federation.account.issuer_identifier
      # Through the association, so the release, whose Pods the Pod
      # Identity webhook configures only if the association exists when
      # they are created, waits for it.
      subject = aws_eks_pod_identity_association.controller.role_arn
    }
  }
}

resource "aws_iam_role" "launcher" {
  name                 = var.launcher_role.name
  path                 = var.launcher_role.path
  permissions_boundary = var.launcher_role.permissions_boundary
  description          = "The infraweave worker launchers of ${var.cluster_stage.name}, through EKS Pod Identity."
  assume_role_policy   = jsonencode(local.trust)
  max_session_duration = 3600
}

resource "aws_iam_role_policy" "launcher" {
  name   = "infraweave-worker-launcher"
  role   = aws_iam_role.launcher.name
  policy = jsonencode(local.policy)
}

resource "aws_eks_pod_identity_association" "controller" {
  cluster_name    = var.cluster_stage.name
  namespace       = var.namespace.name
  service_account = local.controller_service_account
  role_arn        = aws_iam_role.launcher.arn
}
