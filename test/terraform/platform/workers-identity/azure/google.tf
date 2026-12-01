# The Entra sign-in of an infraweave server hosted on Google Cloud: a
# federated identity credential on the lab's existing Entra application,
# the one the server creates Azure integrations' applications with,
# admits the server's Google service account by its unique ID, so the
# server signs in as that application with the account's ID token for
# api://AzureADTokenExchange and holds no client secret. It registers
# nothing new in the tenant's directory. Launchers need no credential
# here: a WORKER_IDENTITY integration's own application trusts the
# pool's service account when the integration is attached.
# ref: decision 0020 § "Hosting on Google Cloud"

resource "azuread_application_federated_identity_credential" "google" {
  for_each       = var.entra_application_object_id == null ? {} : var.google_service_accounts
  application_id = "/applications/${var.entra_application_object_id}"
  display_name   = "infraweave-gcp-${each.key}"
  description    = "The infraweave ${each.key} hosted on Google Cloud as the service account ${each.value}."
  issuer         = "https://accounts.google.com"
  subject        = each.value
  audiences      = ["api://AzureADTokenExchange"]
}
