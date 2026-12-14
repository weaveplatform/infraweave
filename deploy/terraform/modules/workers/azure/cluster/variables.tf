variable "ownership" {
  description = "The lab owner, hosting_environment, RFC 3339 expiry and labels. Every resource carries the labels and io.infraweave.lab.expires-at as tags; the owner names nothing here, so two owners never collide through it."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })
}

variable "cloud" {
  description = "The explicit Entra tenant, subscription, location and resource group the cluster lives in. The caller's provider must resolve to the tenant and subscription; this module only checks."
  type = object({
    provider = string
    identifiers = object({
      tenant_id           = string
      subscription_id     = string
      location            = string
      resource_group_name = string
    })
  })

  validation {
    condition     = var.cloud.provider == "azure"
    error_message = "cloud.provider must be azure."
  }
}

variable "cluster" {
  description = "create builds an AKS cluster named name in the resource group; existing reads the cluster existing_id names back and creates nothing. kubernetes_version is the exact AKS minor either way; sku_tier is the control plane's tier in create mode."
  type = object({
    mode               = string
    name               = string
    kubernetes_version = string
    existing_id        = optional(string)
    sku_tier           = optional(string, "Standard")
  })

  validation {
    condition     = contains(["create", "existing"], var.cluster.mode)
    error_message = "cluster.mode must be create or existing."
  }
  validation {
    # The node resource group appends -nodes, and the identities
    # -control-plane and -kubelet, inside their 90- and 128-character caps;
    # a DNS prefix takes at most 54.
    condition     = can(regex("^[a-z][a-z0-9-]{2,44}$", var.cluster.name))
    error_message = "cluster.name must be 3 to 45 lowercase letters, digits or hyphens, starting with a letter."
  }
  validation {
    condition     = (var.cluster.mode == "existing") == (var.cluster.existing_id != null)
    error_message = "cluster.existing_id is required for, and only for, existing mode."
  }
  validation {
    condition     = can(regex("^1\\.[0-9]+$", var.cluster.kubernetes_version))
    error_message = "cluster.kubernetes_version must be an AKS minor such as 1.35."
  }
  validation {
    condition     = contains(["Free", "Standard", "Premium"], var.cluster.sku_tier)
    error_message = "cluster.sku_tier must be Free, Standard or Premium."
  }
}

variable "network" {
  description = "Exactly one of create (a VNet of vnet_cidr whose node subnet leaves through one NAT gateway) and existing (a borrowed node subnet and its outbound type). pod_cidr and service_cidr are the Azure CNI Overlay ranges, outside the VNet. api_access states who reaches the API server: private makes it a private cluster, otherwise authorized_cidrs is its allow list."
  type = object({
    mode = string
    create = optional(object({
      vnet_cidr = string
    }))
    existing = optional(object({
      vnet_id       = string
      subnet_id     = string
      outbound_type = string
    }))
    pod_cidr     = string
    service_cidr = string
    api_access = object({
      private          = bool
      authorized_cidrs = list(string)
    })
  })

  validation {
    condition = (
      contains(["create", "existing"], var.network.mode) &&
      (var.network.mode == "create") == (var.network.create != null) &&
      (var.network.mode == "existing") == (var.network.existing != null)
    )
    error_message = "network.mode must be create or existing, with exactly the matching branch set."
  }
  validation {
    condition     = var.network.create == null || (can(cidrnetmask(var.network.create.vnet_cidr)) && tonumber(split("/", var.network.create.vnet_cidr)[1]) <= 24)
    error_message = "network.create needs a /24 or larger vnet_cidr."
  }
  validation {
    condition     = var.network.existing == null || contains(["loadBalancer", "userAssignedNATGateway", "userDefinedRouting"], var.network.existing.outbound_type)
    error_message = "network.existing.outbound_type must be loadBalancer, userAssignedNATGateway or userDefinedRouting."
  }
  validation {
    condition     = can(cidrnetmask(var.network.pod_cidr)) && can(cidrnetmask(var.network.service_cidr))
    error_message = "network.pod_cidr and network.service_cidr must be CIDR ranges."
  }
  validation {
    condition     = var.network.api_access.private || length(var.network.api_access.authorized_cidrs) > 0
    error_message = "A public API server needs explicit authorized_cidrs; none is inferred."
  }
}

variable "node_pools" {
  description = "The system pool, which runs only AKS's critical add-ons at a fixed node_count, and the autoscaling user pool named workers.name that the controller and the runs schedule onto, sized so each node's OS disk holds the runs' Pod-local storage. zones, when set, spreads both pools; existing mode verifies the user pool's name and size."
  type = object({
    system = object({
      vm_size    = string
      node_count = number
    })
    workers = object({
      name            = string
      vm_size         = string
      min_count       = number
      max_count       = number
      os_disk_size_gb = number
    })
    zones = optional(list(string), [])
  })

  validation {
    condition     = can(regex("^[a-z][a-z0-9]{0,11}$", var.node_pools.workers.name)) && var.node_pools.workers.name != "system"
    error_message = "node_pools.workers.name must be 1 to 12 lowercase letters or digits, starting with a letter, and not system."
  }
  validation {
    condition = (
      var.node_pools.system.node_count >= 1 &&
      var.node_pools.workers.min_count >= 0 &&
      var.node_pools.workers.max_count >= max(1, var.node_pools.workers.min_count) &&
      var.node_pools.workers.os_disk_size_gb >= 64
    )
    error_message = "node_pools needs at least one system node, 0 <= min_count <= max_count with max_count >= 1, and an OS disk of at least 64 GB."
  }
}

variable "caller" {
  description = "The kind of Entra principal Terraform signs in as: ServicePrincipal for a managed identity or application, User for an operator. In create mode it gets Azure Kubernetes Service RBAC Cluster Admin on the cluster, which the deployment stage installs with."
  type = object({
    principal_type = string
  })
  default = { principal_type = "ServicePrincipal" }

  validation {
    condition     = contains(["ServicePrincipal", "User"], var.caller.principal_type)
    error_message = "caller.principal_type must be ServicePrincipal or User."
  }
}
