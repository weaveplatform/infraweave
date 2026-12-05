output "config" {
  value = jsonencode({
    identifiers = {
      project_id     = var.project_id
      project_number = tostring(data.google_project.lab.number)
      location       = var.location
    }
    variables = {
      test_service_accounts = { for name in keys(local.tester_permissions) : name => google_service_account.fixture[name].email }
      test_roles            = { for name, role in google_project_iam_custom_role.tester : name => role.id }
    }
    provisioner                = google_service_account.fixture["provisioner"].email
    workload_identity_provider = google_iam_workload_identity_pool_provider.github.name
  })
}
