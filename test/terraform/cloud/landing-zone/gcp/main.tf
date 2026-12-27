# The dedicated Google project of the cloud tests, linked to a billing
# account, with the APIs the other platform roots use already enabled. Those
# roots apply into it by its project_id. Beside it, the project the
# credential federation relying parties apply into by
# federation_project_id, and the integration project the servers create
# Google Cloud integrations' service accounts in, integration_project_id.

resource "google_project" "lab" {
  project_id      = var.project_id
  name            = var.project_name
  billing_account = var.billing_account
  org_id          = var.org_id
  folder_id       = var.folder_id
  # The default network's open firewall rules are not created; each root
  # builds the network it needs.
  auto_create_network = false
  deletion_policy     = var.delete_on_destroy ? "DELETE" : "PREVENT"
}

resource "google_project_service" "lab" {
  for_each = toset(var.services)
  project  = google_project.lab.project_id
  service  = each.value
  # Deleting the project disables everything; destroying this root without
  # deleting it leaves the APIs on for the roots still applied there.
  disable_on_destroy = false
}

# The project of the credential federation relying parties, apart from the
# lab project's identities. Google IAM cannot hold a workload identity
# pool or a service account grant to names, so the CI service account may
# administer pools and service accounts only in a project where no CI,
# reaper or key-encryption identity lives. Same billing account and
# parent as the lab project.
resource "google_project" "federation" {
  project_id          = var.federation_project_id
  name                = var.federation_project_name
  billing_account     = var.billing_account
  org_id              = var.org_id
  folder_id           = var.folder_id
  auto_create_network = false
  deletion_policy     = var.delete_on_destroy ? "DELETE" : "PREVENT"
}

# The APIs the relying-party root uses: IAM for the pool and the service
# accounts, the Security Token Service and IAM Credentials for a run's
# exchange and impersonation, Cloud Storage for the buckets, and the
# Resource Manager for the project's IAM policy, which holds the audit
# configs and the CI service account's roles.
resource "google_project_service" "federation" {
  for_each = toset([
    "cloudresourcemanager.googleapis.com",
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "logging.googleapis.com",
    "storage.googleapis.com",
    "sts.googleapis.com",
  ])
  project            = google_project.federation.project_id
  service            = each.value
  disable_on_destroy = false
}

# Data Access audit logs, off by default, record a credential federation
# run's token exchange at the Security Token Service, its impersonation
# through IAM Credentials and its object read in Cloud Storage. IAM
# Credentials has no audit configuration of its own: Google refuses
# iamcredentials.googleapis.com as a service here, and the IAM API's
# configuration turns on its Data Access logs.
locals {
  data_access_logs = {
    "sts.googleapis.com"     = ["ADMIN_READ", "DATA_READ"]
    "iam.googleapis.com"     = ["ADMIN_READ", "DATA_READ"]
    "storage.googleapis.com" = ["DATA_READ"]
  }
}

resource "google_project_iam_audit_config" "data_access" {
  for_each = local.data_access_logs
  project  = google_project.federation.project_id
  service  = each.key

  dynamic "audit_log_config" {
    for_each = each.value
    content {
      log_type = audit_log_config.value
    }
  }

  depends_on = [google_project_service.federation]
}

# The lab's integration project, cloud.gcp.project of every hosting
# environment's server: it holds only the iw- service accounts the
# servers create for Google Cloud integrations, so the Service Account
# Admin and Token Creator that workers-identity/gcp grants the servers
# there reach no lab, CI, reaper or key-encryption identity. IAM alone
# needs no billing account, so the project has none. Same parent as the
# lab project. auto_create_network stays at its default: false makes the
# provider enable the Compute Engine API to delete the default network,
# which Google refuses without billing, and with Compute Engine never
# enabled the project has no default network to delete.
resource "google_project" "integration" {
  project_id      = var.integration_project_id
  name            = var.integration_project_name
  org_id          = var.org_id
  folder_id       = var.folder_id
  deletion_policy = var.delete_on_destroy ? "DELETE" : "PREVENT"
}

resource "google_project_service" "integration" {
  for_each           = toset(["iam.googleapis.com", "iamcredentials.googleapis.com"])
  project            = google_project.integration.project_id
  service            = each.value
  disable_on_destroy = false
}
