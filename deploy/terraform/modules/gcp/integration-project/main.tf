# The integration project, cloud.gcp.project: where the server creates
# each stack's Google Cloud integration's service account, iw-<stack
# ULID>, and nothing else lives. Service Account Admin authorizes
# iam.serviceAccounts.create on the project, which no IAM condition on an
# account's name narrows, and together with Token Creator it reaches
# every account in the project. In a project of its own that reach is
# the installation's own iw- accounts, so the module grants the two roles
# there, unconditioned, and in no other project. The server's own
# service accounts, the installation service account and the workload
# identity pool all live elsewhere: uninstall deletes the iw- accounts of
# this project, and the project's grants would otherwise reach the
# server's own identity.
#
# A server hosted on AWS or Azure signs in through the pool with its own
# identity's token, each provider admitting exactly one subject, and
# impersonates the installation service account, the identity that holds
# the two roles for it.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting on Google Cloud"
# ref: decision 0006 § "Google Cloud integration credentials"

locals {
  create     = var.project.create != null
  project_id = local.create ? google_project.integration[0].project_id : var.project.existing
  federated  = var.federated_servers != null
  servers    = local.federated ? var.federated_servers.servers : {}
  roles      = ["roles/iam.serviceAccountAdmin", "roles/iam.serviceAccountTokenCreator"]
  # Each member's two grants, keyed by the member, and the installation
  # service account's by a name of its own, since its member is known only
  # once the account exists.
  grants = merge(
    { for pair in setproduct(var.server_members, local.roles) : "${pair[0]} ${pair[1]}" => { member = pair[0], role = pair[1] } },
    local.federated ? { for role in local.roles : "installation ${role}" => { member = google_service_account.installation[0].member, role = role } } : {},
  )
}

resource "google_project" "integration" {
  count      = local.create ? 1 : 0
  project_id = var.project.create.project_id
  name       = var.project.create.project_id
  folder_id  = var.project.create.folder_id
  org_id     = var.project.create.org_id
  # The project holds only what the server created, which uninstall
  # deletes first, so destroying the module removes the project.
  deletion_policy = "DELETE"
}

resource "google_project_service" "integration" {
  for_each           = toset(["iam.googleapis.com", "iamcredentials.googleapis.com"])
  project            = local.project_id
  service            = each.value
  disable_on_destroy = false
}

resource "google_project_iam_member" "server" {
  for_each = local.grants
  project  = local.project_id
  role     = each.value.role
  member   = each.value.member

  depends_on = [google_project_service.integration]
}

resource "google_service_account" "installation" {
  count        = local.federated ? 1 : 0
  project      = var.federated_servers.identity_project
  account_id   = var.federated_servers.account_id
  display_name = "infraweave installation"
  description  = "The infraweave server's Google Cloud identity when it is hosted on AWS or Azure."

  lifecycle {
    precondition {
      condition     = var.federated_servers.identity_project != local.project_id
      error_message = "federated_servers.identity_project must not be the integration project."
    }
  }
}

resource "google_iam_workload_identity_pool" "servers" {
  count                     = local.federated ? 1 : 0
  project                   = var.federated_servers.identity_project
  workload_identity_pool_id = var.federated_servers.pool_id
  display_name              = "infraweave servers"
  description               = "The infraweave servers hosted on AWS or Azure."
}

# With no allowed audience, a provider takes its own full resource name
# under https://iam.googleapis.com/, the audience an AWS-hosted server
# asks STS for. An Azure-hosted server's managed identity token carries
# the Entra application's client ID instead.
resource "google_iam_workload_identity_pool_provider" "servers" {
  for_each                           = local.servers
  project                            = var.federated_servers.identity_project
  workload_identity_pool_id          = google_iam_workload_identity_pool.servers[0].workload_identity_pool_id
  workload_identity_pool_provider_id = each.key
  display_name                       = "infraweave ${each.value.provider} server"

  attribute_mapping = {
    "google.subject" = "assertion.sub"
  }
  attribute_condition = "assertion.sub == '${each.value.subject}'"

  oidc {
    issuer_uri        = each.value.issuer
    allowed_audiences = each.value.provider == "azure" ? [each.value.audience] : []
  }
}

resource "google_service_account_iam_member" "servers" {
  for_each           = local.servers
  service_account_id = google_service_account.installation[0].name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principal://iam.googleapis.com/${google_iam_workload_identity_pool.servers[0].name}/subject/${each.value.subject}"
}
