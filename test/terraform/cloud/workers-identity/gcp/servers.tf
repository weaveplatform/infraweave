# The Google Cloud grants of the infraweave server on every hosting
# environment, from the product's gcp/integration-project module: the
# integration project, a project of its own that landing-zone/gcp
# creates, is where the servers create Google Cloud integrations'
# service accounts, iw-<stack ULID>, and the only project where they hold
# Service Account Admin and Token Creator, unconditioned. The gcp hosting
# deployment's server holds them as the platform service account
# platform.tf makes. The lab project grants neither, so no server reaches
# a lab, CI, reaper or key-encryption identity.
#
# A server hosted on aws or azure signs in through the servers pool, in
# the lab project, with its own stable identity's token: the server
# role's web identity token, or the server managed identity's token for
# the operator application. Each provider admits that one subject and
# exists only once workers-identity/aws or workers-identity/azure has made
# it. The server then impersonates the installation service account,
# which holds the two roles in the integration project for it.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting on Google Cloud"

locals {
  aws_server   = var.aws_web_identity_issuer != null && var.aws_server_role_arn != null
  azure_server = var.azure_tenant_id != null && var.azure_operator_application_client_id != null && var.azure_server_principal_id != null
  federated_servers = merge(
    local.aws_server ? {
      "aws-server" = { provider = "aws", issuer = var.aws_web_identity_issuer, subject = var.aws_server_role_arn }
    } : {},
    local.azure_server ? {
      "azure-server" = {
        provider = "azure"
        issuer   = "https://login.microsoftonline.com/${var.azure_tenant_id}/v2.0"
        subject  = var.azure_server_principal_id
        audience = var.azure_operator_application_client_id
      }
    } : {},
  )
}

module "integration_project" {
  source = "../../../../../deploy/terraform/modules/gcp/integration-project"

  project        = { existing = var.integration_project_id }
  server_members = [google_service_account.platform.member]
  federated_servers = {
    identity_project = var.project_id
    account_id       = "infraweave-lab-installation"
    pool_id          = "infraweave-lab-servers"
    servers          = local.federated_servers
  }

  depends_on = [google_project_service.apis]
}

# The servers pool and its providers outlive the move onto the module:
# the hosting roots' cloud.gcp.workload_identity_provider names them.
moved {
  from = google_iam_workload_identity_pool.servers
  to   = module.integration_project.google_iam_workload_identity_pool.servers[0]
}

moved {
  from = google_iam_workload_identity_pool_provider.servers["aws"]
  to   = module.integration_project.google_iam_workload_identity_pool_provider.servers["aws-server"]
}

moved {
  from = google_iam_workload_identity_pool_provider.servers["azure"]
  to   = module.integration_project.google_iam_workload_identity_pool_provider.servers["azure-server"]
}

locals {
  server_providers = {
    for host in ["aws", "azure"] : host => try(module.integration_project.federated_servers["${host}-server"].workload_identity_provider, null)
  }
}
