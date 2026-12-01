# The values the managed-cloud-workers workflow reads as its environment's
# secrets.

output "workload_identity_provider" {
  value = google_iam_workload_identity_pool_provider.github.name
}

output "service_account" {
  value = google_service_account.ci.email
}

# The service account the worker stages' clusters run their nodes as; it
# belongs in the cluster stage variables of WORKERS_GOOGLE_INPUTS.
output "node_service_account" {
  value = google_service_account.node.email
}

# platform/google's service_accounts in WORKERS_GOOGLE_INPUTS.
output "platform_service_accounts" {
  value = {
    platform = google_service_account.platform.email
    idp      = google_service_account.idp.email
  }
}

output "platform_network" {
  description = "platform/google's network: the network and the subnet its Cloud Run services egress into, behind the private services peering its Cloud SQL instance uses."
  value = {
    network    = google_compute_network.platform.id
    subnetwork = google_compute_subnetwork.platform.id
  }
  depends_on = [google_service_networking_connection.platform]
}
