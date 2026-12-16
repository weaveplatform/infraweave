# The values a cloud run's workflow reads as its environment's
# secrets.

output "role_arn" {
  value = aws_iam_role.ci.arn
}

output "region" {
  value = var.region
}

# What the worker stages must use for every role and policy they create;
# they belong in the stage variables of WORKERS_AWS_INPUTS.
output "stage_scope" {
  value = {
    name_prefix          = var.name_prefix
    iam_path             = var.iam_path
    permissions_boundary = aws_iam_policy.boundary.arn
  }
}

# The roles Google-hosted processes assume, by name: the server's
# cloud.aws.role_arn and the launchers' launcher.cloud.aws.role_arn.
output "gcp_role_arns" {
  value = { for name, r in aws_iam_role.gcp : name => r.arn }
}

# The roles Azure-hosted processes assume, by name: the server's
# cloud.aws.role_arn and the launchers' launcher.cloud.aws.role_arn.
output "azure_role_arns" {
  value = { for name, r in aws_iam_role.azure : name => r.arn }
}

# The account's outbound identity federation issuer: the issuer of the
# Entra federated credentials, Google Cloud providers and AWS_IAM_ROLE
# pools that trust the AWS-hosted roles.
output "web_identity_issuer" {
  value = aws_iam_outbound_web_identity_federation.this.issuer_identifier
}

# The role every aws hosting deployment's server runs as: the hosting
# root's task_role_name, workers-identity/azure's aws_roles.server and
# workers-identity/gcp's aws_server_role_arn.
output "server_role" {
  value = {
    name = aws_iam_role.server.name
    arn  = aws_iam_role.server.arn
  }
}

# The serverIdentity and serverTrust keys of WORKERS_AWS_INPUTS, spelled as
# the inputs file takes them, which the maintainer pastes unchanged. A role
# that azure_managed_identities or gcp_service_accounts does not yet name
# under server is null until the pass that names it.
output "server_inputs" {
  value = {
    serverIdentity = {
      roleName = aws_iam_role.server.name
      roleArn  = aws_iam_role.server.arn
    }
    serverTrust = {
      roleArns = {
        azure = try(aws_iam_role.azure["server"].arn, null)
        gcp   = try(aws_iam_role.gcp["server"].arn, null)
      }
      webIdentityIssuer = aws_iam_outbound_web_identity_federation.this.issuer_identifier
    }
  }
}

# The role every EKS worker pool's launchers run as: the subject of the
# AWS_IAM_ROLE identity each EKS pool declares, and the role
# workers/aws/deployment's Pod Identity association binds.
output "launcher_role" {
  value = {
    name = aws_iam_role.launcher.name
    arn  = aws_iam_role.launcher.arn
  }
}

# The launcherIdentity key of WORKERS_AWS_INPUTS, spelled as the inputs
# file takes it, which the maintainer pastes unchanged: the EKS launchers'
# role and the roles the AKS and GKE launchers assume. A host role that
# azure_managed_identities or gcp_service_accounts does not yet name under
# launcher is null until the pass that names it.
output "launcher_inputs" {
  value = {
    launcherIdentity = {
      roleName = aws_iam_role.launcher.name
      roleArn  = aws_iam_role.launcher.arn
      hostRoleArns = {
        azure = try(aws_iam_role.azure["launcher"].arn, null)
        gcp   = try(aws_iam_role.gcp["launcher"].arn, null)
      }
    }
  }
}

# The account's GitHub OIDC provider, which this root owns: objectstore/aws
# trusts it through its github_oidc_provider_arn input, because an account
# holds one provider per issuer.
output "github_oidc_provider_arn" {
  value = local.oidc_provider_arn
}

# The one role that reaches the state bucket's runs/ prefix: state/aws's
# run_state_role_arn input, so the bucket admits it.
output "run_state_role_arn" {
  value = aws_iam_role.run_state.arn
}
