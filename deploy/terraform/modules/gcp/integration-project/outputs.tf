# cloud.gcp.project of every server of the installation.
output "project" {
  value = local.project_id
}

# Per federated server, by its provider's ID: cloud.gcp's
# workload_identity_provider and service_account, with cloud.gcp.identity
# aws or azure.
output "federated_servers" {
  value = {
    for id, provider in google_iam_workload_identity_pool_provider.servers : id => {
      workload_identity_provider = provider.name
      service_account            = google_service_account.installation[0].email
    }
  }
}
