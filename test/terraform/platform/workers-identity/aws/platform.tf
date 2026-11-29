# What applying and destroying platform/aws takes beyond the cluster
# stages: its ECS services, load balancer, certificate, RDS instance,
# bucket, KMS keys, secrets and log group, every one named iwlab-*, and its
# records in the lab zone. Creates must carry the owner tag, and changes
# and deletes need it on the resource, wherever the service authorizes on
# tags; the rest is limited to iwlab-* names. Its two roles are stage
# roles, created through identities, since platform/aws takes stage_scope
# as its role_scope.
#
# A managed policy, not inline: the inline policies already fill most of
# a role's 10,240 characters.

locals {
  platform = "iwlab-*"
  arn      = "arn:${local.partition}"
  in       = "${var.region}:${local.account}"

  owner_created = {
    test     = "Null"
    variable = "aws:RequestTag/${local.owner_tag}"
    values   = ["false"]
  }
  owner_held = {
    test     = "Null"
    variable = "aws:ResourceTag/${local.owner_tag}"
    values   = ["false"]
  }
}

data "aws_iam_policy_document" "platform" {
  statement {
    sid = "ReadPlatformServices"
    actions = [
      "ecs:Describe*",
      "ecs:List*",
      "elasticloadbalancing:Describe*",
      "acm:DescribeCertificate",
      "acm:ListCertificates",
      "acm:ListTagsForCertificate",
      "rds:Describe*",
      "rds:ListTagsForResource",
      "kms:DescribeKey",
      "kms:GetKeyPolicy",
      "kms:GetKeyRotationStatus",
      "kms:ListAliases",
      "kms:ListResourceTags",
      "secretsmanager:DescribeSecret",
      "secretsmanager:GetResourcePolicy",
      "logs:ListTagsForResource",
      "logs:ListTagsLogGroup",
    ]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
  }

  statement {
    sid = "CreateOwnedPlatformResources"
    actions = [
      "ecs:CreateCluster",
      "ecs:CreateService",
      "ecs:RegisterTaskDefinition",
      "elasticloadbalancing:CreateLoadBalancer",
      "elasticloadbalancing:CreateTargetGroup",
      "elasticloadbalancing:CreateListener",
      "elasticloadbalancing:CreateRule",
      "acm:RequestCertificate",
      "rds:CreateDBInstance",
      "rds:CreateDBSubnetGroup",
      "rds:CreateDBParameterGroup",
      "kms:CreateKey",
      "secretsmanager:CreateSecret",
    ]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
    condition {
      test     = local.owner_created.test
      variable = local.owner_created.variable
      values   = local.owner_created.values
    }
  }

  # Tags arrive with the create call, which each service authorizes as its
  # own tagging action, or later on a resource that already carries the
  # owner tag.
  statement {
    sid = "ChangeOwnedPlatformResources"
    actions = [
      "ecs:UpdateService",
      "ecs:DeleteService",
      "ecs:DeleteCluster",
      "ecs:PutClusterCapacityProviders",
      "ecs:UpdateCluster",
      "ecs:UpdateClusterSettings",
      "ecs:TagResource",
      "ecs:UntagResource",
      "elasticloadbalancing:ModifyLoadBalancerAttributes",
      "elasticloadbalancing:SetSecurityGroups",
      "elasticloadbalancing:SetSubnets",
      "elasticloadbalancing:DeleteLoadBalancer",
      "elasticloadbalancing:ModifyTargetGroup",
      "elasticloadbalancing:ModifyTargetGroupAttributes",
      "elasticloadbalancing:DeleteTargetGroup",
      "elasticloadbalancing:ModifyListener",
      "elasticloadbalancing:ModifyListenerAttributes",
      "elasticloadbalancing:DeleteListener",
      "elasticloadbalancing:ModifyRule",
      "elasticloadbalancing:DeleteRule",
      "elasticloadbalancing:AddTags",
      "elasticloadbalancing:RemoveTags",
      "acm:DeleteCertificate",
      "acm:AddTagsToCertificate",
      "acm:RemoveTagsFromCertificate",
      "rds:ModifyDBInstance",
      "rds:DeleteDBInstance",
      "rds:ModifyDBSubnetGroup",
      "rds:DeleteDBSubnetGroup",
      "rds:ModifyDBParameterGroup",
      "rds:DeleteDBParameterGroup",
      "rds:AddTagsToResource",
      "rds:RemoveTagsFromResource",
      "kms:EnableKeyRotation",
      "kms:DisableKeyRotation",
      "kms:PutKeyPolicy",
      "kms:UpdateKeyDescription",
      "kms:ScheduleKeyDeletion",
      "kms:GetPublicKey",
      "kms:TagResource",
      "kms:UntagResource",
      "secretsmanager:PutSecretValue",
      "secretsmanager:GetSecretValue",
      "secretsmanager:UpdateSecret",
      "secretsmanager:DeleteSecret",
      "secretsmanager:TagResource",
      "secretsmanager:UntagResource",
    ]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
    condition {
      test     = local.owner_held.test
      variable = local.owner_held.variable
      values   = local.owner_held.values
    }
  }

  statement {
    sid = "TagOnCreate"
    actions = [
      "ecs:TagResource",
      "elasticloadbalancing:AddTags",
      "acm:AddTagsToCertificate",
      "rds:AddTagsToResource",
      "kms:TagResource",
      "secretsmanager:TagResource",
    ]
    resources = ["*"]
    condition {
      test     = local.owner_created.test
      variable = local.owner_created.variable
      values   = local.owner_created.values
    }
  }

  # ECS task definitions are deregistered and deleted by family, and the
  # service and its tasks are read by name; neither takes a tag condition.
  statement {
    sid = "RetirePlatformTaskDefinitions"
    actions = [
      "ecs:DeregisterTaskDefinition",
      "ecs:DeleteTaskDefinitions",
    ]
    resources = ["*"]
    condition {
      test     = local.region.test
      variable = local.region.variable
      values   = local.region.values
    }
  }

  # The master password secret RDS manages for the instance is created in
  # the caller's name under RDS's rds!db- prefix, without the owner tag.
  statement {
    sid       = "ManageMasterSecret"
    actions   = ["secretsmanager:CreateSecret", "secretsmanager:TagResource", "secretsmanager:RotateSecret", "secretsmanager:DeleteSecret"]
    resources = ["${local.arn}:secretsmanager:${local.in}:secret:rds!db-*"]
  }

  statement {
    sid       = "ManagePlatformAliases"
    actions   = ["kms:CreateAlias", "kms:DeleteAlias", "kms:UpdateAlias"]
    resources = ["${local.arn}:kms:${local.in}:alias/${local.platform}", "${local.arn}:kms:${local.in}:key/*"]
  }

  statement {
    sid = "ManagePlatformBuckets"
    actions = [
      "s3:CreateBucket",
      "s3:DeleteBucket",
      "s3:Get*",
      "s3:List*",
      "s3:Put*",
      "s3:DeleteObject",
      "s3:DeleteObjectVersion",
      "s3:DeleteBucketPolicy",
    ]
    resources = ["${local.arn}:s3:::${local.platform}", "${local.arn}:s3:::${local.platform}/*"]
  }

  statement {
    sid = "ManagePlatformLogGroups"
    actions = [
      "logs:CreateLogGroup",
      "logs:DeleteLogGroup",
      "logs:PutRetentionPolicy",
      "logs:TagResource",
      "logs:UntagResource",
      "logs:TagLogGroup",
    ]
    resources = ["${local.arn}:logs:${local.in}:log-group:/infraweave/lab/${local.platform}"]
  }

  # ECS runs the platform's tasks as its two stage roles.
  statement {
    sid       = "PassPlatformRoles"
    actions   = ["iam:PassRole"]
    resources = [local.stage_roles]
    condition {
      test     = "StringEquals"
      variable = "iam:PassedToService"
      values   = ["ecs-tasks.amazonaws.com"]
    }
  }

  statement {
    sid       = "CreatePlatformServiceLinkedRoles"
    actions   = ["iam:CreateServiceLinkedRole"]
    resources = ["${local.iam}:role/aws-service-role/*"]
    condition {
      test     = "StringEquals"
      variable = "iam:AWSServiceName"
      values   = ["ecs.amazonaws.com", "rds.amazonaws.com"]
    }
  }

  dynamic "statement" {
    for_each = var.lab_zone_id == null ? [] : [var.lab_zone_id]
    content {
      sid       = "ChangeLabZoneRecords"
      actions   = ["route53:GetHostedZone", "route53:ListResourceRecordSets", "route53:ChangeResourceRecordSets", "route53:ListTagsForResource"]
      resources = ["${local.arn}:route53:::hostedzone/${statement.value}"]
    }
  }

  dynamic "statement" {
    for_each = var.lab_zone_id == null ? [] : [1]
    content {
      sid       = "ReadRecordChanges"
      actions   = ["route53:GetChange"]
      resources = ["${local.arn}:route53:::change/*"]
    }
  }
}

resource "aws_iam_policy" "platform" {
  name        = "${local.self}-platform"
  description = "What the managed cloud worker CI role needs to apply and destroy platform/aws."
  policy      = data.aws_iam_policy_document.platform.json
}

resource "aws_iam_role_policy_attachment" "platform" {
  role       = aws_iam_role.ci.name
  policy_arn = aws_iam_policy.platform.arn
}
