# What credential-federation/gcp needs, in the federation project
# landing-zone/gcp creates beside the lab project: the root creates a
# workload identity pool and its providers, service accounts and their IAM
# policies, and buckets with their objects and IAM policies, and a cloud
# run reads them back by their IDs and the owner label. Google IAM cannot
# hold a pool or a service account grant to names, so these roles reach
# every pool and service account of the project they are granted on; no
# CI, reaper or key-encryption identity lives in the federation project,
# so they reach none of those. Nothing here may change either project's
# IAM policy, and nothing reaches the lab project.

# serviceUsageConsumer lets a call that names the federation project as
# its quota project use its APIs; cloudasset.viewer is the cleanup
# readback's owner search there; logging.privateLogViewer reads the Data
# Access audit logs a run finds its sign-ins in.
resource "google_project_iam_member" "federation" {
  for_each = toset([
    "roles/iam.workloadIdentityPoolAdmin",
    "roles/iam.serviceAccountAdmin",
    "roles/storage.admin",
    "roles/cloudasset.viewer",
    "roles/logging.privateLogViewer",
    "roles/serviceusage.serviceUsageConsumer",
  ])
  project = var.federation_project_id
  role    = each.value
  member  = google_service_account.ci.member
}
