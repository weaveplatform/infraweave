# Per process mode: the service account, its IAM member, which
# integration-project grants in the integration project, and the issuer
# and subject that the operator application's federated credential and
# an AWS cross-cloud role name.
output "identities" {
  value = {
    for mode in var.process_modes : mode => {
      email     = local.account[mode].email
      member    = local.account[mode].member
      unique_id = local.account[mode].unique_id
      issuer    = "https://accounts.google.com"
      subject   = local.account[mode].unique_id
    }
  }
}
