# The cluster stage's contract output, exactly the fields the lab
# coordinator's validate_cluster accepts: the AKS ARM ID as id, a bare
# HTTPS endpoint and its PEM trust anchor.
output "cluster" {
  value = {
    schema              = 1
    kind                = "worker-cluster"
    owner               = var.ownership.owner
    hosting_environment = var.ownership.hosting_environment
    provider            = "azure"
    id                  = local.id
    name                = var.cluster.name
    endpoint            = "https://${local.fqdn}:443"
    ca_certificate      = local.ca
    owned               = local.create
    inventory           = local.inventory
  }
}

output "kubernetes_version" {
  value = local.version
}

# The issuer a later workload identity federation trusts; nothing here
# federates with it.
output "oidc_issuer_url" {
  value = local.oidc_issuer_url
}

# The infrastructure identities, apart from the caller's: the contract
# records them separately from any run credential.
output "identities" {
  value = {
    caller_object_id = data.azurerm_client_config.current.object_id
    control_plane = local.create ? {
      id           = azurerm_user_assigned_identity.control_plane[0].id
      principal_id = azurerm_user_assigned_identity.control_plane[0].principal_id
    } : null
    kubelet = local.create ? {
      id           = azurerm_user_assigned_identity.kubelet[0].id
      principal_id = azurerm_user_assigned_identity.kubelet[0].principal_id
    } : null
  }
}

# Every resource this module creates or borrows, for cleanup's readback: an
# owned entry is absent once the owner tag search returns no ID ending in
# its id. The node resource group and its scale sets, disks and network
# interfaces are AKS's, deleted with the cluster; the tag search and the
# exact cluster lookup cover them.
locals {
  region = var.cloud.identifiers.location

  owned_entries = local.create ? concat(
    [
      { kind = "aks:cluster", id = local.id, scope = local.region },
      { kind = "aks:node-pool", id = azurerm_kubernetes_cluster_node_pool.workers[0].id, scope = local.region },
      { kind = "resources:group", id = azurerm_kubernetes_cluster.workers[0].node_resource_group_id, scope = local.region },
      { kind = "identity:user-assigned", id = azurerm_user_assigned_identity.control_plane[0].id, scope = local.region },
      { kind = "identity:user-assigned", id = azurerm_user_assigned_identity.kubelet[0].id, scope = local.region },
      { kind = "authorization:role-assignment", id = azurerm_role_assignment.kubelet_operator[0].id, scope = "subscription" },
      { kind = "authorization:role-assignment", id = azurerm_role_assignment.subnet_network[0].id, scope = "subscription" },
      { kind = "authorization:role-assignment", id = azurerm_role_assignment.caller_cluster_admin[0].id, scope = "subscription" },
    ],
    local.create_network ? [
      { kind = "network:virtual-network", id = azurerm_virtual_network.workers[0].id, scope = local.region },
      { kind = "network:subnet", id = azurerm_subnet.nodes[0].id, scope = local.region },
      { kind = "network:nat-gateway", id = azurerm_nat_gateway.workers[0].id, scope = local.region },
      { kind = "network:public-ip", id = azurerm_public_ip.nat[0].id, scope = local.region },
    ] : [],
  ) : []

  borrowed_entries = concat(
    [{ kind = "resources:group", id = data.azurerm_resource_group.workers.id, scope = local.region }],
    local.create ? [] : [{ kind = "aks:cluster", id = local.id, scope = local.region }],
    local.create_network ? [] : [
      { kind = "network:virtual-network", id = var.network.existing.vnet_id, scope = local.region },
      { kind = "network:subnet", id = var.network.existing.subnet_id, scope = local.region },
    ],
  )

  inventory = concat(
    [for e in local.owned_entries : merge(e, { owned = true, owner = var.ownership.owner, lifecycle = "cluster" })],
    [for e in local.borrowed_entries : merge(e, { owned = false, owner = var.ownership.owner, lifecycle = "external" })],
  )
}
