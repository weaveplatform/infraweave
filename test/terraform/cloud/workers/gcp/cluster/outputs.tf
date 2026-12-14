# The coordinator validates this output, completes a verified TLS handshake
# with its endpoint, and hands it to the deployment stage as cluster_stage.
# node_pool restates the applied pool in the keys the gcp adapter's
# DeclaredVCPUs reads, so the run's vCPUs are bounded before the cluster
# exists: the machine type, the zones its nodes run in and the maximum
# total node count.
output "cluster" {
  value = merge(module.cluster.cluster, {
    node_pool = {
      machine_type    = var.node_pool.machine_type
      node_locations  = var.node_pool.node_locations
      total_max_nodes = var.node_pool.total_max_nodes
    }
  })
}
