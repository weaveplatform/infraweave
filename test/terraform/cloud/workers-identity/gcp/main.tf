# The Google Cloud identity of the managed cloud worker runs: one service
# account that only the cloud-hosting-environments workflow, run from main
# or from a cloud-run/ branch in the repository's managed-cloud-platform
# environment, can impersonate, through GitHub's OIDC token. It builds GKE
# clusters and their networks in the lab project, runs their nodes as one
# node service account, applies platform/gcp as platform.tf grants, and
# reads the quota and asset inventory preflight and cleanup check. No key
# is created.

locals {
  # The token's workflow_ref claim names the workflow file and the ref it
  # ran from, so a pull request or another workflow never matches. The
  # trailing slash keeps a branch such as cloud-runaway out.
  workflow_on_main         = "${var.repository}/${var.workflow}@refs/heads/main"
  workflow_on_run_branches = "${var.repository}/${var.workflow}@refs/heads/cloud-run/"
}

resource "google_project_service" "apis" {
  for_each = toset([
    "cloudasset.googleapis.com",
    "cloudresourcemanager.googleapis.com",
    "compute.googleapis.com",
    "container.googleapis.com",
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "sts.googleapis.com",
  ])
  service            = each.value
  disable_on_destroy = false
}

resource "google_iam_workload_identity_pool" "github" {
  workload_identity_pool_id = "infraweave-workers"
  display_name              = "infraweave workers"
  description               = "The infraweave cloud-hosting-environments workflow on main or a cloud-run/ branch"

  depends_on = [google_project_service.apis]
}

resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.github.workload_identity_pool_id
  workload_identity_pool_provider_id = "infraweave"
  display_name                       = "infraweave"

  attribute_mapping = {
    "google.subject"          = "assertion.sub"
    "attribute.repository_id" = "assertion.repository_id"
    "attribute.environment"   = "assertion.environment"
    "attribute.workflow_ref"  = "assertion.workflow_ref"
  }
  attribute_condition = join(" && ", [
    "assertion.repository_id == '${var.repository_id}'",
    "assertion.environment == '${var.environment}'",
    "(assertion.workflow_ref == '${local.workflow_on_main}' || assertion.workflow_ref.startsWith('${local.workflow_on_run_branches}'))",
  ])

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account" "ci" {
  account_id   = "infraweave-workers-ci"
  display_name = "infraweave managed cloud workers"

  depends_on = [google_project_service.apis]
}

resource "google_service_account_iam_member" "federation" {
  service_account_id = google_service_account.ci.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principal://iam.googleapis.com/${google_iam_workload_identity_pool.github.name}/subject/${var.subject}"
}

# Project-wide roles, broader than ideal because IAM Conditions cannot
# narrow GKE clusters or VPC networks by name. container.admin is what
# installing the worker chart's CRDs and cluster roles needs inside a
# cluster; it also reaches every other cluster in the project, which is
# why the project holds nothing else. compute.networkAdmin covers networks,
# subnetworks, routers and Cloud NAT and the region quota preflight reads,
# but no firewall rules; GKE creates the ones a cluster needs itself.
resource "google_project_iam_member" "ci" {
  for_each = toset([
    "roles/container.admin",
    "roles/compute.networkAdmin",
    "roles/cloudasset.viewer",
    "roles/serviceusage.serviceUsageConsumer",
  ])
  project = var.project_id
  role    = each.value
  member  = google_service_account.ci.member
}

# A node pool's delete waits on an instance group whose zone cannot supply
# its machines, so a teardown scales each GKE node pool's instance groups
# to 0 and reads them back stable before it destroys the cluster stage.
# The predefined roles that hold the resize, such as
# compute.instanceAdmin.v1, also create instances and disks, so a custom
# role holds the drain's three permissions alone. GKE truncates the cluster's name in its groups' names, so a name condition
# cannot tie one to its cluster, and the project holds nothing else.
resource "google_project_iam_custom_role" "drain" {
  role_id = "infraweaveWorkersDrain"
  title   = "infraweave managed cloud workers node pool drain"
  permissions = [
    "compute.instanceGroupManagers.get",
    "compute.instanceGroupManagers.update",
    "compute.zoneOperations.get",
  ]
}

resource "google_project_iam_member" "drain" {
  project = var.project_id
  role    = google_project_iam_custom_role.drain.id
  member  = google_service_account.ci.member
}

# A cleanup readback lists the lab project's workload identity pools,
# service accounts and custom roles, which Google Cloud cannot label, to
# find the ones an owner's name or mark derives. Without one of these
# listings the readback fails whole and reports the cloud as unknown; the
# predefined roles that hold them also create, change or impersonate, so a
# custom role holds the three listings alone.
resource "google_project_iam_custom_role" "readback" {
  role_id = "infraweaveWorkersReadback"
  title   = "infraweave managed cloud workers cleanup readback"
  permissions = [
    "iam.roles.list",
    "iam.serviceAccounts.list",
    "iam.workloadIdentityPools.list",
  ]
}

resource "google_project_iam_member" "readback" {
  project = var.project_id
  role    = google_project_iam_custom_role.readback.id
  member  = google_service_account.ci.member
}

# The stages' clusters run their nodes as this account rather than the
# Compute Engine default, which holds Editor. The service account may act
# as it and as no other: IAM Conditions do not recognize service account
# names, so a stage cannot be allowed to create and bind service accounts
# without being allowed to bind every one in the project.
resource "google_service_account" "node" {
  account_id   = "infraweave-workers-node"
  display_name = "infraweave managed cloud worker nodes"

  depends_on = [google_project_service.apis]
}

resource "google_project_iam_member" "node" {
  project = var.project_id
  role    = "roles/container.defaultNodeServiceAccount"
  member  = google_service_account.node.member
}

resource "google_service_account_iam_member" "act_as_node" {
  service_account_id = google_service_account.node.name
  role               = "roles/iam.serviceAccountUser"
  member             = google_service_account.ci.member
}

# Workload Identity Federation for GKE grants project roles directly to a
# Kubernetes service account's principal; this lets a stage grant and
# revoke grantable_roles, and no other role, on the project.
# ref: https://cloud.google.com/iam/docs/setting-limits-on-granting-roles
resource "google_project_iam_member" "grant_workload_roles" {
  count   = length(var.grantable_roles) > 0 ? 1 : 0
  project = var.project_id
  role    = "roles/resourcemanager.projectIamAdmin"
  member  = google_service_account.ci.member

  condition {
    title      = "worker workload roles only"
    expression = "api.getAttribute('iam.googleapis.com/modifiedGrantsByRole', []).hasOnly(${jsonencode(var.grantable_roles)})"
  }
}
