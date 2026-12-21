variable "ownership" {
  description = "The lab owner, hosting_environment, RFC 3339 expiry and labels. Every resource that takes labels carries them, with the characters Google labels refuse turned into underscores; the owner names nothing here, so two owners never collide through it."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })

  # Google label values admit only lowercase letters, digits, underscores
  # and hyphens, and cleanup's asset search compares the owner exactly.
  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9_-]{0,62}$", var.ownership.owner))
    error_message = "ownership.owner must be 1 to 63 lowercase letters, digits, underscores or hyphens."
  }
}

variable "cloud" {
  description = "The explicit Google Cloud project and region the cluster lives in. The caller's provider must be pinned to the project; this module only checks."
  type = object({
    provider    = string
    identifiers = object({ project_id = string, project_number = string, location = string })
  })

  validation {
    condition     = var.cloud.provider == "gcp"
    error_message = "cloud.provider must be gcp."
  }
  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]$", var.cloud.identifiers.location))
    error_message = "cloud.identifiers.location must be a region, such as europe-north1: the cluster is regional."
  }
}

variable "cluster" {
  description = "create builds a regional GKE Standard cluster named name on release_channel; existing reads the cluster existing_id names back and creates nothing. kubernetes_version is the exact GKE minor either way."
  type = object({
    mode               = string
    name               = string
    kubernetes_version = string
    release_channel    = optional(string, "REGULAR")
    existing_id        = optional(string)
  })

  validation {
    condition     = contains(["create", "existing"], var.cluster.mode)
    error_message = "cluster.mode must be create or existing."
  }
  validation {
    # GKE caps cluster names at 40 characters; the network, subnetwork,
    # router and NAT append at most -nat.
    condition     = can(regex("^[a-z]([-a-z0-9]{0,38}[a-z0-9])?$", var.cluster.name))
    error_message = "cluster.name must be 1 to 40 lowercase letters, digits or hyphens, starting with a letter and ending with a letter or digit."
  }
  validation {
    condition     = (var.cluster.mode == "existing") == (var.cluster.existing_id != null)
    error_message = "cluster.existing_id is required for, and only for, existing mode."
  }
  validation {
    # From 1.36 GKE creates a cluster without a default node pool, so the
    # explicit pool is the only one that ever runs.
    condition     = can(regex("^1\\.[0-9]+$", var.cluster.kubernetes_version)) && tonumber(split(".", var.cluster.kubernetes_version)[1]) >= 36
    error_message = "cluster.kubernetes_version must be a GKE minor of 1.36 or later, such as 1.36."
  }
  validation {
    condition     = contains(["RAPID", "REGULAR", "STABLE"], var.cluster.release_channel)
    error_message = "cluster.release_channel must be RAPID, REGULAR or STABLE."
  }
}

variable "network" {
  description = "Exactly one of create (a VPC with one subnetwork of subnet_cidr, secondary ranges pods_cidr and services_cidr, and Cloud NAT) and existing (the network and subnetwork resource IDs and the names of the subnetwork's Pod and Service secondary ranges). api_access states who reaches the control plane's public endpoint, or private keeps only its private one."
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

  validation {
    condition = (
      contains(["create", "existing"], var.network.mode) &&
      (var.network.mode == "create") == (var.network.create != null) &&
      (var.network.mode == "existing") == (var.network.existing != null)
    )
    error_message = "network.mode must be create or existing, with exactly the matching branch set."
  }
  validation {
    condition = var.network.create == null || alltrue([
      for cidr in [var.network.create.subnet_cidr, var.network.create.pods_cidr, var.network.create.services_cidr] :
      can(cidrnetmask(cidr))
    ])
    error_message = "network.create needs IPv4 CIDRs for the subnetwork and its Pod and Service ranges."
  }
  validation {
    condition = var.network.existing == null || (
      can(regex("^projects/[^/]+/global/networks/[^/]+$", var.network.existing.network)) &&
      can(regex("^projects/[^/]+/regions/[^/]+/subnetworks/[^/]+$", var.network.existing.subnetwork))
    )
    error_message = "network.existing names its network and subnetwork by resource ID: projects/<project>/global/networks/<name> and projects/<project>/regions/<region>/subnetworks/<name>."
  }
  validation {
    condition     = length(var.network.api_access.authorized_cidrs) > 0 && alltrue([for cidr in var.network.api_access.authorized_cidrs : can(cidrnetmask(cidr))])
    error_message = "api_access needs explicit authorized_cidrs; none is inferred."
  }
}

variable "node_pool" {
  description = "The node pool the workers run on. Create mode builds it: machine_type, disk_type and disk_size_gb size each node, node_locations are the region's zones it spans, total_min_nodes and total_max_nodes bound its autoscaler across them, and service_account is the nodes' least-privilege identity (workers-identity/gcp's node_service_account). Existing mode verifies that the existing cluster holds a pool of this name, machine type and disk."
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

  validation {
    condition     = can(regex("^[a-z]([-a-z0-9]{0,38}[a-z0-9])?$", var.node_pool.name))
    error_message = "node_pool.name must be 1 to 40 lowercase letters, digits or hyphens, starting with a letter."
  }
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]@[a-z][a-z0-9-]{4,28}[a-z0-9]\\.iam\\.gserviceaccount\\.com$", var.node_pool.service_account))
    error_message = "node_pool.service_account must be a user-managed service account's email, never the Compute Engine default account, which holds Editor."
  }
  validation {
    condition     = contains(["pd-balanced", "pd-ssd"], var.node_pool.disk_type)
    error_message = "node_pool.disk_type must be pd-balanced or pd-ssd; pd-standard throttles a run's image pulls and workspace."
  }
  validation {
    # GKE keeps part of the boot disk for the system and the kubelet's
    # eviction threshold; at 100 GB a node still holds three 12 GiB runs
    # beside the controller. The deployment stage checks the nodes'
    # actual allocatable ephemeral storage.
    condition     = var.node_pool.disk_size_gb >= 100 && var.node_pool.disk_size_gb == floor(var.node_pool.disk_size_gb)
    error_message = "node_pool.disk_size_gb must be a whole number of at least 100."
  }
  validation {
    condition = (
      length(var.node_pool.node_locations) > 0 &&
      length(distinct(var.node_pool.node_locations)) == length(var.node_pool.node_locations) &&
      alltrue([for zone in var.node_pool.node_locations : startswith(zone, "${var.cloud.identifiers.location}-")])
    )
    error_message = "node_pool.node_locations must list distinct zones of cloud.identifiers.location."
  }
  validation {
    condition     = var.node_pool.total_min_nodes >= 1 && var.node_pool.total_max_nodes >= var.node_pool.total_min_nodes
    error_message = "node_pool needs total_min_nodes of at least 1, for the controller, and total_max_nodes no smaller."
  }
}
