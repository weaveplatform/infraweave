# What applying and destroying platform/azure takes: a resource group of
# its own that the platform root builds in through its resource_group_name,
# where the identity is Contributor, defines the platform's per-resource
# custom roles and assigns roles, and record changes in the lab zone.
# Container Apps creates and deletes the environment's infrastructure group
# itself, as AKS does a cluster's node group.

resource "azurerm_resource_group" "platform" {
  name     = "infraweave-workers-platform-rg"
  location = var.location
}

resource "azurerm_role_assignment" "platform_contributor" {
  scope                = azurerm_resource_group.platform.id
  role_definition_name = "Contributor"
  principal_id         = azurerm_user_assigned_identity.ci.principal_id
  principal_type       = "ServicePrincipal"
}

# The platform defines each of its app's roles on the one storage account
# or vault it grants, inside the group.
resource "azurerm_role_definition" "platform_roles" {
  name        = "infraweave workers platform role author"
  scope       = azurerm_resource_group.platform.id
  description = "Defines the custom roles of infraweave's platform scenario inside its group."

  permissions {
    actions = [
      "Microsoft.Authorization/roleDefinitions/read",
      "Microsoft.Authorization/roleDefinitions/write",
      "Microsoft.Authorization/roleDefinitions/delete",
    ]
  }

  assignable_scopes = [azurerm_resource_group.platform.id]
}

resource "azurerm_role_assignment" "platform_roles" {
  scope              = azurerm_resource_group.platform.id
  role_definition_id = azurerm_role_definition.platform_roles.role_definition_resource_id
  principal_id       = azurerm_user_assigned_identity.ci.principal_id
  principal_type     = "ServicePrincipal"
}

# The platform assigns its own custom roles, whose IDs exist only once it
# defines them, Storage Blob Delegator to its app and Key Vault Crypto
# Officer to the identity itself, so the condition names what it may never
# assign rather than what it may.
data "azurerm_role_definition" "privileged" {
  for_each = toset(["Owner", "User Access Administrator", "Role Based Access Control Administrator"])
  name     = each.value
  scope    = local.subscription
}

locals {
  privileged_guids = join(", ", [for r in data.azurerm_role_definition.privileged : basename(r.role_definition_id)])
  platform_condition = join("\nAND\n", [
    for verb, source in { write = "Request", delete = "Resource" } : trimspace(<<-EOT
    (
     (
      !(ActionMatches{'Microsoft.Authorization/roleAssignments/${verb}'})
     )
     OR
     (
      @${source}[Microsoft.Authorization/roleAssignments:RoleDefinitionId] ForAnyOfAllValues:GuidNotEquals {${local.privileged_guids}}
     )
    )
    EOT
    )
  ])
}

resource "azurerm_role_assignment" "platform_assign_roles" {
  scope                = azurerm_resource_group.platform.id
  role_definition_name = "Role Based Access Control Administrator"
  principal_id         = azurerm_user_assigned_identity.ci.principal_id
  principal_type       = "ServicePrincipal"
  condition_version    = "2.0"
  condition            = local.platform_condition
}

resource "azurerm_role_assignment" "lab_zone" {
  count                = var.lab_dns_zone_id == null ? 0 : 1
  scope                = var.lab_dns_zone_id
  role_definition_name = "DNS Zone Contributor"
  principal_id         = azurerm_user_assigned_identity.ci.principal_id
  principal_type       = "ServicePrincipal"
}

# The platform's destroy purges its soft-deleted key vault, so no vault
# name or key outlives a batch. Deleted vaults belong to the subscription's
# location, not to any group, so this is the one subscription-wide write.
resource "azurerm_role_definition" "platform_vault_purge" {
  name        = "infraweave workers platform vault purger"
  scope       = local.subscription
  description = "Purges the soft-deleted key vaults of infraweave's platform scenario."

  permissions {
    actions = [
      "Microsoft.KeyVault/locations/deletedVaults/read",
      "Microsoft.KeyVault/locations/deletedVaults/purge/action",
      # The provider polls the purge to completion; without this read the
      # purge succeeds but the destroy fails with AuthorizationFailed.
      "Microsoft.KeyVault/locations/operationResults/read",
    ]
  }

  assignable_scopes = [local.subscription]
}

resource "azurerm_role_assignment" "platform_vault_purge" {
  scope              = local.subscription
  role_definition_id = azurerm_role_definition.platform_vault_purge.role_definition_resource_id
  principal_id       = azurerm_user_assigned_identity.ci.principal_id
  principal_type     = "ServicePrincipal"
}
