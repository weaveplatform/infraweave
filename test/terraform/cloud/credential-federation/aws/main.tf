# The relying parties a cloud-credential-federation run deploys into on
# aws: an IAM OIDC provider for the deployment's issuer, and one role per
# relying party whose only permission is ssm:GetParameter on a parameter
# of its own, whose random value a run reads to prove which role it holds.
# Each credential issuing path has roles that grant and one that refuses:
#
#   infraweave-issued-oidc-token  token trusts the issuer for the run
#                                 space's fed-aws-token runs;
#                                 token-other-space for a space no run of
#                                 the deployment is in.
#   server-assumed-cloud-role     server trusts the hosting environment's
#                                 server identity for fed-aws-server's
#                                 external IDs; server-other-stack for
#                                 fed-aws-elsewhere's.
#   worker-assumed-cloud-role     worker-<cloud> trusts that worker pool
#                                 cloud's launcher identity with the custom
#                                 external ID <owner>-worker;
#                                 worker-untrusted trusts no launcher, only
#                                 the account with an external ID no
#                                 integration sends.
#
# Each refusing role's trust is its granting twin's with one value
# changed, so a run it refuses is refused for that value alone.

data "aws_caller_identity" "current" {}

data "aws_partition" "current" {}

locals {
  owner     = var.ownership.owner
  account   = data.aws_caller_identity.current.account_id
  partition = data.aws_partition.current.partition

  # A lab CI identity creates roles only under its stage path and with its
  # boundary.
  role_path     = var.role_scope == null ? "/" : var.role_scope.iam_path
  role_boundary = var.role_scope == null ? null : var.role_scope.permissions_boundary

  # An IAM OIDC provider's condition keys are its URL without the scheme.
  issuer_key = trimprefix(var.issuer, "https://")

  # The stacks whose runs the proofs make. No stack of the run space is
  # called fed-aws-elsewhere, and no space other-<owner> exists.
  token_stack     = "fed-aws-token"
  server_stack    = "fed-aws-server"
  elsewhere_stack = "fed-aws-elsewhere"
  other_space     = "other-${local.owner}"

  # The custom external ID of the worker-assumed integrations; the
  # untrusted role names another, which no integration is given.
  worker_external_id    = "${local.owner}-worker"
  untrusted_external_id = "${local.owner}-no-pool"

  token_trust = {
    Principal = { Federated = aws_iam_openid_connect_provider.deployment.arn }
    Action    = ["sts:AssumeRoleWithWebIdentity"]
  }
  assume_trust = {
    Action = ["sts:AssumeRole"]
  }

  # Every relying party by its key, which names its role, its parameter
  # and its value: stack is the stack whose runs a proof makes against it,
  # and external_id the custom external ID its integration is given.
  parties = merge(
    {
      token = {
        credential_issuing_path = "infraweave-issued-oidc-token"
        worker_pool_cloud       = null
        expect                  = "granted"
        stack                   = local.token_stack
        external_id             = null
        trust = merge(local.token_trust, {
          Condition = {
            StringEquals = { "${local.issuer_key}:aud" = var.audience }
            StringLike   = { "${local.issuer_key}:sub" = "space:${var.space_id}:stack:${local.token_stack}:run_type:*:scope:*" }
          }
        })
      }
      token-other-space = {
        credential_issuing_path = "infraweave-issued-oidc-token"
        worker_pool_cloud       = null
        expect                  = "refused"
        stack                   = local.token_stack
        external_id             = null
        trust = merge(local.token_trust, {
          Condition = {
            StringEquals = { "${local.issuer_key}:aud" = var.audience }
            StringLike   = { "${local.issuer_key}:sub" = "space:${local.other_space}:stack:${local.token_stack}:run_type:*:scope:*" }
          }
        })
      }
      # The integration's ULID is created after this root is applied, so
      # the external ID is matched with StringLike.
      server = {
        credential_issuing_path = "server-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "granted"
        stack                   = local.server_stack
        external_id             = null
        trust = merge(local.assume_trust, {
          Principal = { AWS = var.server_principal_arn }
          Condition = {
            StringLike = { "sts:ExternalId" = "${var.account_slug}@*@${local.server_stack}@*" }
          }
        })
      }
      server-other-stack = {
        credential_issuing_path = "server-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "refused"
        stack                   = local.server_stack
        external_id             = null
        trust = merge(local.assume_trust, {
          Principal = { AWS = var.server_principal_arn }
          Condition = {
            StringLike = { "sts:ExternalId" = "${var.account_slug}@*@${local.elsewhere_stack}@*" }
          }
        })
      }
      # Every attached pool's launchers are refused it.
      worker-untrusted = {
        credential_issuing_path = "worker-assumed-cloud-role"
        worker_pool_cloud       = null
        expect                  = "refused"
        stack                   = "fed-aws-worker-untrusted"
        external_id             = local.worker_external_id
        trust = merge(local.assume_trust, {
          Principal = { AWS = "arn:${local.partition}:iam::${local.account}:root" }
          Condition = {
            StringEquals = { "sts:ExternalId" = local.untrusted_external_id }
          }
        })
      }
    },
    {
      for cloud, arn in var.worker_principal_arns : "worker-${cloud}" => {
        credential_issuing_path = "worker-assumed-cloud-role"
        worker_pool_cloud       = cloud
        expect                  = "granted"
        stack                   = "fed-aws-worker-${cloud}"
        external_id             = local.worker_external_id
        trust = merge(local.assume_trust, {
          Principal = { AWS = arn }
          Condition = {
            StringEquals = { "sts:ExternalId" = local.worker_external_id }
          }
        })
      } if arn != null
    },
  )
}

# An account holds one provider per issuer URL: two deployments have two
# issuers, and teardown reads this one back as absent before a rerun.
resource "aws_iam_openid_connect_provider" "deployment" {
  url            = var.issuer
  client_id_list = [var.audience]
}

resource "random_id" "value" {
  for_each    = local.parties
  byte_length = 32
}

resource "aws_ssm_parameter" "value" {
  for_each = local.parties
  name     = "/${local.owner}/federation/${each.key}"
  type     = "String"
  value    = random_id.value[each.key].hex
}

# A role-chained session lasts an hour at most, so no role asks for more
# than IAM's default max_session_duration.
#
# An EKS launcher's session carries EKS Pod Identity's transitive tags, so
# STS authorizes sts:TagSession beside its sts:AssumeRole. sts:ExternalId
# is no condition key of sts:TagSession, so one statement allowing both
# under it denies every tagged caller, whatever external ID it gives. The
# tag statement grants no session by itself: the external ID alone decides.
# ref: https://docs.aws.amazon.com/eks/latest/userguide/pod-id-abac.html
# ref: https://docs.aws.amazon.com/IAM/latest/UserGuide/id_session-tags.html § "Permissions required to add session tags"
resource "aws_iam_role" "party" {
  for_each             = local.parties
  name                 = "${local.owner}-fed-${each.key}"
  path                 = local.role_path
  permissions_boundary = local.role_boundary
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = concat(
      [merge({ Effect = "Allow" }, each.value.trust)],
      [
        for principal in [lookup(each.value.trust.Principal, "AWS", null)] : {
          Effect    = "Allow"
          Action    = ["sts:TagSession"]
          Principal = { AWS = principal }
        } if principal != null
      ],
    )
  })
}

resource "aws_iam_role_policy" "read" {
  for_each = local.parties
  name     = "read-parameter"
  role     = aws_iam_role.party[each.key].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = "ssm:GetParameter"
      Resource = aws_ssm_parameter.value[each.key].arn
    }]
  })
}
