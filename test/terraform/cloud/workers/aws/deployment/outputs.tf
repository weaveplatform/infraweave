# The coordinator validates this output against the inputs and the cluster
# stage, then writes its workers entry into the deployment manifest.
output "hosting" {
  value = module.workers.hosting
}
