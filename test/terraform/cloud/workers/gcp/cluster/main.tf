# The cluster stage of the GKE worker hosting acceptance: the shared module
# from this checkout, which builds a regional GKE Standard cluster, its node
# pool and its network or reads back an explicit existing one.
module "cluster" {
  source = "../../../../../../deploy/terraform/modules/workers/google/cluster"

  ownership = var.ownership
  cloud     = var.cloud
  cluster   = var.cluster
  network   = var.network
  node_pool = var.node_pool
}
