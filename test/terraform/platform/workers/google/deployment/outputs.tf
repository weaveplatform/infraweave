# The coordinator validates this output against the inputs and the cluster
# stage, then writes it into workers.json.
output "hosting" {
  value = module.workers.hosting
}

# Each node's zone, machine type and allocatable resources at install time,
# which the batch's private record keeps beside the configured run budget.
output "node_capacity" {
  value = module.workers.node_capacity
}
