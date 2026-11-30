output "zone_id" {
  description = "platform/aws's route53_zone_id."
  value       = aws_route53_zone.lab.zone_id
}

output "name_servers" {
  description = "The name servers the registrar delegates domain to."
  value       = aws_route53_zone.lab.name_servers
}
