# The launchers' identity on every AKS worker pool: one user-assigned
# identity that outlives every run, built as the product's azure worker
# pool launcher identity example builds a customer's, so the AWS role and
# the relying parties that trust it each name one principal ID. It holds
# no role assignment and no Microsoft Graph permission, and lives in the
# identity group, which no stage may change. Each worker deployment adds a
# federated identity credential for its cluster's OIDC issuer and its
# controller's service account, named for the run's owner, and its
# teardown removes it; the reaper removes one whose run is gone. No
# credential on it trusts GitHub.
#
# The CI identity may read the identity and write its federated
# credentials, and nothing else: it cannot delete, retag or reassign it.
# The role is defined for the identity group, as Azure recommends, and
# assigned on the identity alone.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

resource "azurerm_user_assigned_identity" "launcher" {
  name                = "infraweave-lab-launcher"
  resource_group_name = azurerm_resource_group.identity.name
  location            = azurerm_resource_group.identity.location
}

resource "azurerm_role_definition" "launcher_credentials" {
  name        = "infraweave workers launcher credentials"
  scope       = azurerm_resource_group.identity.id
  description = "Read the launchers' identity and write its federated identity credentials, one per worker deployment."

  permissions {
    actions = [
      "Microsoft.ManagedIdentity/userAssignedIdentities/read",
      "Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/read",
      "Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/write",
      "Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/delete",
    ]
  }

  assignable_scopes = [azurerm_resource_group.identity.id]
}

resource "azurerm_role_assignment" "launcher_credentials" {
  scope              = azurerm_user_assigned_identity.launcher.id
  role_definition_id = azurerm_role_definition.launcher_credentials.role_definition_resource_id
  principal_id       = azurerm_user_assigned_identity.ci.principal_id
  principal_type     = "ServicePrincipal"
}
