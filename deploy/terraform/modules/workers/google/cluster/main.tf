# The infrastructure half of GKE worker hosting: a regional GKE Standard
# cluster with one explicit node pool and, optionally, its network in
# create mode, or a verified readback of an explicit existing cluster,
# which creates nothing. Kubernetes is not touched here, so the deployment
# module's providers initialize only once the cluster's endpoint exists.
#
# The nodes run as the node service account workers-identity/google makes,
# which the caller may act as and which holds only the default node role;
# this module creates no service account and grants no IAM role.

data "google_project" "current" {
  project_id = var.cloud.identifiers.project_id
}

locals {
  create  = var.cluster.mode == "create"
  project = var.cloud.identifiers.project_id
  region  = var.cloud.identifiers.location

  # Google label keys and values admit only lowercase letters, digits,
  # underscores and hyphens, up to 63 characters, so
  # io.infraweave.lab.owner is io_infraweave_lab_owner here, which the
  # cleanup's asset search queries.
  labels = merge(
    {
      for k, v in var.ownership.labels :
      substr(replace(lower(k), "/[^a-z0-9_-]/", "_"), 0, 63) => substr(replace(lower(v), "/[^a-z0-9_-]/", "_"), 0, 63)
    },
    {
      io_infraweave_lab_owner      = var.ownership.owner
      io_infraweave_lab_expires_at = substr(replace(lower(var.ownership.expires_at), "/[^a-z0-9_-]/", "_"), 0, 63)
    },
  )
}

# The newest patch of the requested minor the region offers; the release
# channel upgrades from there.
data "google_container_engine_versions" "region" {
  count          = local.create ? 1 : 0
  project        = local.project
  location       = local.region
  version_prefix = "${var.cluster.kubernetes_version}."

  lifecycle {
    postcondition {
      condition     = self.latest_master_version != null && self.latest_master_version != ""
      error_message = "The region offers no GKE version of cluster.kubernetes_version."
    }
  }
}

# Private nodes with no external address, Workload Identity Federation for
# GKE, which also stops Pods reading the node service account's token from
# the metadata server, GKE Dataplane V2 for network policy, shielded
# nodes, and no anonymous or insecurely bound access to the API server.
resource "google_container_cluster" "workers" {
  count              = local.create ? 1 : 0
  project            = local.project
  name               = var.cluster.name
  location           = local.region
  min_master_version = data.google_container_engine_versions.region[0].latest_master_version
  resource_labels    = local.labels

  deletion_protection = false

  # With no initial_node_count, node_config or node_pool here, GKE creates
  # the cluster without a default node pool; the explicit pool below is
  # its only one.

  network         = local.network
  subnetwork      = local.subnetwork
  networking_mode = "VPC_NATIVE"
  ip_allocation_policy {
    cluster_secondary_range_name  = local.pods_range_name
    services_secondary_range_name = local.services_range_name
  }
  datapath_provider = "ADVANCED_DATAPATH"

  private_cluster_config {
    enable_private_nodes    = true
    enable_private_endpoint = var.network.api_access.private
  }

  master_authorized_networks_config {
    gcp_public_cidrs_access_enabled = false
    dynamic "cidr_blocks" {
      for_each = var.network.api_access.authorized_cidrs
      content {
        cidr_block   = cidr_blocks.value
        display_name = "authorized ${cidr_blocks.key}"
      }
    }
  }

  release_channel {
    channel = var.cluster.release_channel
  }

  workload_identity_config {
    workload_pool = "${local.project}.svc.id.goog"
  }

  enable_shielded_nodes = true
  enable_legacy_abac    = false

  master_auth {
    client_certificate_config {
      issue_client_certificate = false
    }
  }

  anonymous_authentication_config {
    mode = "LIMITED"
  }

  rbac_binding_config {
    enable_insecure_binding_system_unauthenticated = false
    enable_insecure_binding_system_authenticated   = false
  }

  lifecycle {
    precondition {
      condition     = data.google_project.current.number == var.cloud.identifiers.project_number
      error_message = "cloud.identifiers.project_id does not have cloud.identifiers.project_number."
    }
    postcondition {
      condition     = startswith(self.master_version, "${var.cluster.kubernetes_version}.")
      error_message = "The cluster does not run cluster.kubernetes_version."
    }
  }

  # The NAT must exist before nodes start, or private nodes cannot pull
  # their images.
  depends_on = [google_compute_router_nat.workers]
}

# The pool the controller and every run Pod are scheduled on. GKE's
# autoscaler adds nodes for pending runs up to total_max_nodes and removes
# idle ones down to total_min_nodes; auto-repair and auto-upgrade follow
# the release channel.
resource "google_container_node_pool" "workers" {
  count          = local.create ? 1 : 0
  project        = local.project
  name           = var.node_pool.name
  location       = local.region
  cluster        = google_container_cluster.workers[0].name
  node_locations = var.node_pool.node_locations

  autoscaling {
    total_min_node_count = var.node_pool.total_min_nodes
    total_max_node_count = var.node_pool.total_max_nodes
    location_policy      = "BALANCED"
  }

  management {
    auto_repair  = true
    auto_upgrade = true
  }

  node_config {
    machine_type    = var.node_pool.machine_type
    disk_type       = var.node_pool.disk_type
    disk_size_gb    = var.node_pool.disk_size_gb
    image_type      = "COS_CONTAINERD"
    service_account = var.node_pool.service_account
    # Access is limited by the service account's IAM roles, not by
    # scopes, as Google recommends.
    oauth_scopes    = ["https://www.googleapis.com/auth/cloud-platform"]
    resource_labels = local.labels
    metadata = {
      disable-legacy-endpoints = "true"
    }

    shielded_instance_config {
      enable_secure_boot          = true
      enable_integrity_monitoring = true
    }

    workload_metadata_config {
      mode = "GKE_METADATA"
    }
  }
}

# Existing mode borrows the cluster and verifies the profile this module
# supports instead of assuming it.
data "google_container_cluster" "existing" {
  count    = local.create ? 0 : 1
  project  = local.project
  name     = var.cluster.name
  location = local.region

  lifecycle {
    precondition {
      condition     = data.google_project.current.number == var.cloud.identifiers.project_number
      error_message = "cloud.identifiers.project_id does not have cloud.identifiers.project_number."
    }
    postcondition {
      condition     = self.id == var.cluster.existing_id
      error_message = "The cluster named cluster.name is not cluster.existing_id."
    }
    postcondition {
      condition     = self.endpoint != "" && startswith(self.master_version, "${var.cluster.kubernetes_version}.")
      error_message = "The existing cluster has no endpoint or does not run cluster.kubernetes_version."
    }
    postcondition {
      condition     = !self.enable_autopilot && length(self.private_cluster_config) == 1 && self.private_cluster_config[0].enable_private_nodes
      error_message = "The existing cluster is not GKE Standard with private nodes, the only existing profile this module verifies."
    }
    postcondition {
      condition     = length(self.workload_identity_config) == 1 && self.workload_identity_config[0].workload_pool == "${local.project}.svc.id.goog"
      error_message = "The existing cluster does not have Workload Identity Federation for GKE enabled."
    }
    postcondition {
      condition = var.network.mode == "existing" && (
        basename(self.network) == basename(var.network.existing.network) &&
        basename(self.subnetwork) == basename(var.network.existing.subnetwork)
      )
      error_message = "An existing cluster needs network.mode existing naming its own network and subnetwork."
    }
    postcondition {
      condition = length([
        for pool in self.node_pool : pool if pool.name == var.node_pool.name &&
        pool.node_config[0].machine_type == var.node_pool.machine_type &&
        pool.node_config[0].disk_type == var.node_pool.disk_type &&
        pool.node_config[0].disk_size_gb == var.node_pool.disk_size_gb &&
        pool.node_config[0].workload_metadata_config[0].mode == "GKE_METADATA"
      ]) == 1
      error_message = "The existing cluster has no node pool of node_pool's name, machine type and disk with the GKE metadata server."
    }
  }
}

locals {
  id        = local.create ? google_container_cluster.workers[0].id : data.google_container_cluster.existing[0].id
  endpoint  = local.create ? google_container_cluster.workers[0].endpoint : data.google_container_cluster.existing[0].endpoint
  ca        = local.create ? google_container_cluster.workers[0].master_auth[0].cluster_ca_certificate : data.google_container_cluster.existing[0].master_auth[0].cluster_ca_certificate
  version   = local.create ? google_container_cluster.workers[0].master_version : data.google_container_cluster.existing[0].master_version
  node_pool = local.create ? google_container_node_pool.workers[0].name : var.node_pool.name
}
