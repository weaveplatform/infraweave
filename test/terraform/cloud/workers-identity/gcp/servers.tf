# The infraweave server on every hosting environment reaches Google Cloud
# as the platform service account platform.tf makes, which the gcp
# hosting deployment's server runs as. As it, the server creates the
# per-stack service accounts of Google Cloud integrations, whose IDs start
# iw-, and mints their tokens; the grants admit no other account.
# Service account creation is authorized on the project, so the
# conditions admit every resource that is not a service account, which
# for these two roles is the project alone.
#
# A server hosted on aws or azure signs in through the pool below with
# its own stable identity's token: the server role's web identity token,
# or the server managed identity's token for the operator application.
# Each provider admits that one subject and exists only once
# workers-identity/aws or workers-identity/azure has made it.
# ref: decision 0020 § "Hosting on Google Cloud"

resource "google_project_iam_member" "platform_service_accounts" {
  for_each = toset([
    "roles/iam.serviceAccountAdmin",
    "roles/iam.serviceAccountTokenCreator",
  ])
  project = var.project_id
  role    = each.value
  member  = google_service_account.platform.member

  condition {
    title       = "infraweave per-stack service accounts"
    description = "Only service accounts whose ID starts iw-."
    expression  = "resource.type != 'iam.googleapis.com/ServiceAccount' || resource.name.startsWith('projects/-/serviceAccounts/iw-')"
  }
}

resource "google_iam_workload_identity_pool" "servers" {
  workload_identity_pool_id = "infraweave-lab-servers"
  display_name              = "infraweave lab servers"
  description               = "The infraweave servers of the aws and azure hosting environments"

  depends_on = [google_project_service.apis]
}

locals {
  aws_server    = var.aws_web_identity_issuer != null && var.aws_server_role_arn != null
  azure_server  = var.azure_tenant_id != null && var.azure_operator_application_client_id != null && var.azure_server_principal_id != null
  azure_issuer  = var.azure_tenant_id == null ? null : "https://login.microsoftonline.com/${var.azure_tenant_id}/v2.0"
  server_issuer = { aws = var.aws_web_identity_issuer, azure = local.azure_issuer }
  server_subject = merge(
    local.aws_server ? { aws = var.aws_server_role_arn } : {},
    local.azure_server ? { azure = var.azure_server_principal_id } : {},
  )
}

# With no allowed audience, a provider takes its own full resource name
# under https://iam.googleapis.com/, the audience an aws-hosted server
# asks STS for. A token for the operator application carries its client
# ID instead.
resource "google_iam_workload_identity_pool_provider" "servers" {
  for_each                           = local.server_subject
  workload_identity_pool_id          = google_iam_workload_identity_pool.servers.workload_identity_pool_id
  workload_identity_pool_provider_id = "${each.key}-server"
  display_name                       = "infraweave ${each.key} server"

  attribute_mapping = {
    "google.subject" = "assertion.sub"
  }
  attribute_condition = "assertion.sub == '${each.value}'"

  oidc {
    issuer_uri        = local.server_issuer[each.key]
    allowed_audiences = each.key == "azure" ? [var.azure_operator_application_client_id] : []
  }
}

resource "google_service_account_iam_member" "servers" {
  for_each           = local.server_subject
  service_account_id = google_service_account.platform.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principal://iam.googleapis.com/${google_iam_workload_identity_pool.servers.name}/subject/${each.value}"
}
