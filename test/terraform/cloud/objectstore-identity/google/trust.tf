locals {
  workflow_ref         = "${var.repository}/.github/workflows/objectstore-cloud.yml@refs/heads/main"
  release_workflow_ref = "${var.repository}/.github/workflows/release-please.yml@refs/heads/main"
  weekly_workflow_ref  = "${var.repository}/.github/workflows/cloud-suites-weekly.yml@refs/heads/main"
  fixture_workflow_ref = "${var.repository}/.github/workflows/cloud-fixture-run.yml@refs/heads/main"
  allowed_workflow     = "(assertion.workflow_ref == '${local.workflow_ref}' || (has(assertion.job_workflow_ref) && assertion.workflow_ref in ['${local.release_workflow_ref}', '${local.weekly_workflow_ref}'] && assertion.job_workflow_ref == '${local.fixture_workflow_ref}'))"
}

resource "google_project_service" "apis" {
  for_each = toset([
    "cloudasset.googleapis.com",
    "storage.googleapis.com",
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "sts.googleapis.com",
  ])
  service            = each.key
  disable_on_destroy = false
}

resource "google_iam_workload_identity_pool" "github" {
  workload_identity_pool_id = "infraweave-objectstore-fixtures"
  display_name              = "InfraWeave Object store CI"

  depends_on = [google_project_service.apis]
}

resource "google_iam_workload_identity_pool_provider" "github" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.github.workload_identity_pool_id
  workload_identity_pool_provider_id = "github"
  display_name                       = "GitHub object store cloud lab"

  attribute_mapping = {
    "google.subject"        = "assertion.sub"
    "attribute.environment" = "assertion.environment"
  }
  attribute_condition = join(" && ", [
    "assertion.repository_id == '${var.repository_id}'",
    "assertion.environment == 'objectstore-cloud'",
    local.allowed_workflow,
  ])

  oidc {
    issuer_uri = "https://token.actions.githubusercontent.com"
  }
}

resource "google_service_account" "fixture" {
  for_each     = toset(["provisioner", "writer", "deleter"])
  account_id   = "iw-objectstore-${each.key}"
  display_name = "InfraWeave object store fixture ${each.key}"

  depends_on = [google_project_service.apis]
}

resource "google_service_account_iam_member" "fixture" {
  for_each           = google_service_account.fixture
  service_account_id = each.value.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.github.name}/attribute.environment/objectstore-cloud"
}
