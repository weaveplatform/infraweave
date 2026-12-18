# The launchers' identity on every EKS worker pool: one role that
# outlives every run, built as the product's aws worker pool launcher
# identity example builds a customer's, so a relying party's trust names
# one ARN, the subject of the web identity tokens the account's outbound
# identity federation issues to an EKS Pod Identity session, which is the
# role's own. Each worker deployment binds its controller's service
# account to it with a Pod Identity association, which goes with the
# cluster.
#
# An identity whose policy CI writes carries the stage boundary; one
# whose policy only a maintainer root writes gets no IAM write from CI.
# This role's policy is this root's alone, so it sits outside iam_path
# with no boundary, and the CI role may only read it and pass it to EKS
# Pod Identity: it can neither change what the role may do nor who may
# assume it.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  launcher_role_name = "${var.name_prefix}launcher"
  launcher_assumable = coalescelist(var.launcher_assumable_roles, [local.federation_roles])

  # A Google Cloud integration's worker-aws provider of
  # credential-federation/gcp, in the federation project's iwfed-<owner>
  # pools, expects the audience https://iam.googleapis.com/ and its own
  # name.
  launcher_gcp_audience = var.federation_project_number == null ? null : "https://iam.googleapis.com/projects/${var.federation_project_number}/locations/global/workloadIdentityPools/iwfed-*/providers/worker-aws"
}

# EKS Pod Identity assumes the role for a Pod of the account's stage
# clusters and of existing_cluster_names, and tags the session with the
# Pod's cluster, namespace and service account.
data "aws_iam_policy_document" "launcher_trust" {
  statement {
    actions = ["sts:AssumeRole", "sts:TagSession"]
    principals {
      type        = "Service"
      identifiers = ["pods.eks.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account]
    }
    condition {
      test     = "ArnLike"
      variable = "aws:SourceArn"
      values = concat(
        ["${local.eks}:cluster/${var.name_prefix}*"],
        [for name in var.existing_cluster_names : "${local.eks}:cluster/${name}"],
      )
    }
  }
}

resource "aws_iam_role" "launcher" {
  name                 = local.launcher_role_name
  path                 = "/infraweave-launcher/"
  description          = "The infraweave worker launchers of every EKS worker pool, through each deployment's Pod Identity association."
  assume_role_policy   = data.aws_iam_policy_document.launcher_trust.json
  max_session_duration = 3600
}

# The role may assume the worker integrations' roles, and ask AWS for a
# web identity token only for Entra ID and, with
# federation_project_number, the worker-aws providers of the federation
# project. It holds nothing else.
data "aws_iam_policy_document" "launcher" {
  statement {
    sid       = "AssumeWorkerIntegrationRoles"
    actions   = ["sts:AssumeRole", "sts:TagSession"]
    resources = local.launcher_assumable
  }

  statement {
    sid       = "GetWebIdentityTokensForNamedAudiences"
    actions   = ["sts:GetWebIdentityToken"]
    resources = ["*"]

    condition {
      test     = "ForAllValues:StringLike"
      variable = "sts:IdentityTokenAudience"
      values   = compact(["api://AzureADTokenExchange", local.launcher_gcp_audience])
    }

    # ForAllValues holds for a request without the key, so the request
    # must also name an audience.
    condition {
      test     = "Null"
      variable = "sts:IdentityTokenAudience"
      values   = ["false"]
    }
  }
}

resource "aws_iam_role_policy" "launcher" {
  name   = "infraweave-worker-launcher"
  role   = aws_iam_role.launcher.name
  policy = data.aws_iam_policy_document.launcher.json
}

# A worker deployment's Pod Identity association passes the role to EKS
# Pod Identity; that, and reading it, is all the CI role may do with it.
data "aws_iam_policy_document" "launcher_ci" {
  statement {
    sid       = "PassLauncherRole"
    actions   = ["iam:PassRole"]
    resources = [aws_iam_role.launcher.arn]
    condition {
      test     = "StringEquals"
      variable = "iam:PassedToService"
      values   = ["pods.eks.amazonaws.com"]
    }
  }

  statement {
    sid       = "ReadLauncherRole"
    actions   = ["iam:GetRole"]
    resources = [aws_iam_role.launcher.arn]
  }
}

resource "aws_iam_policy" "launcher" {
  name        = "${local.self}-launcher"
  description = "What the managed cloud worker CI role does with the launcher role when it applies workers/aws/deployment."
  policy      = data.aws_iam_policy_document.launcher_ci.json
}

resource "aws_iam_role_policy_attachment" "launcher" {
  role       = aws_iam_role.ci.name
  policy_arn = aws_iam_policy.launcher.arn
}
