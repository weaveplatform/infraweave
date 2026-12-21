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
  description = "Supplied by the lab coordinator from the inputs file: the lab project, its number and the region."
  type = object({
    provider    = string
    identifiers = object({ project_id = string, project_number = string, location = string })
  })
}

variable "cluster" {
  description = "mode (create or existing), name, kubernetes_version, the release_channel and, in existing mode, existing_id, the cluster's resource ID."
  type = object({
    mode               = string
    name               = string
    kubernetes_version = string
    release_channel    = optional(string, "REGULAR")
    existing_id        = optional(string)
  })
}

variable "network" {
  description = "The create or existing network branch and API access; see the module's variable."
  type = object({
    mode = string
    create = optional(object({
      subnet_cidr   = string
      pods_cidr     = string
      services_cidr = string
    }))
    existing = optional(object({
      network             = string
      subnetwork          = string
      pods_range_name     = string
      services_range_name = string
    }))
    api_access = object({
      private          = bool
      authorized_cidrs = list(string)
    })
  })
}

variable "node_pool" {
  description = "The node pool's name, its nodes' service account (workers-identity/gcp's node_service_account), machine type, disk, the region's three zones and autoscaling bounds; see the module's variable."
  type = object({
    name            = string
    service_account = string
    machine_type    = string
    disk_type       = string
    disk_size_gb    = number
    node_locations  = list(string)
    total_min_nodes = number
    total_max_nodes = number
  })

  # One zone that cannot supply machines leaves a pool of that zone alone
  # with no node and an instance group that never settles; across the
  # region's three zones the autoscaler places the nodes in the others.
  # The gcp adapter's preflight refuses fewer zones before anything is
  # applied.
  validation {
    condition     = length(distinct(var.node_pool.node_locations)) >= 3
    error_message = "node_pool.node_locations must list three distinct zones of the region."
  }
}
