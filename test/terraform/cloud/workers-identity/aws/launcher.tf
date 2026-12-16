# The launchers' identity on every EKS worker pool: one role that
# outlives every run, so a relying party's trust names one ARN, the
# subject of the web identity tokens the account's outbound identity
# federation issues to an EKS Pod Identity session, which is the role's
# own. Each worker deployment binds its controller's service account to
# it with a Pod Identity association, which goes with the cluster.
#
# It sits outside iam_path, so it is no stage role: the stage boundary
# admits no sts:AssumeRole, which a launcher needs for the integrations'
# roles, and the CI role, which may create, change and delete stage
# roles, may only read and pass this one.
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  launcher_role_name = "${var.name_prefix}launcher"
  launcher_assumable = coalescelist(var.launcher_assumable_roles, ["${local.iam}:role/iwlab-*"])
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
  description          = "The launchers of every EKS worker pool, through each deployment's Pod Identity association."
  assume_role_policy   = data.aws_iam_policy_document.launcher_trust.json
  max_session_duration = 3600
}

data "aws_iam_policy_document" "launcher_assume" {
  statement {
    actions   = ["sts:AssumeRole", "sts:TagSession"]
    resources = local.launcher_assumable
  }
}

resource "aws_iam_role_policy" "launcher" {
  name   = "assume-integration-roles"
  role   = aws_iam_role.launcher.id
  policy = data.aws_iam_policy_document.launcher_assume.json
}

# A launcher reaches a Google Cloud integration with a web identity token
# for the integration's workload identity pool provider, whose audience
# Google fixes as https://iam.googleapis.com/ and the provider's name;
# azure.tf grants its token for Entra ID.
data "aws_iam_policy_document" "launcher_gcp_web_identity" {
  statement {
    actions   = ["sts:GetWebIdentityToken"]
    resources = ["*"]

    condition {
      test     = "ForAllValues:StringLike"
      variable = "sts:IdentityTokenAudience"
      values   = ["https://iam.googleapis.com/projects/*/locations/global/workloadIdentityPools/*/providers/*"]
    }

    # ForAllValues holds for a request without the key, so the request
    # must name an audience.
    condition {
      test     = "Null"
      variable = "sts:IdentityTokenAudience"
      values   = ["false"]
    }
  }
}

resource "aws_iam_role_policy" "launcher_gcp_web_identity" {
  name   = "gcp-web-identity"
  role   = aws_iam_role.launcher.name
  policy = data.aws_iam_policy_document.launcher_gcp_web_identity.json
}

# A worker deployment's Pod Identity association passes the role to EKS
# Pod Identity.
data "aws_iam_policy_document" "launcher" {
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
  policy      = data.aws_iam_policy_document.launcher.json
}

resource "aws_iam_role_policy_attachment" "launcher" {
  role       = aws_iam_role.ci.name
  policy_arn = aws_iam_policy.launcher.arn
}
