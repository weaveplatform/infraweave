data "google_project" "lab" {
  project_id = var.project_id
}

locals {
  workflow_ref         = "${var.repository}/.github/workflows/kek-cloud.yml@refs/heads/main"
  release_workflow_ref = "${var.repository}/.github/workflows/release-please.yml@refs/heads/main"
  weekly_workflow_ref  = "${var.repository}/.github/workflows/cloud-suites-weekly.yml@refs/heads/main"
  fixture_workflow_ref = "${var.repository}/.github/workflows/cloud-fixture-run.yml@refs/heads/main"
  allowed_workflow     = "(assertion.workflow_ref == '${local.workflow_ref}' || (has(assertion.job_workflow_ref) && assertion.workflow_ref in ['${local.release_workflow_ref}', '${local.weekly_workflow_ref}'] && assertion.job_workflow_ref == '${local.fixture_workflow_ref}'))"
}

resource "google_project_service" "apis" {
  for_each = toset([
    "cloudasset.googleapis.com",
    "cloudkms.googleapis.com",
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "sts.googleapis.com",
  ])
  service            = each.key
  disable_on_destroy = false
}

resource "google_iam_workload_identity_pool" "github" {
  workload_identity_pool_id = "infraweave-kek-ci"
  display_name              = "InfraWeave KEK CI"

  depends_on = [google_project_service.apis]
}

resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.github.workload_identity_pool_id
  workload_identity_pool_provider_id = "github"
  display_name                       = "GitHub KEK cloud lab"

  attribute_mapping = {
    "google.subject"        = "assertion.sub"
    "attribute.environment" = "assertion.environment"
  }
  attribute_condition = join(" && ", [
    "assertion.repository_id == '${var.repository_id}'",
    "assertion.environment == 'kek-cloud'",
    local.allowed_workflow,
  ])

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account" "fixture" {
  for_each     = toset(["provisioner", "tester"])
  account_id   = "infraweave-kek-${each.key}"
  display_name = "InfraWeave KEK fixture ${each.key}"

  depends_on = [google_project_service.apis]
}

resource "google_service_account_iam_member" "fixture" {
  for_each           = google_service_account.fixture
  service_account_id = each.value.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github.name}/attribute.environment/kek-cloud"
}

resource "google_kms_key_ring" "fixture" {
  name     = "infraweave-fixtures"
  location = var.location

  depends_on = [google_project_service.apis]
}

resource "google_kms_key_ring_iam_member" "provisioner" {
  key_ring_id = google_kms_key_ring.fixture.id
  role        = "roles/cloudkms.admin"
  member      = google_service_account.fixture["provisioner"].member
}

resource "google_project_iam_custom_role" "readback" {
  role_id     = "infraweaveKEKFixtureReadback"
  title       = "InfraWeave KEK fixture project and asset readback"
  permissions = ["cloudasset.assets.searchAllResources", "resourcemanager.projects.get"]
}

resource "google_project_iam_member" "provisioner" {
  project = var.project_id
  role    = google_project_iam_custom_role.readback.id
  member  = google_service_account.fixture["provisioner"].member
}
