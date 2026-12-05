# The app uses the HTTPS endpoint assigned by Container Apps.
output "platform" {
  value = {
    schema     = 1
    kind       = "platform"
    provider   = "azure"
    owner      = var.ownership.owner
    batch      = var.ownership.batch
    expires_at = var.ownership.expires_at
    cloud = {
      tenant_id           = data.azurerm_client_config.current.tenant_id
      subscription_id     = var.subscription_id
      location            = var.location
      resource_group_name = local.resource_group.name
    }
    public_url     = local.public_url
    ca_certificate = null
    endpoints = {
      api      = "${local.public_url}/api/v1"
      operator = "${local.public_url}/operator/v1"
      worker   = "${local.public_url}/worker/v1"
      state    = "${local.public_url}/state/v1"
    }
    # The addresses the replicas reach GHCR and the VCS providers from,
    # for an allow list on their side.
    egress_ips = azurerm_container_app.platform.outbound_ip_addresses
    storage = {
      account_url = azurerm_storage_account.platform.primary_blob_endpoint
      container   = azurerm_storage_container.platform.name
    }
    keys = {
      vault_url  = azurerm_key_vault.platform.vault_uri
      kek        = azurerm_key_vault_key.kek.versionless_id
      signing    = azurerm_key_vault_key.signing.id
      federation = azurerm_key_vault_key.federation.id
    }
    database = {
      server = azurerm_postgresql_flexible_server.platform.fqdn
      name   = azurerm_postgresql_flexible_server_database.infraweave.name
      user   = azurerm_user_assigned_identity.app.name
    }
    identity = {
      client_id    = azurerm_user_assigned_identity.app.client_id
      principal_id = azurerm_user_assigned_identity.app.principal_id
    }
    log_analytics_workspace_id = azurerm_log_analytics_workspace.platform.workspace_id
    # The HTTPS issuer exposed by the runner for onboarding.
    idp = { issuer = var.oidc_issuer }
  }

  precondition {
    condition     = local.public_url == "https://${azurerm_container_app.platform.ingress[0].fqdn}"
    error_message = "The Container Apps ingress FQDN must match the configured public URL."
  }
}

# Run-owned resources and the borrowed resource group for cleanup readback.
locals {
  owned = [
    { kind = "Microsoft.Resources/resourceGroups", id = "/subscriptions/${var.subscription_id}/resourceGroups/${azurerm_container_app_environment.platform.infrastructure_resource_group_name}" },
    { kind = "Microsoft.Network/virtualNetworks", id = azurerm_virtual_network.platform.id },
    { kind = "Microsoft.Network/privateDnsZones", id = azurerm_private_dns_zone.postgres.id },
    { kind = "Microsoft.Network/privateDnsZones/virtualNetworkLinks", id = azurerm_private_dns_zone_virtual_network_link.postgres.id },
    { kind = "Microsoft.ManagedIdentity/userAssignedIdentities", id = azurerm_user_assigned_identity.app.id },
    { kind = "Microsoft.DBforPostgreSQL/flexibleServers", id = azurerm_postgresql_flexible_server.platform.id },
    { kind = "Microsoft.Storage/storageAccounts", id = azurerm_storage_account.platform.id },
    { kind = "Microsoft.KeyVault/vaults", id = azurerm_key_vault.platform.id },
    { kind = "Microsoft.OperationalInsights/workspaces", id = azurerm_log_analytics_workspace.platform.id },
    { kind = "Microsoft.App/managedEnvironments", id = azurerm_container_app_environment.platform.id },
    { kind = "Microsoft.App/containerApps", id = azurerm_container_app.platform.id },
  ]
  authorization = concat(
    [for d in azurerm_role_definition.app : { kind = "Microsoft.Authorization/roleDefinitions", id = d.role_definition_resource_id }],
    [for a in concat(values(azurerm_role_assignment.app), [azurerm_role_assignment.delegator, azurerm_role_assignment.caller]) :
      { kind = "Microsoft.Authorization/roleAssignments", id = a.id }
    ],
  )
}

output "inventory" {
  value = concat(
    [for e in concat(local.owned, local.authorization) : merge(e, {
      scope     = "/subscriptions/${var.subscription_id}"
      owned     = true
      owner     = var.ownership.owner
      lifecycle = "deployment"
    })],
    [for g in azurerm_resource_group.platform : {
      kind      = "Microsoft.Resources/resourceGroups"
      id        = g.id
      scope     = "/subscriptions/${var.subscription_id}"
      owned     = true
      owner     = var.ownership.owner
      lifecycle = "deployment"
    }],
    [for g in data.azurerm_resource_group.existing : {
      kind      = "Microsoft.Resources/resourceGroups"
      id        = g.id
      scope     = "/subscriptions/${var.subscription_id}"
      owned     = false
      owner     = var.ownership.owner
      lifecycle = "external"
    }],
  )
}
