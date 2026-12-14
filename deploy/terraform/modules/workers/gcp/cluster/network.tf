# The create branch's network: a custom-mode VPC with one regional
# subnetwork for the nodes, its Pod and Service secondary ranges, Private
# Google Access, and a Cloud Router whose Cloud NAT is the private nodes'
# only way out. Nothing reaches the nodes from outside; GKE adds the
# firewall rules the control plane needs itself.
#
# Networks, subnetworks and routers take no labels, so each is named after
# the cluster and cleanup reads it back by its recorded ID.

locals {
  create_network = var.network.mode == "create"
}

resource "google_compute_network" "workers" {
  count                   = local.create_network ? 1 : 0
  project                 = local.project
  name                    = var.cluster.name
  auto_create_subnetworks = false
  routing_mode            = "REGIONAL"
}

resource "google_compute_subnetwork" "workers" {
  count                    = local.create_network ? 1 : 0
  project                  = local.project
  name                     = var.cluster.name
  region                   = local.region
  network                  = google_compute_network.workers[0].id
  ip_cidr_range            = var.network.create.subnet_cidr
  private_ip_google_access = true

  secondary_ip_range {
    range_name    = "pods"
    ip_cidr_range = var.network.create.pods_cidr
  }

  secondary_ip_range {
    range_name    = "services"
    ip_cidr_range = var.network.create.services_cidr
  }
}

resource "google_compute_router" "workers" {
  count   = local.create_network ? 1 : 0
  project = local.project
  name    = var.cluster.name
  region  = local.region
  network = google_compute_network.workers[0].id
}

resource "google_compute_router_nat" "workers" {
  count                              = local.create_network ? 1 : 0
  project                            = local.project
  name                               = "${var.cluster.name}-nat"
  router                             = google_compute_router.workers[0].name
  region                             = local.region
  nat_ip_allocate_option             = "AUTO_ONLY"
  source_subnetwork_ip_ranges_to_nat = "LIST_OF_SUBNETWORKS"

  subnetwork {
    name                    = google_compute_subnetwork.workers[0].id
    source_ip_ranges_to_nat = ["ALL_IP_RANGES"]
  }

  log_config {
    enable = true
    filter = "ERRORS_ONLY"
  }
}

locals {
  network             = local.create_network ? google_compute_network.workers[0].id : var.network.existing.network
  subnetwork          = local.create_network ? google_compute_subnetwork.workers[0].id : var.network.existing.subnetwork
  pods_range_name     = local.create_network ? "pods" : var.network.existing.pods_range_name
  services_range_name = local.create_network ? "services" : var.network.existing.services_range_name
}
