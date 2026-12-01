# The infrastructure half of AKS worker hosting: an AKS cluster with Entra
# ID authentication and Azure RBAC alone, its network and its two managed
# identities in create mode, or a verified readback of an explicit existing
# cluster, which creates nothing. Kubernetes is not touched here, so the
# deployment module's providers initialize only once the cluster's API
# server exists.
#
# Everything lands in cloud.identifiers.resource_group_name, the one group
# the workers identity may change; AKS itself creates and deletes the
# cluster's node resource group.

data "azurerm_client_config" "current" {}

data "azurerm_resource_group" "workers" {
  name = var.cloud.identifiers.resource_group_name

  lifecycle {
    postcondition {
      condition     = data.azurerm_client_config.current.tenant_id == var.cloud.identifiers.tenant_id && data.azurerm_client_config.current.subscription_id == var.cloud.identifiers.subscription_id
      error_message = "The caller's credentials resolve to a tenant or subscription other than cloud.identifiers."
    }
    postcondition {
      condition     = self.location == var.cloud.identifiers.location
      error_message = "cloud.identifiers.resource_group_name is not in cloud.identifiers.location."
    }
  }
}

locals {
  create   = var.cluster.mode == "create"
  location = var.cloud.identifiers.location
  group    = data.azurerm_resource_group.workers.name
  # azurerm has no provider-wide default tags, so each resource takes
  # these: the ownership labels the coordinator's tag search reads back,
  # and the owner's expiry.
  tags = merge(var.ownership.labels, { "io.infraweave.lab.expires-at" = var.ownership.expires_at })
  # The system and user pools' nodes run Azure Linux, which AKS patches
  # through node image upgrades.
  os_sku = "AzureLinux"
  zones  = length(var.node_pools.zones) > 0 ? var.node_pools.zones : null
  # AKS takes no allow list for an open endpoint; 0.0.0.0/0 is stated as
  # the absence of one, and Entra ID still authenticates every request.
  authorized_ranges = var.network.api_access.private || contains(var.network.api_access.authorized_cidrs, "0.0.0.0/0") ? [] : var.network.api_access.authorized_cidrs
}

# The control plane acts as its own identity, so it can join the node
# subnet and hand the kubelet identity to the nodes; the nodes pull images
# as the kubelet identity. Neither is a run credential: runs are
# provider-free, and no workload identity federation is created.
resource "azurerm_user_assigned_identity" "control_plane" {
  count               = local.create ? 1 : 0
  name                = "${var.cluster.name}-control-plane"
  resource_group_name = local.group
  location            = local.location
  tags                = local.tags
}

resource "azurerm_user_assigned_identity" "kubelet" {
  count               = local.create ? 1 : 0
  name                = "${var.cluster.name}-kubelet"
  resource_group_name = local.group
  location            = local.location
  tags                = local.tags
}

# The two assignments AKS requires of a user-assigned control plane
# identity with a custom kubelet identity and a bring-your-own subnet.
# ref: https://learn.microsoft.com/en-us/azure/aks/use-managed-identity#use-a-pre-created-kubelet-managed-identity
resource "azurerm_role_assignment" "kubelet_operator" {
  count                = local.create ? 1 : 0
  scope                = azurerm_user_assigned_identity.kubelet[0].id
  role_definition_name = "Managed Identity Operator"
  principal_id         = azurerm_user_assigned_identity.control_plane[0].principal_id
  principal_type       = "ServicePrincipal"
}

resource "azurerm_role_assignment" "subnet_network" {
  count                = local.create ? 1 : 0
  scope                = local.subnet_id
  role_definition_name = "Network Contributor"
  principal_id         = azurerm_user_assigned_identity.control_plane[0].principal_id
  principal_type       = "ServicePrincipal"
}

# Local accounts are off, so no certificate credential exists: Entra ID
# authenticates every Kubernetes request and Azure RBAC authorizes it. The
# API server reaches only the system pool's critical add-ons and the user
# pool; run_command is off, so nothing reaches a node outside Kubernetes.
resource "azurerm_kubernetes_cluster" "workers" {
  count               = local.create ? 1 : 0
  name                = var.cluster.name
  location            = local.location
  resource_group_name = local.group
  dns_prefix          = var.cluster.name
  kubernetes_version  = var.cluster.kubernetes_version
  sku_tier            = var.cluster.sku_tier
  node_resource_group = "${var.cluster.name}-nodes"
  tags                = local.tags

  local_account_disabled            = true
  role_based_access_control_enabled = true
  run_command_enabled               = false
  oidc_issuer_enabled               = true
  workload_identity_enabled         = true
  private_cluster_enabled           = var.network.api_access.private
  automatic_upgrade_channel         = "patch"
  node_os_upgrade_channel           = "NodeImage"

  azure_active_directory_role_based_access_control {
    tenant_id          = var.cloud.identifiers.tenant_id
    azure_rbac_enabled = true
  }

  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.control_plane[0].id]
  }

  kubelet_identity {
    client_id                 = azurerm_user_assigned_identity.kubelet[0].client_id
    object_id                 = azurerm_user_assigned_identity.kubelet[0].principal_id
    user_assigned_identity_id = azurerm_user_assigned_identity.kubelet[0].id
  }

  # Tainted CriticalAddonsOnly, so the controller and the runs schedule
  # onto the user pool alone.
  default_node_pool {
    name                         = "system"
    vm_size                      = var.node_pools.system.vm_size
    node_count                   = var.node_pools.system.node_count
    only_critical_addons_enabled = true
    orchestrator_version         = var.cluster.kubernetes_version
    os_sku                       = local.os_sku
    vnet_subnet_id               = local.subnet_id
    zones                        = local.zones
    temporary_name_for_rotation  = "systemnext"
    tags                         = local.tags

    upgrade_settings {
      max_surge = "10%"
    }
  }

  # Azure CNI Overlay gives Pods addresses outside the VNet, and Cilium
  # enforces the chart's NetworkPolicies.
  network_profile {
    network_plugin      = "azure"
    network_plugin_mode = "overlay"
    network_data_plane  = "cilium"
    network_policy      = "cilium"
    pod_cidr            = var.network.pod_cidr
    service_cidr        = var.network.service_cidr
    dns_service_ip      = cidrhost(var.network.service_cidr, 10)
    load_balancer_sku   = "standard"
    outbound_type       = local.outbound_type
  }

  dynamic "api_server_access_profile" {
    for_each = length(local.authorized_ranges) > 0 ? [1] : []
    content {
      authorized_ip_ranges = local.authorized_ranges
    }
  }

  # The user pool scales through the cluster autoscaler, not node
  # auto-provisioning, so its size and disk are the ones this module
  # declares.
  node_provisioning_profile {
    mode = "Manual"
  }

  lifecycle {
    precondition {
      condition     = var.network.mode == "create" || startswith(lower(var.network.existing.subnet_id), "${lower(var.network.existing.vnet_id)}/subnets/")
      error_message = "network.existing.subnet_id must be a subnet of network.existing.vnet_id."
    }
  }

  # The NAT gateway must route the subnet before nodes start, or they
  # cannot pull images; the role assignments before the cluster, or AKS
  # cannot use its identities.
  depends_on = [
    azurerm_role_assignment.kubelet_operator,
    azurerm_role_assignment.subnet_network,
    azurerm_subnet_nat_gateway_association.nodes,
  ]
}

resource "azurerm_kubernetes_cluster_node_pool" "workers" {
  count                 = local.create ? 1 : 0
  name                  = var.node_pools.workers.name
  kubernetes_cluster_id = azurerm_kubernetes_cluster.workers[0].id
  mode                  = "User"
  os_type               = "Linux"
  os_sku                = local.os_sku
  vm_size               = var.node_pools.workers.vm_size
  os_disk_size_gb       = var.node_pools.workers.os_disk_size_gb
  orchestrator_version  = var.cluster.kubernetes_version
  vnet_subnet_id        = local.subnet_id
  zones                 = local.zones
  auto_scaling_enabled  = true
  min_count             = var.node_pools.workers.min_count
  max_count             = var.node_pools.workers.max_count
  tags                  = local.tags

  upgrade_settings {
    max_surge = "10%"
  }
}

# The caller installs the deployment stage through Entra ID; with local
# accounts off this assignment is its only way into the cluster.
resource "azurerm_role_assignment" "caller_cluster_admin" {
  count                = local.create ? 1 : 0
  scope                = azurerm_kubernetes_cluster.workers[0].id
  role_definition_name = "Azure Kubernetes Service RBAC Cluster Admin"
  principal_id         = data.azurerm_client_config.current.object_id
  principal_type       = var.caller.principal_type
}

# Existing mode borrows the cluster and verifies the profile this module
# supports instead of assuming it.
data "azurerm_kubernetes_cluster" "existing" {
  count               = local.create ? 0 : 1
  name                = var.cluster.name
  resource_group_name = local.group

  lifecycle {
    postcondition {
      condition     = lower(self.id) == lower(var.cluster.existing_id)
      error_message = "The cluster named cluster.name is not cluster.existing_id."
    }
    postcondition {
      condition     = startswith(self.current_kubernetes_version, "${var.cluster.kubernetes_version}.")
      error_message = "The existing cluster does not run cluster.kubernetes_version."
    }
    postcondition {
      condition     = length(self.azure_active_directory_role_based_access_control) == 1 && self.azure_active_directory_role_based_access_control[0].azure_rbac_enabled
      error_message = "The existing cluster does not authorize through Entra ID and Azure RBAC, the only existing profile this module verifies."
    }
    postcondition {
      condition     = contains(["cilium", "azure", "calico"], self.network_profile[0].network_policy)
      error_message = "The existing cluster enforces no network policy."
    }
    postcondition {
      condition = anytrue([for p in self.agent_pool_profile :
        p.name == var.node_pools.workers.name && p.os_type == "Linux" && p.vm_size == var.node_pools.workers.vm_size
      ])
      error_message = "The existing cluster has no Linux node pool named node_pools.workers.name of node_pools.workers.vm_size."
    }
    postcondition {
      condition = var.network.mode == "existing" && anytrue([for p in self.agent_pool_profile :
        lower(coalesce(p.vnet_subnet_id, "-")) == lower(var.network.existing.subnet_id)
      ])
      error_message = "An existing cluster needs network.mode existing naming its own node subnet."
    }
  }
}

locals {
  id      = local.create ? azurerm_kubernetes_cluster.workers[0].id : data.azurerm_kubernetes_cluster.existing[0].id
  private = local.create ? azurerm_kubernetes_cluster.workers[0].private_cluster_enabled : data.azurerm_kubernetes_cluster.existing[0].private_cluster_enabled
  fqdn = local.create ? (
    local.private ? azurerm_kubernetes_cluster.workers[0].private_fqdn : azurerm_kubernetes_cluster.workers[0].fqdn
    ) : (
    local.private ? data.azurerm_kubernetes_cluster.existing[0].private_fqdn : data.azurerm_kubernetes_cluster.existing[0].fqdn
  )
  # The provider marks the whole user kubeconfig sensitive. Its CA
  # certificate is the API server's public trust anchor, which the cluster
  # output must carry.
  ca = nonsensitive(base64decode(local.create ?
    azurerm_kubernetes_cluster.workers[0].kube_config[0].cluster_ca_certificate :
  data.azurerm_kubernetes_cluster.existing[0].kube_config[0].cluster_ca_certificate))
  version         = local.create ? azurerm_kubernetes_cluster.workers[0].current_kubernetes_version : data.azurerm_kubernetes_cluster.existing[0].current_kubernetes_version
  oidc_issuer_url = local.create ? azurerm_kubernetes_cluster.workers[0].oidc_issuer_url : data.azurerm_kubernetes_cluster.existing[0].oidc_issuer_url
}
