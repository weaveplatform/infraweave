# The values the reaper's workflow reads as secrets of the cloud-cleanup
# environment.

output "workload_identity_provider" {
  value = google_iam_workload_identity_pool_provider.github.name
}

output "service_account" {
  value = google_service_account.reaper.email
}

# The gcp identifiers the reaper's cloud adapter requires, as one JSON
# object.
output "identifiers" {
  value = jsonencode({
    project_id                = var.project_id
    project_number            = var.project_number
    location                  = var.location
    lab_dns_managed_zone      = var.lab_dns_managed_zone
    federation_project_id     = var.federation_project_id
    federation_project_number = var.federation_project_number
    integration_project_id    = var.integration_project_id
  })
}
