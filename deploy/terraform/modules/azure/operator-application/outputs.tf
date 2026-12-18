# cloud.azure.tenant_id and cloud.azure.client_id of every server of the
# installation; the object ID addresses the application in Graph.
output "tenant_id" {
  value = data.azuread_client_config.current.tenant_id
}

output "client_id" {
  value = local.client_id
}

output "object_id" {
  value = local.object_id
}
