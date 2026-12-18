# The values a cloud run's workflow reads as its environment's
# secrets.

output "client_id" {
  value = azurerm_user_assigned_identity.ci.client_id
}

output "tenant_id" {
  value = azurerm_user_assigned_identity.ci.tenant_id
}

output "subscription_id" {
  value = var.subscription_id
}

# The worker stages' resource_group_name and location identifiers in
# WORKERS_AZURE_INPUTS.
output "resource_group_name" {
  value = azurerm_resource_group.workers.name
}

output "location" {
  value = azurerm_resource_group.workers.location
}

# platform/azure's resource_group_name in WORKERS_AZURE_INPUTS.
output "platform_resource_group_name" {
  value = azurerm_resource_group.platform.name
}

# The identity every azure hosting deployment's server runs as: the
# hosting root's identity_id, workers-identity/aws's
# azure_managed_identities.server and workers-identity/gcp's
# azure_server_principal_id.
output "server_identity" {
  value = {
    id           = local.server_identity.id
    client_id    = local.server_identity.client_id
    principal_id = local.server_identity.principal_id
  }
}

# The Entra operator application: its object ID is what
# `az ad app show --id` reads back, and its client ID is
# workers-identity/aws's azure_application_client_id and
# workers-identity/gcp's azure_operator_application_client_id.
output "operator_application" {
  value = {
    object_id = module.operator_application.object_id
    client_id = module.operator_application.client_id
  }
}

# The serverIdentity and serverTrust keys of WORKERS_AZURE_INPUTS, spelled
# as the inputs file takes them, which the maintainer pastes unchanged.
output "server_inputs" {
  value = {
    serverIdentity = {
      id          = local.server_identity.id
      clientId    = local.server_identity.client_id
      principalId = local.server_identity.principal_id
    }
    serverTrust = {
      tenantId                    = module.operator_application.tenant_id
      operatorApplicationClientId = module.operator_application.client_id
    }
  }
}
