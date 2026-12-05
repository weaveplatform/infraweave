resource "google_storage_bucket" "fixture" {
  project                     = var.cloud.identifiers.project_id
  name                        = "iw-obj-${substr(sha256("${var.cloud.identifiers.project_id}/${var.ownership.owner}"), 0, 32)}"
  location                    = var.cloud.identifiers.location
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  force_destroy               = true
  labels                      = local.labels

  soft_delete_policy {
    retention_duration_seconds = 0
  }

  lifecycle {
    precondition {
      condition     = data.google_project.fixture.number == var.cloud.identifiers.project_number
      error_message = "The fixture project number does not match the lab configuration."
    }
    precondition {
      condition = var.test_service_accounts.writer != var.test_service_accounts.deleter && alltrue([
        for account in var.test_service_accounts : endswith(account, "@${var.cloud.identifiers.project_id}.iam.gserviceaccount.com")
      ])
      error_message = "The writer and deleter must be distinct service accounts in the lab project."
    }
    precondition {
      condition = var.test_roles.writer != var.test_roles.deleter && alltrue([
        for role in var.test_roles : startswith(role, "projects/${var.cloud.identifiers.project_id}/roles/")
      ])
      error_message = "The writer and deleter need distinct custom roles in the lab project."
    }
  }
}

resource "google_storage_bucket_iam_member" "fixture" {
  for_each = var.test_roles
  bucket   = google_storage_bucket.fixture.name
  role     = each.value
  member   = "serviceAccount:${var.test_service_accounts[each.key]}"
}

output "test_environment" {
  value = {
    INFRAWEAVE_TEST_GCS_BUCKET = google_storage_bucket.fixture.name
  }
}
