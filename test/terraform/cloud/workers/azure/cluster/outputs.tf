# The coordinator validates this output, completes a verified TLS handshake
# with its endpoint, and hands it to the deployment stage as cluster_stage.
# node_pools restates the applied pools in the keys the azure adapter's
# DeclaredVCPUs reads, so the run's vCPUs are bounded before the cluster
# exists: the system pool's node count and the workers pool's maximum.
output "cluster" {
  value = merge(module.cluster.cluster, {
    node_pools = {
      system = {
        vm_size    = var.node_pools.system.vm_size
        node_count = var.node_pools.system.node_count
      }
      workers = {
        vm_size   = var.node_pools.workers.vm_size
        max_count = var.node_pools.workers.max_count
      }
    }
  })
}
