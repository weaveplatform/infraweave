# What the acceptance runner and the worker roots attach with. Every
# endpoint is below server.public_url, whose managed certificate Container
# Apps issues from a public CA, so ca_certificate is null: clients trust it
# with their system roots, as they do the Blob Storage endpoint signed URLs
# point at.
output "platform" {
  value = {
    schema              = 1
    kind                = "platform"
    provider            = "azure"
    owner               = var.ownership.owner
    hosting_environment = var.ownership.hosting_environment
    expires_at          = var.ownership.expires_at
    cloud = {
      tenant_id           = data.azurerm_client_config.current.tenant_id
      subscription_id     = var.subscription_id
      location            = var.location
      resource_group_name = local.resource_group.name
    }
    public_url     = local.public_url
    ca_certificate = null
    # The issuer the run's organization signs in through, null without one.
    issuer = length(local.identity_provider) > 0 ? local.issuer : null
    endpoints = {
      api      = "${local.public_url}/api/v1"
      operator = "${local.public_url}/operator/v1"
      worker   = "${local.public_url}/worker/v1"
      state    = "${local.public_url}/state/v1"
    }
    # The app's own name under the environment's domain, which answers
    # before the custom domain's certificate is bound.
    default_fqdn = azurerm_container_app.platform.ingress[0].fqdn
    # The addresses the replicas reach GHCR and the VCS providers from,
    # for an allow list on their side.
    egress_ips = azurerm_container_app.platform.outbound_ip_addresses
    # The server's own app, which coverage collection restarts and whose
    # log it reads.
    service = azurerm_container_app.platform.id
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
      user   = local.app_identity.name
    }
    identity = {
      client_id    = local.app_identity.client_id
      principal_id = local.app_identity.principal_id
      tenant_id    = local.app_identity.tenant_id
    }
    log_analytics_workspace_id = azurerm_log_analytics_workspace.platform.workspace_id
  }

  # The origin serves HTTPS only once its certificate is bound.
  depends_on = [module.origin_platform, azurerm_container_app.dex]
}

# Every resource this root creates, and the zone it borrows, for cleanup's
# readback: an owned entry is absent once neither az resource list nor az
# group list, searching by the owner tag, returns an ID ending in its id.
# DNS records, role definitions and assignments, and the environment's
# infrastructure group carry no owner tag the search finds; the empty
# state is their evidence.
locals {
  owned = concat(
    [for a in azurerm_container_app.dex : { kind = "Microsoft.App/containerApps", id = a.id }],
    [for i in azurerm_user_assigned_identity.app : { kind = "Microsoft.ManagedIdentity/userAssignedIdentities", id = i.id }],
    [
      { kind = "Microsoft.Resources/resourceGroups", id = "/subscriptions/${var.subscription_id}/resourceGroups/${azurerm_container_app_environment.platform.infrastructure_resource_group_name}" },
      { kind = "Microsoft.Network/virtualNetworks", id = azurerm_virtual_network.platform.id },
      { kind = "Microsoft.Network/privateDnsZones", id = azurerm_private_dns_zone.postgres.id },
      { kind = "Microsoft.Network/privateDnsZones/virtualNetworkLinks", id = azurerm_private_dns_zone_virtual_network_link.postgres.id },
      { kind = "Microsoft.DBforPostgreSQL/flexibleServers", id = azurerm_postgresql_flexible_server.platform.id },
      { kind = "Microsoft.Storage/storageAccounts", id = azurerm_storage_account.platform.id },
      { kind = "Microsoft.KeyVault/vaults", id = azurerm_key_vault.platform.id },
      { kind = "Microsoft.OperationalInsights/workspaces", id = azurerm_log_analytics_workspace.platform.id },
      { kind = "Microsoft.App/managedEnvironments", id = azurerm_container_app_environment.platform.id },
      { kind = "Microsoft.App/containerApps", id = azurerm_container_app.platform.id },
    ],
  )
  origin_entries = flatten([for k in keys(local.origins) : [
    { kind = "Microsoft.App/managedEnvironments/managedCertificates", id = { platform = module.origin_platform.certificate_id }[k] },
    { kind = "Microsoft.Network/dnsZones/TXT", id = azurerm_dns_txt_record.verification[k].id },
    { kind = "Microsoft.Network/dnsZones/CNAME", id = azurerm_dns_cname_record.origin[k].id },
  ]])
  authorization = concat(
    [for d in azurerm_role_definition.app : { kind = "Microsoft.Authorization/roleDefinitions", id = d.role_definition_resource_id }],
    [for a in concat(values(azurerm_role_assignment.app), [azurerm_role_assignment.delegator, azurerm_role_assignment.caller], azurerm_role_assignment.coverage) :
      { kind = "Microsoft.Authorization/roleAssignments", id = a.id }
    ],
  )
}

output "inventory" {
  value = concat(
    [for e in concat(local.owned, local.origin_entries, local.authorization) : merge(e, {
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
    [{
      kind      = "Microsoft.Network/dnsZones"
      id        = data.azurerm_dns_zone.lab.id
      scope     = "/subscriptions/${var.subscription_id}"
      owned     = false
      owner     = var.ownership.owner
      lifecycle = "external"
    }],
    [for i in data.azurerm_user_assigned_identity.app : {
      kind      = "Microsoft.ManagedIdentity/userAssignedIdentities"
      id        = i.id
      scope     = "/subscriptions/${var.subscription_id}"
      owned     = false
      owner     = var.ownership.owner
      lifecycle = "external"
    }],
  )
}
