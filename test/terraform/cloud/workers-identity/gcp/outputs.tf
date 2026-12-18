# The values a cloud run's workflow reads as its environment's
# secrets.

output "workload_identity_provider" {
  value = google_iam_workload_identity_pool_provider.github.name
}

output "service_account" {
  value = google_service_account.ci.email
}

# The service account the worker stages' clusters run their nodes as; it
# belongs in the cluster stage variables of WORKERS_GCP_INPUTS.
output "node_service_account" {
  value = google_service_account.node.email
}

# platform/gcp's service_accounts in WORKERS_GCP_INPUTS.
output "platform_service_accounts" {
  value = {
    platform = google_service_account.platform.email
  }
}

output "platform_network" {
  description = "platform/gcp's network: the network and the subnet its Cloud Run services egress into, behind the private services peering its Cloud SQL instance uses."
  value = {
    network    = google_compute_network.platform.id
    subnetwork = google_compute_subnetwork.platform.id
  }
  depends_on = [google_service_networking_connection.platform]
}

# The servers pool's providers, by the hosting environment whose server
# they admit, as full resource names: cloud.gcp.workload_identity_provider
# of an aws or azure hosting deployment, and workers-identity/aws's
# gcp_server_provider. Null until the provider's variables are set.
output "server_providers" {
  value = {
    aws   = local.server_providers.aws
    azure = local.server_providers.azure
  }
}

# The installation service account the aws- and azure-hosted servers
# impersonate: their cloud.gcp.service_account.
output "installation_service_account" {
  value = module.integration_project.installation_service_account
}

# The platform service account as the other clouds' roots name it:
# workers-identity/aws's and workers-identity/azure's
# gcp_service_accounts.server.
output "server_service_account" {
  value = {
    email     = google_service_account.platform.email
    unique_id = google_service_account.platform.unique_id
  }
}

# The service account every GKE worker pool's launchers run as: the
# subject of the GCP_SERVICE_ACCOUNT identity each GKE pool declares, and
# workers-identity/aws's gcp_service_accounts.launcher.
output "launcher_service_account" {
  value = {
    email     = google_service_account.launcher.email
    unique_id = google_service_account.launcher.unique_id
  }
}

# The launcherIdentity key of WORKERS_GCP_INPUTS, spelled as the inputs
# file takes it, which the maintainer pastes unchanged.
output "launcher_inputs" {
  value = {
    launcherIdentity = {
      serviceAccount = google_service_account.launcher.email
      uniqueId       = google_service_account.launcher.unique_id
    }
  }
}

# The serverIdentity and serverTrust keys of WORKERS_GCP_INPUTS, spelled as
# the inputs file takes them, which the maintainer pastes unchanged.
output "server_inputs" {
  value = {
    serverIdentity = {
      serviceAccount = google_service_account.platform.email
    }
    serverTrust = {
      project                    = var.project_id
      integrationProject         = module.integration_project.project
      installationServiceAccount = module.integration_project.installation_service_account
      serverProviders = {
        aws   = local.server_providers.aws
        azure = local.server_providers.azure
      }
    }
  }
}
