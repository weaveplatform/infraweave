# The Entra sign-in of an infraweave server hosted on Google Cloud: a
# federated identity credential on operator.tf's operator application,
# the one the server creates Azure integrations' applications with,
# admits the server's Google service account by its unique ID, so the
# server signs in as that application with the account's ID token for
# api://AzureADTokenExchange and holds no client secret. Launchers need
# no credential here: a WORKER_IDENTITY integration's own application
# trusts the pool's service account when the integration is attached.
# ref: decision 0020 § "Hosting on Google Cloud"

locals {
  gcp_credentials = {
    for name, unique_id in var.gcp_service_accounts : "infraweave-gcp-${name}" => { issuer = "https://accounts.google.com", subject = unique_id }
  }
}

moved {
  from = azuread_application_federated_identity_credential.gcp["server"]
  to   = module.operator_application.azuread_application_federated_identity_credential.server["infraweave-gcp-server"]
}
