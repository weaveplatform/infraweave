# The cluster stage of the AKS worker hosting acceptance: the shared module
# from this checkout, which builds an AKS cluster, its network and its
# managed identities or reads back an explicit existing one.
module "cluster" {
  source = "../../../../../../deploy/terraform/modules/workers/azure/cluster"

  ownership  = var.ownership
  cloud      = var.cloud
  cluster    = var.cluster
  network    = var.network
  node_pools = var.node_pools
  caller     = var.caller
}
