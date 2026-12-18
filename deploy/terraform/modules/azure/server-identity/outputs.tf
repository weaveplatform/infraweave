# Per process mode: the identity, and the issuer and subject that the
# operator application's federated credential and an AWS cross-cloud
# role name. Entra matches a subject exactly, and an object ID's subject
# is lower case.
output "identities" {
  value = {
    for mode in var.process_modes : mode => {
      id           = local.identity[mode].id
      client_id    = local.identity[mode].client_id
      principal_id = local.identity[mode].principal_id
      issuer       = "https://login.microsoftonline.com/${local.identity[mode].tenant_id}/v2.0"
      subject      = lower(local.identity[mode].principal_id)
    }
  }
}
