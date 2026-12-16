# The relying parties a run proves, one per role, as the deployment
# manifest carries them. value.sha256 is what a run that read the
# parameter must answer; the value itself is no output.
output "relying_parties" {
  value = [for key, p in local.parties : {
    cloud                   = "aws"
    credential_issuing_path = p.credential_issuing_path
    worker_pool_cloud       = p.worker_pool_cloud
    name                    = key
    expect                  = p.expect
    grant                   = "direct"
    stack                   = p.stack
    principal = {
      role_arn    = aws_iam_role.party[key].arn
      region      = var.region
      external_id = p.external_id
    }
    value = {
      locator = aws_ssm_parameter.value[key].name
      sha256  = sha256(random_id.value[key].hex)
    }
  }]

  # A run handed a role before the role may read its parameter would be
  # refused for the wrong reason.
  depends_on = [aws_iam_role_policy.read]
}

# Every resource this root creates, for cleanup's readback, in the hosting
# root's format. IAM is global, so the provider and the roles are listed
# by IAM's own reads rather than by the region's owner tag search.
locals {
  regional = [for key, p in aws_ssm_parameter.value : { kind = "ssm:parameter", id = p.arn }]
  global = concat(
    [{ kind = "iam:oidc-provider", id = aws_iam_openid_connect_provider.deployment.arn }],
    [for key, r in aws_iam_role.party : { kind = "iam:role", id = r.arn }],
  )
}

output "inventory" {
  value = concat(
    [for e in local.regional : merge(e, {
      scope     = var.region
      owned     = true
      owner     = var.ownership.owner
      lifecycle = "deployment"
    })],
    [for e in local.global : merge(e, {
      scope     = "global"
      owned     = true
      owner     = var.ownership.owner
      lifecycle = "deployment"
    })],
  )
}
