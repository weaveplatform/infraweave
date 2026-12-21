# The Google Cloud identity of the cloud resource reaper: one service
# account that only the cloud-resource-reaper workflow, run from main in the
# repository's cloud-cleanup environment, can impersonate, through GitHub's
# OIDC token. It reads the lab project's inventory and may get, list and
# delete only the resource types a cloud run creates, and in the
# integration project only service accounts. IAM conditions cannot
# test a resource's labels, so the dedicated project, the permission list
# and the name exclusions on the one-time bucket and key ring are the
# limit, and the reaper checks the owner label itself before every delete.
# No key is created.
#
# Nothing here grants a permission on the project itself, managed zones,
# service account keys or any IAM policy (*.setIamPolicy), and no create
# or update permission but dns.changes.create, through which Cloud DNS
# deletes a record set, and compute.instanceGroupManagers.update, through
# which a GKE node pool's instance groups are scaled to 0 before their
# cluster is deleted. Of workload identity pools it may only get, list
# and delete, and of their providers only delete.

locals {
  # The token's workflow_ref claim names the workflow file and the ref it
  # ran from, so a pull request, another workflow or any other branch never
  # matches.
  workflow_on_main = "${var.repository}/${var.workflow}@refs/heads/main"

  # kek/gcp's key ring lives in its location variable's default, global.
  protected_key_ring = "projects/${var.project_id}/locations/global/keyRings/${var.protected_key_ring}"
}

resource "google_project_service" "apis" {
  for_each = toset([
    "cloudasset.googleapis.com",
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "sts.googleapis.com",
  ])
  service            = each.value
  disable_on_destroy = false
}

resource "google_iam_workload_identity_pool" "reaper" {
  workload_identity_pool_id = "infraweave-reaper"
  display_name              = "infraweave reaper"
  description               = "The infraweave cloud-resource-reaper workflow on main"

  depends_on = [google_project_service.apis]
}

resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.reaper.workload_identity_pool_id
  workload_identity_pool_provider_id = "github"
  display_name                       = "github"

  attribute_mapping = {
    "google.subject"          = "assertion.sub"
    "attribute.repository_id" = "assertion.repository_id"
    "attribute.environment"   = "assertion.environment"
    "attribute.workflow_ref"  = "assertion.workflow_ref"
  }
  attribute_condition = join(" && ", [
    "assertion.repository_id == '${var.repository_id}'",
    "assertion.environment == '${var.environment}'",
    "assertion.workflow_ref == '${local.workflow_on_main}'",
  ])

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account" "reaper" {
  account_id   = "infraweave-lab-reaper"
  display_name = "infraweave cloud resource reaper"

  depends_on = [google_project_service.apis]
}

# The provider's condition already limits the repository, the workflow
# file and the ref to main, so the member names the environment alone.
resource "google_service_account_iam_member" "federation" {
  service_account_id = google_service_account.reaper.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.reaper.name}/attribute.environment/${var.environment}"
}

# The owner search is gcloud asset search-all-resources; browser reads the
# project and its metadata. Neither changes anything.
resource "google_project_iam_member" "read" {
  for_each = toset([
    "roles/cloudasset.viewer",
    "roles/browser",
  ])
  project = var.project_id
  role    = each.value
  member  = google_service_account.reaper.member
}

# Get, list and delete for each resource type a run creates, and the
# operation reads a delete waits on. A GKE cluster's delete takes its node
# pools and the firewall rules GKE made for it, and a router's takes its
# Cloud NAT, so neither needs a permission of its own.
resource "google_project_iam_custom_role" "reaper" {
  role_id = "infraweaveLabReaper"
  title   = "infraweave lab reaper"
  permissions = [
    "artifactregistry.repositories.delete",
    "artifactregistry.repositories.get",
    "artifactregistry.repositories.list",
    "cloudsql.instances.delete",
    "cloudsql.instances.get",
    "cloudsql.instances.list",
    "compute.backendServices.delete",
    "compute.backendServices.get",
    "compute.backendServices.list",
    "compute.globalAddresses.delete",
    "compute.globalAddresses.get",
    "compute.globalAddresses.list",
    "compute.globalForwardingRules.delete",
    "compute.globalForwardingRules.get",
    "compute.globalForwardingRules.list",
    "compute.globalOperations.get",
    # A GKE cluster's delete waits on a node pool instance group its zone
    # cannot fill, so the reaper scales each group to 0 and reads it back
    # stable first; resize is the only update the role holds.
    "compute.instanceGroupManagers.get",
    "compute.instanceGroupManagers.update",
    "compute.networks.delete",
    "compute.networks.get",
    "compute.networks.list",
    # A network with a private services peering refuses its delete until
    # the peering is gone.
    "compute.networks.removePeering",
    "compute.regionNetworkEndpointGroups.delete",
    "compute.regionNetworkEndpointGroups.get",
    "compute.regionNetworkEndpointGroups.list",
    "compute.regionOperations.get",
    "compute.routers.delete",
    "compute.routers.get",
    "compute.routers.list",
    "compute.sslCertificates.delete",
    "compute.sslCertificates.get",
    "compute.sslCertificates.list",
    "compute.subnetworks.delete",
    "compute.subnetworks.get",
    "compute.subnetworks.list",
    "compute.targetHttpsProxies.delete",
    "compute.targetHttpsProxies.get",
    "compute.targetHttpsProxies.list",
    "compute.urlMaps.delete",
    "compute.urlMaps.get",
    "compute.urlMaps.list",
    "compute.zoneOperations.get",
    "container.clusters.delete",
    "container.clusters.get",
    "container.clusters.list",
    "container.operations.get",
    "iam.roles.delete",
    "iam.roles.get",
    "iam.roles.list",
    # Service accounts a run created: those an owner's mark ties to a run,
    # and any stack's integration account here, iw- and the stack's ULID,
    # which the reaper deletes once the ULID's time is older than the
    # longest run. The servers create those in the integration project,
    # whose role below grants the same three.
    "iam.serviceAccounts.delete",
    "iam.serviceAccounts.get",
    "iam.serviceAccounts.list",
    # A relying-party pool, iwfed-<short ID>, and its providers, which the
    # reaper lists in this project as in the federation project. IAM
    # conditions cannot test a pool's name, so the reaper's own check of
    # the ID is the limit.
    "iam.workloadIdentityPoolProviders.delete",
    "iam.workloadIdentityPools.delete",
    "iam.workloadIdentityPools.get",
    "iam.workloadIdentityPools.list",
    "run.services.delete",
    "run.services.get",
    "run.services.list",
    "secretmanager.secrets.delete",
    "secretmanager.secrets.get",
    "secretmanager.secrets.list",
    "servicenetworking.services.deleteConnection",
    "servicenetworking.services.get",
  ]
}

resource "google_project_iam_member" "reaper" {
  project = var.project_id
  role    = google_project_iam_custom_role.reaper.id
  member  = google_service_account.reaper.member
}

# Cloud Storage conditions can test a bucket's name, so the one-time
# roots' buckets and their objects are left out by name.
resource "google_project_iam_custom_role" "buckets" {
  role_id = "infraweaveLabReaperBuckets"
  title   = "infraweave lab reaper buckets"
  permissions = [
    "storage.buckets.delete",
    "storage.buckets.get",
    "storage.buckets.list",
    "storage.objects.delete",
    "storage.objects.list",
  ]
}

resource "google_project_iam_member" "buckets" {
  project = var.project_id
  role    = google_project_iam_custom_role.buckets.id
  member  = google_service_account.reaper.member

  condition {
    title      = "not the one-time buckets"
    expression = join(" && ", [for name in var.protected_bucket_names : "!resource.name.startsWith(\"projects/_/buckets/${name}\")"])
  }
}

# Cloud KMS never deletes a key ring or a key, only destroys key versions;
# conditions can test a key's name, so kek/gcp's key ring is left out by
# name.
resource "google_project_iam_custom_role" "keys" {
  role_id = "infraweaveLabReaperKeys"
  title   = "infraweave lab reaper keys"
  permissions = [
    "cloudkms.cryptoKeyVersions.destroy",
    "cloudkms.cryptoKeyVersions.list",
    "cloudkms.cryptoKeys.get",
    "cloudkms.cryptoKeys.list",
  ]
}

resource "google_project_iam_member" "keys" {
  project = var.project_id
  role    = google_project_iam_custom_role.keys.id
  member  = google_service_account.reaper.member

  condition {
    title      = "not the key-encryption key ring"
    expression = "!resource.name.startsWith(\"${local.protected_key_ring}\")"
  }
}

# The record sets a platform apply creates in the lab zone. A change that
# adds a record also takes dns.resourceRecordSets.create, which the role
# lacks, so it can only delete; it cannot delete the zone.
resource "google_project_iam_custom_role" "records" {
  role_id = "infraweaveLabReaperRecords"
  title   = "infraweave lab reaper records"
  permissions = [
    "dns.changes.create",
    "dns.changes.get",
    "dns.resourceRecordSets.delete",
    "dns.resourceRecordSets.list",
  ]
}

resource "google_dns_managed_zone_iam_member" "records" {
  managed_zone = var.lab_dns_managed_zone
  role         = google_project_iam_custom_role.records.id
  member       = google_service_account.reaper.member
}

# The federation project holds only the credential federation relying
# parties: a workload identity pool, its providers, service accounts and
# buckets. A project's custom role binds in that project alone, so the
# reaper has a role of its own there, with only those kinds' listing and
# delete. Nothing one-time lives in the project, so its buckets need no
# exclusion.
resource "google_project_iam_custom_role" "federation" {
  project = var.federation_project_id
  role_id = "infraweaveLabReaperFederation"
  title   = "infraweave lab reaper federation"
  permissions = [
    "iam.serviceAccounts.delete",
    "iam.serviceAccounts.get",
    "iam.serviceAccounts.list",
    "iam.workloadIdentityPoolProviders.delete",
    "iam.workloadIdentityPools.delete",
    "iam.workloadIdentityPools.get",
    "iam.workloadIdentityPools.list",
    "storage.buckets.delete",
    "storage.buckets.get",
    "storage.buckets.list",
    "storage.objects.delete",
    "storage.objects.list",
  ]
}

resource "google_project_iam_member" "federation" {
  project = var.federation_project_id
  role    = google_project_iam_custom_role.federation.id
  member  = google_service_account.reaper.member
}

# The owner search of the federation project.
resource "google_project_iam_member" "federation_read" {
  project = var.federation_project_id
  role    = "roles/cloudasset.viewer"
  member  = google_service_account.reaper.member
}

# The integration project holds nothing but the service accounts the
# runs' servers create for stacks' Google Cloud integrations, iw- and the
# stack's ULID, so the reaper's role there lists, reads and deletes
# service accounts alone. A project's custom role binds in that project
# alone, so the integration project has its own. IAM conditions cannot
# test a service account's name, so the reaper's own check of the
# account ID and its ULID's time is the limit.
resource "google_project_iam_custom_role" "integration" {
  project = var.integration_project_id
  role_id = "infraweaveLabReaperIntegration"
  title   = "infraweave lab reaper integration"
  permissions = [
    "iam.serviceAccounts.delete",
    "iam.serviceAccounts.get",
    "iam.serviceAccounts.list",
  ]
}

resource "google_project_iam_member" "integration" {
  project = var.integration_project_id
  role    = google_project_iam_custom_role.integration.id
  member  = google_service_account.reaper.member
}
