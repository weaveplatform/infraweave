# The Entra operator application, from the product's
# azure/operator-application module: what the infraweave server of every
# hosting environment signs in to Entra ID as, through one federated
# identity credential per server identity, so none holds a client secret
# and the application owns every application Azure integrations create,
# whichever cloud hosts the server. Its service principal holds
# Microsoft Graph's Application.ReadWrite.OwnedBy, which admits only the
# applications it owns. Assigning an application permission needs a
# tenant administrator, as whom the maintainer applies this root. No
# credential admits a GitHub job: the cloud runs delete what integrations
# created through the server's API, never as the application's owner.
#
# Single tenant, and its access tokens are v2.0: the Google Cloud
# provider for the azure server and the AWS role for an Azure-hosted
# process trust the tenant's v2.0 issuer, which a v1.0 token does not
# name.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

module "operator_application" {
  source = "../../../../../deploy/terraform/modules/azure/operator-application"

  display_name = "infraweave lab operator"
  federated_credentials = merge(
    {
      "infraweave-azure-server" = {
        issuer  = local.server_identity.issuer
        subject = local.server_identity.subject
      }
    },
    local.aws_credentials,
    local.gcp_credentials,
    local.platform_credential,
  )
}

# The application, its service principal and its Graph app role outlive
# the move onto the module: a replaced application gets a new client ID,
# which every federated credential and trust that names it would lose.
moved {
  from = azuread_application.operator
  to   = module.operator_application.azuread_application.operator[0]
}

moved {
  from = azuread_service_principal.operator
  to   = module.operator_application.azuread_service_principal.operator[0]
}

moved {
  from = azuread_app_role_assignment.operator_owned_applications
  to   = module.operator_application.azuread_app_role_assignment.owned_applications[0]
}
