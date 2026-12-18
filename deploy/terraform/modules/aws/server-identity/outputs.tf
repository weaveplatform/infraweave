# Per process mode: the role, and the issuer and subject that the
# operator application's federated credential and a Google Cloud
# workload identity provider name. The issuer is empty without
# outbound_web_identity, when the role signs no token of its own.
output "identities" {
  value = {
    for mode in var.process_modes : mode => {
      role_arn  = local.role_arns[mode]
      role_name = local.role_names[mode]
      issuer    = local.issuer
      subject   = local.role_arns[mode]
    }
  }
}
