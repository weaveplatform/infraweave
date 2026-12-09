# The cluster stage's contract output, exactly the fields the lab
# coordinator's validate_cluster accepts: the GKE resource ID as id, a bare
# HTTPS endpoint and its PEM trust anchor.
output "cluster" {
  value = {
    schema              = 1
    kind                = "worker-cluster"
    owner               = var.ownership.owner
    hosting_environment = var.ownership.hosting_environment
    provider            = "google"
    id                  = local.id
    name                = var.cluster.name
    endpoint            = "https://${local.endpoint}"
    ca_certificate      = base64decode(local.ca)
    owned               = local.create
    inventory           = local.inventory
  }
}

output "kubernetes_version" {
  value = local.version
}

output "node_pool" {
  value = local.node_pool
}

# Every resource this module creates or borrows, for cleanup's readback.
# The cluster and its nodes' instances and disks carry the owner label the
# asset search reads; the node pool, network, subnetwork and router carry
# no label, so the coordinator describes each by this ID. The NAT lives in
# its router, and GKE's own firewall rules and instance groups go with the
# cluster.
locals {
  pool_id = "${local.id}/nodePools/${local.node_pool}"

  owned_entries = local.create ? concat(
    [
      { kind = "container:cluster", id = local.id, scope = local.region },
      { kind = "container:node-pool", id = local.pool_id, scope = local.region },
    ],
    local.create_network ? [
      { kind = "compute:network", id = google_compute_network.workers[0].id, scope = "global" },
      { kind = "compute:subnetwork", id = google_compute_subnetwork.workers[0].id, scope = local.region },
      { kind = "compute:router", id = "projects/${local.project}/regions/${local.region}/routers/${google_compute_router.workers[0].name}", scope = local.region },
    ] : [],
  ) : []

  borrowed_entries = concat(
    local.create ? [] : [
      { kind = "container:cluster", id = local.id, scope = local.region },
      { kind = "container:node-pool", id = local.pool_id, scope = local.region },
    ],
    local.create_network ? [] : [
      { kind = "compute:network", id = var.network.existing.network, scope = "global" },
      { kind = "compute:subnetwork", id = var.network.existing.subnetwork, scope = local.region },
    ],
    [{ kind = "iam:service-account", id = "projects/${local.project}/serviceAccounts/${var.node_pool.service_account}", scope = "global" }],
  )

  inventory = concat(
    [for e in local.owned_entries : merge(e, { owned = true, owner = var.ownership.owner, lifecycle = "cluster" })],
    [for e in local.borrowed_entries : merge(e, { owned = false, owner = var.ownership.owner, lifecycle = "external" })],
  )
}
