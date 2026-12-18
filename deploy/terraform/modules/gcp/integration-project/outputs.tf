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

# The installation service account's e-mail address, which every
# federated server impersonates: cloud.gcp.service_account of a server
# hosted on AWS or Azure. Null without federated_servers.
output "installation_service_account" {
  value = local.federated ? google_service_account.installation[0].email : null
}
