# The AWS identity of the reaper: one role that only a job of the
# repository running from main, and waiting on no environment, can
# assume, through GitHub's OIDC token. The token's subject names the
# repository and the ref, not the workflow file, so the trust admits any
# workflow on main. The reaper runs unattended, so the role can read the
# account's inventory and delete, and nothing else: every delete needs
# the owner tag on the
# resource, except the few actions AWS authorizes without one, each scoped
# by region, name or zone instead. Run state is reached only through the
# run-state role, which the role assumes; it holds no grant on the state
# bucket itself. No access key is created.

data "aws_caller_identity" "current" {}

data "aws_partition" "current" {}

# The account's one IAM OIDC provider for GitHub's issuer, which
# workers-identity/aws owns; an account refuses a second one.
data "aws_iam_openid_connect_provider" "github" {
  count = var.github_oidc_provider_arn == null ? 1 : 0
  url   = "https://token.actions.githubusercontent.com"
}

locals {
  oidc_provider_arn = coalesce(var.github_oidc_provider_arn, one(data.aws_iam_openid_connect_provider.github[*].arn))

  account   = data.aws_caller_identity.current.account_id
  partition = data.aws_partition.current.partition
  arn       = "arn:${local.partition}"

  # The prefix the hosting root names its bucket with, as workers-identity/aws's
  # platform grant does. The state bucket never carries it.
  platform_buckets = "${local.arn}:s3:::iwlab-*"

  region = {
    test     = "StringEquals"
    variable = "aws:RequestedRegion"
    values   = [var.region]
  }
}

data "aws_iam_policy_document" "trust" {
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = [local.oidc_provider_arn]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = [var.subject]
    }
  }
}

# No path: the run-state role's trust names role/infraweave-lab-reaper
# exactly. 7200 seconds covers a sweep of every kind a run creates,
# clusters and databases the slowest to go.
resource "aws_iam_role" "reaper" {
  name                 = "infraweave-lab-reaper"
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  max_session_duration = 7200
}

# Reads change nothing, so they carry no condition: the reaper must see
# what an untagged leftover is to report it.
data "aws_iam_policy_document" "inventory" {
  statement {
    sid = "ReadInventory"
    actions = [
      "tag:GetResources",
      "ec2:Describe*",
      "eks:DescribeCluster",
      "eks:ListClusters",
      "eks:ListNodegroups",
      "eks:ListPodIdentityAssociations",
      "eks:ListAccessEntries",
      "ecs:Describe*",
      "ecs:List*",
      "rds:Describe*",
      "rds:ListTagsForResource",
      "elasticloadbalancing:Describe*",
      "kms:DescribeKey",
      "kms:ListResourceTags",
      "logs:DescribeLogGroups",
      "logs:ListTagsForResource",
      "secretsmanager:DescribeSecret",
      "secretsmanager:ListSecrets",
      "acm:DescribeCertificate",
      "acm:ListCertificates",
      "acm:ListTagsForCertificate",
      "iam:GetRole",
      "iam:ListRoles",
      "iam:ListRoleTags",
      "iam:ListAttachedRolePolicies",
      "iam:ListRolePolicies",
      "iam:GetRolePolicy",
      "iam:ListOpenIDConnectProviders",
      "iam:GetOpenIDConnectProvider",
      "iam:ListOpenIDConnectProviderTags",
      "ssm:DescribeParameters",
      "ssm:ListTagsForResource",
      "s3:ListAllMyBuckets",
      "s3:GetBucketTagging",
      "s3:GetBucketLocation",
      "sts:GetCallerIdentity",
    ]
    resources = ["*"]
  }
}

data "aws_iam_policy_document" "delete" {
  # The three Modify and Update actions exist only to make a delete
  # possible: scaling a service to zero, clearing an instance's deletion
  # protection and a load balancer's.
  statement {
    sid = "DeleteOwned"
    actions = [
      "eks:DeleteCluster",
      "eks:DeleteNodegroup",
      "eks:DeletePodIdentityAssociation",
      "eks:DeleteAccessEntry",
      "ecs:UpdateService",
      "ecs:DeleteService",
      "ecs:StopTask",
      "ecs:DeleteCluster",
      "rds:DeleteDBInstance",
      "rds:DeleteDBSubnetGroup",
      "rds:DeleteDBParameterGroup",
      "rds:ModifyDBInstance",
      "elasticloadbalancing:DeleteLoadBalancer",
      "elasticloadbalancing:DeleteListener",
      "elasticloadbalancing:DeleteRule",
      "elasticloadbalancing:DeleteTargetGroup",
      "elasticloadbalancing:ModifyLoadBalancerAttributes",
      "ec2:DeleteNatGateway",
      "ec2:ReleaseAddress",
      "ec2:DeleteVpcEndpoints",
      "ec2:DeleteSubnet",
      "ec2:DeleteRouteTable",
      "ec2:DisassociateRouteTable",
      "ec2:DetachInternetGateway",
      "ec2:DeleteInternetGateway",
      "ec2:RevokeSecurityGroupIngress",
      "ec2:RevokeSecurityGroupEgress",
      "ec2:DeleteSecurityGroup",
      "ec2:DeleteNetworkInterface",
      "ec2:TerminateInstances",
      "ec2:DeleteVolume",
      "ec2:DeleteLaunchTemplate",
      "ec2:DeleteVpc",
      "kms:DisableKey",
      "kms:ScheduleKeyDeletion",
      "logs:DeleteLogGroup",
      "secretsmanager:DeleteSecret",
      "acm:DeleteCertificate",
    ]
    resources = ["*"]
    # The label every owned resource carries, which the reaper's tag
    # search finds.
    condition {
      test     = "Null"
      variable = "aws:ResourceTag/io.infraweave.lab.owner"
      values   = ["false"]
    }
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
  }

  # IAM is global, so the region condition would refuse every call.
  statement {
    sid = "DeleteOwnedRoles"
    actions = [
      "iam:DeleteRole",
      "iam:DetachRolePolicy",
      "iam:DeleteRolePolicy",
      "iam:RemoveRoleFromInstanceProfile",
    ]
    resources = ["${local.arn}:iam::${local.account}:role/*"]
    condition {
      test     = "Null"
      variable = "aws:ResourceTag/io.infraweave.lab.owner"
      values   = ["false"]
    }
  }

  # A credential-federation/aws provider's ARN is its issuer's host, which
  # no name pattern can know, so the owner tag alone scopes it; the
  # account's GitHub and Entra providers carry no owner tag.
  statement {
    sid       = "DeleteOwnedFederationProviders"
    actions   = ["iam:DeleteOpenIDConnectProvider"]
    resources = ["${local.arn}:iam::${local.account}:oidc-provider/*"]
    condition {
      test     = "Null"
      variable = "aws:ResourceTag/io.infraweave.lab.owner"
      values   = ["false"]
    }
  }

  # credential-federation/aws's parameters are /<owner>/federation/<key>,
  # and every owner is iw-lab-<hex>.
  statement {
    sid       = "DeleteOwnedFederationParameters"
    actions   = ["ssm:DeleteParameter"]
    resources = ["${local.arn}:ssm:${var.region}:${local.account}:parameter/iw-lab-*/federation/*"]
    condition {
      test     = "Null"
      variable = "aws:ResourceTag/io.infraweave.lab.owner"
      values   = ["false"]
    }
  }

  # Destroying a NAT gateway's address disassociates it by association ID
  # first, and AWS authorizes that call against "*": neither the owner tag
  # nor an address or interface ARN can scope it. Releasing the address
  # still needs the owner tag above.
  # ref: https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazonec2.html
  statement {
    sid       = "DisassociateAddresses"
    actions   = ["ec2:DisassociateAddress"]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
  }

  # ECS authorizes these without a resource, so neither a tag nor an ARN
  # can scope them. The reaper deregisters only a definition whose family
  # its owner tag search returned.
  # ref: https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazonelasticcontainerservice.html
  statement {
    sid       = "DeregisterTaskDefinitions"
    actions   = ["ecs:DeregisterTaskDefinition", "ecs:DeleteTaskDefinitions"]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
  }
}

# S3 authorizes a bucket's deletes on its name, not on its tags, so the
# hosting root's iwlab-* name scopes them.
data "aws_iam_policy_document" "buckets" {
  statement {
    sid = "EmptyAndDeleteLabBuckets"
    actions = [
      "s3:ListBucket",
      "s3:ListBucketVersions",
      "s3:DeleteObject",
      "s3:DeleteObjectVersion",
      "s3:DeleteBucket",
    ]
    resources = [local.platform_buckets, "${local.platform_buckets}/*"]
  }
}

# Route 53 takes no tag condition on records, so the lab zone and the
# DELETE action alone scope them. The Null condition keeps a call that
# carries no action list from passing ForAllValues trivially.
data "aws_iam_policy_document" "records" {
  statement {
    sid       = "DeleteLabRecords"
    actions   = ["route53:ChangeResourceRecordSets"]
    resources = ["${local.arn}:route53:::hostedzone/${var.lab_zone_id}"]
    condition {
      test     = "ForAllValues:StringEquals"
      variable = "route53:ChangeResourceRecordSetsActions"
      values   = ["DELETE"]
    }
    condition {
      test     = "Null"
      variable = "route53:ChangeResourceRecordSetsActions"
      values   = ["false"]
    }
  }

  statement {
    sid       = "ListLabRecords"
    actions   = ["route53:ListResourceRecordSets", "route53:GetHostedZone"]
    resources = ["${local.arn}:route53:::hostedzone/${var.lab_zone_id}"]
  }

  statement {
    sid       = "ReadRecordChanges"
    actions   = ["route53:GetChange"]
    resources = ["${local.arn}:route53:::change/*"]
  }
}

# workers-identity/aws's server role outlives every run and carries no
# owner tag, so DeleteOwnedRoles never reaches it: a run's grants on it
# are an inline policy named for the run's owner, which the reaper lists
# and deletes on this one role and no other.
data "aws_iam_policy_document" "server_role" {
  count = var.server_role_arn == null ? 0 : 1

  statement {
    sid       = "DeleteRunPoliciesOnTheServerRole"
    actions   = ["iam:ListRolePolicies", "iam:DeleteRolePolicy"]
    resources = [var.server_role_arn]
  }
}

data "aws_iam_policy_document" "run_state" {
  statement {
    sid       = "AssumeRunState"
    actions   = ["sts:AssumeRole"]
    resources = [var.run_state_role_arn]
  }
}

locals {
  policies = merge({
    inventory = data.aws_iam_policy_document.inventory.json
    delete    = data.aws_iam_policy_document.delete.json
    buckets   = data.aws_iam_policy_document.buckets.json
    records   = data.aws_iam_policy_document.records.json
    run_state = data.aws_iam_policy_document.run_state.json
    }, {
    for d in data.aws_iam_policy_document.server_role : "server_role" => d.json
  })
}

resource "aws_iam_role_policy" "reaper" {
  for_each = local.policies
  name     = each.key
  role     = aws_iam_role.reaper.id
  policy   = each.value
}
