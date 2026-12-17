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
    id           = azurerm_user_assigned_identity.server.id
    client_id    = azurerm_user_assigned_identity.server.client_id
    principal_id = azurerm_user_assigned_identity.server.principal_id
  }
}

# The Entra operator application: its object ID is what
# `az ad app show --id` reads back, and its client ID is
# workers-identity/aws's azure_application_client_id and
# workers-identity/gcp's azure_operator_application_client_id.
output "operator_application" {
  value = {
    object_id = azuread_application.operator.object_id
    client_id = azuread_application.operator.client_id
  }
}

# The serverIdentity and serverTrust keys of WORKERS_AZURE_INPUTS, spelled
# as the inputs file takes them, which the maintainer pastes unchanged.
output "server_inputs" {
  value = {
    serverIdentity = {
      id          = azurerm_user_assigned_identity.server.id
      clientId    = azurerm_user_assigned_identity.server.client_id
      principalId = azurerm_user_assigned_identity.server.principal_id
    }
    serverTrust = {
      tenantId                    = azurerm_user_assigned_identity.server.tenant_id
      operatorApplicationClientId = azuread_application.operator.client_id
    }
  }
}

# The identity every AKS worker pool's launchers run as: the subject of
# the AZURE_MANAGED_IDENTITY identity each AKS pool declares,
# workers-identity/aws's azure_managed_identities.launcher and
# reaper-identity/azure's launcher_identity_id.
output "launcher_identity" {
  value = {
    id           = azurerm_user_assigned_identity.launcher.id
    client_id    = azurerm_user_assigned_identity.launcher.client_id
    principal_id = azurerm_user_assigned_identity.launcher.principal_id
  }
}

# The launcherIdentity key of WORKERS_AZURE_INPUTS, spelled as the inputs
# file takes it, which the maintainer pastes unchanged.
output "launcher_inputs" {
  value = {
    launcherIdentity = {
      id          = azurerm_user_assigned_identity.launcher.id
      clientId    = azurerm_user_assigned_identity.launcher.client_id
      principalId = azurerm_user_assigned_identity.launcher.principal_id
    }
  }
}

# The federated credentials Google-hosted servers sign in with, by name.
output "gcp_federated_credentials" {
  value = { for name, c in azuread_application_federated_identity_credential.gcp : name => c.credential_id }
}

# The federated credentials AWS-hosted servers sign in with, by name, and
# the one the server's own assertions match.
output "aws_federated_credentials" {
  value = merge(
    { for name, c in azuread_application_federated_identity_credential.aws : name => c.credential_id },
    { for c in azuread_application_federated_identity_credential.platform : "platform" => c.credential_id },
  )
}
