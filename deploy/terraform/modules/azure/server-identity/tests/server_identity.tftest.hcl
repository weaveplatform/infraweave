# The module against a mock azurerm provider: nothing is read from or
# written to a subscription. The module requires no other provider, so
# it declares no Microsoft Graph grant: azuread is the only provider that
# could make one, and the mock here is the only provider the tests
# configure.

mock_provider "azurerm" {
  mock_data "azurerm_client_config" {
    defaults = { tenant_id = "00000000-0000-0000-0000-00000000000a" }
  }
  mock_resource "azurerm_user_assigned_identity" {
    defaults = {
      id           = "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/infraweave/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-mode"
      principal_id = "0000000A-0000-0000-0000-0000000000B1"
      tenant_id    = "00000000-0000-0000-0000-00000000000a"
    }
  }
  mock_data "azurerm_user_assigned_identity" {
    defaults = {
      principal_id = "00000000-0000-0000-0000-0000000000b9"
      client_id    = "00000000-0000-0000-0000-0000000000c9"
      tenant_id    = "00000000-0000-0000-0000-00000000000a"
    }
  }
}

variables {
  name_prefix    = "infraweave-"
  resource_group = "infraweave"
  location       = "swedencentral"
}

run "creates_one_identity_per_process_mode" {
  command = apply

  assert {
    condition     = toset(keys(azurerm_user_assigned_identity.this)) == toset(["serve", "scheduler"])
    error_message = "The module creates an identity for each default process mode and no other."
  }
  assert {
    condition     = azurerm_user_assigned_identity.this["serve"].name == "infraweave-serve" && azurerm_user_assigned_identity.this["serve"].resource_group_name == "infraweave"
    error_message = "Each identity's name is name_prefix followed by its process mode, in resource_group."
  }
  assert {
    condition     = length(data.azurerm_user_assigned_identity.taken) == 0
    error_message = "Creating identities reads none."
  }
}

run "takes_existing_identities_and_creates_none" {
  command = apply

  variables {
    identities = {
      serve     = "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/platform/providers/Microsoft.ManagedIdentity/userAssignedIdentities/existing-serve"
      scheduler = "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/platform/providers/Microsoft.ManagedIdentity/userAssignedIdentities/existing-scheduler"
    }
  }

  assert {
    condition     = length(azurerm_user_assigned_identity.this) == 0
    error_message = "Given identities, the module creates none."
  }
  assert {
    condition     = data.azurerm_user_assigned_identity.taken["serve"].name == "existing-serve" && data.azurerm_user_assigned_identity.taken["serve"].resource_group_name == "platform"
    error_message = "A given identity is read by the name and resource group of its ID."
  }
  assert {
    condition     = output.identities.scheduler.principal_id == "00000000-0000-0000-0000-0000000000b9"
    error_message = "The output names the given identity."
  }
}

run "refuses_identities_for_other_process_modes" {
  command = plan

  variables {
    identities = {
      serve = "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/platform/providers/Microsoft.ManagedIdentity/userAssignedIdentities/existing-serve"
    }
  }

  expect_failures = [var.identities]
}

run "grants_only_the_integration_grants" {
  command = apply

  variables {
    kubernetes_subjects = {
      serve = {
        issuer  = "https://swedencentral.oic.prod-aks.azure.com/00000000-0000-0000-0000-00000000000a/00000000-0000-0000-0000-0000000000d1/"
        subject = "system:serviceaccount:infraweave:infraweave-serve"
      }
    }
  }

  assert {
    condition     = keys(azurerm_federated_identity_credential.kubernetes) == ["serve"]
    error_message = "Each Kubernetes subject is one federated credential, and nothing else is granted."
  }
  assert {
    condition = (
      azurerm_federated_identity_credential.kubernetes["serve"].user_assigned_identity_id == azurerm_user_assigned_identity.this["serve"].id
      && azurerm_federated_identity_credential.kubernetes["serve"].subject == "system:serviceaccount:infraweave:infraweave-serve"
      && toset(azurerm_federated_identity_credential.kubernetes["serve"].audience) == toset(["api://AzureADTokenExchange"])
    )
    error_message = "The credential lets exactly its service account sign in as its process mode's identity."
  }
}

run "outputs_issuer_and_subject" {
  command = apply

  assert {
    condition     = alltrue([for id in output.identities : id.issuer == "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"])
    error_message = "The issuer is the identity's tenant's v2.0 issuer."
  }
  assert {
    condition     = alltrue([for id in output.identities : id.subject == "0000000a-0000-0000-0000-0000000000b1"])
    error_message = "The subject is the identity's object ID in lower case, as Entra matches it."
  }
}
