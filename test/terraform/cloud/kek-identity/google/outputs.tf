output "config" {
  value = jsonencode({
    identifiers = {
      project_id     = var.project_id
      project_number = tostring(data.google_project.lab.number)
      location       = var.location
    }
    variables = {
      key_ring               = google_kms_key_ring.fixture.id
      tester_service_account = google_service_account.fixture["tester"].email
    }
    provisioner                = google_service_account.fixture["provisioner"].email
    workload_identity_provider = google_iam_workload_identity_pool_provider.github.name
  })
}
