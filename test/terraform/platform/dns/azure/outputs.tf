output "dns_zone" {
  description = "platform/azure's dns_zone."
  value = {
    name                = azurerm_dns_zone.lab.name
    resource_group_name = azurerm_dns_zone.lab.resource_group_name
  }
}

output "name_servers" {
  description = "dns/aws's child_zones entry for this zone."
  value       = azurerm_dns_zone.lab.name_servers
}
