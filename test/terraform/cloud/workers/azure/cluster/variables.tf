variable "ownership" {
  description = "Supplied by the lab coordinator: owner, hosting_environment, RFC 3339 expires_at and the io.infraweave.lab.* labels."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })

  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", "") == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with the owner's value."
  }
}

variable "cloud" {
  description = "Supplied by the lab coordinator from the inputs file: the lab tenant, subscription, location and workers-identity/azure's resource group."
  type = object({
    provider = string
    identifiers = object({
      tenant_id           = string
      subscription_id     = string
      location            = string
      resource_group_name = string
    })
  })
}

variable "cluster" {
  description = "mode (create or existing), name, kubernetes_version, optional sku_tier and, in existing mode, existing_id, the cluster's ARM ID."
  type = object({
    mode               = string
    name               = string
    kubernetes_version = string
    existing_id        = optional(string)
    sku_tier           = optional(string, "Standard")
  })
}

variable "network" {
  description = "The create or existing network branch, the overlay's Pod and Service ranges and API access; see the module's variable."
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
}

variable "node_pools" {
  description = "The system pool and the autoscaling user pool; see the module's variable."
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
}

variable "caller" {
  description = "The signed-in principal's type: ServicePrincipal for the workers identity in CI, User for an operator."
  type = object({
    principal_type = string
  })
  default = { principal_type = "ServicePrincipal" }
}
