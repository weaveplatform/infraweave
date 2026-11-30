output "dns_managed_zone" {
  description = "platform/google's dns_managed_zone."
  value       = google_dns_managed_zone.lab.name
}

output "name_servers" {
  description = "dns/aws's child_zones entry for this zone."
  value       = google_dns_managed_zone.lab.name_servers
}
