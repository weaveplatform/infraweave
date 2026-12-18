# The module against a mock azuread provider: nothing is read from or
# written to a tenant.

mock_provider "azuread" {
  mock_data "azuread_client_config" {
    defaults = {
      tenant_id = "00000000-0000-0000-0000-00000000000a"
    }
  }
  mock_data "azuread_service_principal" {
    defaults = {
      object_id = "00000000-0000-0000-0000-0000000000f0"
      app_role_ids = {
        "Application.ReadWrite.OwnedBy" = "18a4783c-866b-4cc7-a460-3d5e5662c884"
        "Application.ReadWrite.All"     = "1bfefb4e-e0b5-418b-a88f-73c46d2cc8e9"
      }
    }
  }
  mock_resource "azuread_application" {
    defaults = {
      client_id = "00000000-0000-0000-0000-0000000000c1"
      object_id = "00000000-0000-0000-0000-0000000000d1"
    }
  }
  mock_resource "azuread_service_principal" {
    defaults = {
      object_id = "00000000-0000-0000-0000-0000000000e1"
    }
  }
}

variables {
  federated_credentials = {
    "aws-serve" = {
      issuer  = "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws"
      subject = "arn:aws:iam::111111111111:role/infraweave-serve"
    }
    "azure-serve" = {
      issuer  = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
      subject = "00000000-0000-0000-0000-0000000000b1"
    }
    "gcp-serve" = {
      issuer  = "https://accounts.google.com"
      subject = "100000000000000000001"
    }
  }
}

run "creates_one_credential_per_server_identity" {
  command = apply

  assert {
    condition     = toset(keys(azuread_application_federated_identity_credential.server)) == toset(["aws-serve", "azure-serve", "gcp-serve"])
    error_message = "The module creates one federated credential per server identity."
  }
  assert {
    condition = alltrue([
      for name, c in azuread_application_federated_identity_credential.server :
      c.application_id == "/applications/00000000-0000-0000-0000-0000000000d1"
      && c.issuer == var.federated_credentials[name].issuer
      && c.subject == var.federated_credentials[name].subject
      && toset(c.audiences) == toset(["api://AzureADTokenExchange"])
    ])
    error_message = "Each credential trusts exactly its server identity's issuer and subject for Entra's token exchange, on the operator application."
  }
  assert {
    condition     = azuread_application.operator[0].sign_in_audience == "AzureADMyOrg" && azuread_application.operator[0].api[0].requested_access_token_version == 2
    error_message = "The operator application is single tenant and asks for v2.0 access tokens."
  }
  assert {
    condition = (
      output.tenant_id == "00000000-0000-0000-0000-00000000000a"
      && output.client_id == "00000000-0000-0000-0000-0000000000c1"
      && output.object_id == "00000000-0000-0000-0000-0000000000d1"
    )
    error_message = "The module outputs the tenant and the application's IDs, the cloud.azure values."
  }
}

run "takes_an_existing_application_and_creates_only_credentials" {
  command = apply

  variables {
    existing = {
      client_id = "00000000-0000-0000-0000-0000000000c9"
      object_id = "00000000-0000-0000-0000-0000000000d9"
    }
  }

  assert {
    condition = (
      length(azuread_application.operator) == 0
      && length(azuread_service_principal.operator) == 0
      && length(azuread_app_role_assignment.owned_applications) == 0
      && length(data.azuread_service_principal.graph) == 0
    )
    error_message = "Given an application, the module creates no application, service principal or app role assignment."
  }
  assert {
    condition     = alltrue([for c in azuread_application_federated_identity_credential.server : c.application_id == "/applications/00000000-0000-0000-0000-0000000000d9"])
    error_message = "The credentials go on the given application."
  }
  assert {
    condition     = output.client_id == "00000000-0000-0000-0000-0000000000c9" && output.object_id == "00000000-0000-0000-0000-0000000000d9"
    error_message = "The module outputs the given application's IDs."
  }
}

run "grants_only_application_readwrite_ownedby" {
  command = apply

  assert {
    condition     = length(azuread_app_role_assignment.owned_applications) == 1
    error_message = "The operator application holds one app role assignment."
  }
  assert {
    condition = (
      azuread_app_role_assignment.owned_applications[0].app_role_id == "18a4783c-866b-4cc7-a460-3d5e5662c884"
      && azuread_app_role_assignment.owned_applications[0].resource_object_id == "00000000-0000-0000-0000-0000000000f0"
      && azuread_app_role_assignment.owned_applications[0].principal_object_id == "00000000-0000-0000-0000-0000000000e1"
    )
    error_message = "The assignment is Microsoft Graph's Application.ReadWrite.OwnedBy, to the operator application's service principal."
  }
  assert {
    condition     = length(azuread_application.operator[0].required_resource_access) == 0
    error_message = "The application asks for no other permission."
  }
}

run "refuses_more_than_twenty_credentials" {
  command = plan

  variables {
    federated_credentials = { for i in range(21) : "server-${i}" => { issuer = "https://accounts.google.com", subject = "${i}" } }
  }

  expect_failures = [var.federated_credentials]
}
