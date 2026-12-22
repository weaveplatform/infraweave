# The Azure identity of the cloud resource reaper: one user-assigned
# identity that only a job of the repository running from main, and
# waiting on no environment, can sign in as, through GitHub's OIDC token;
# a federated credential matches the token's subject exactly, which names
# the repository and the ref but not the workflow file. It reads the whole lab
# subscription, deletes only inside the resource groups that hold cloud
# runs' resources, and deletes only the A, CNAME and TXT record sets of the
# lab zone and the runs' federated identity credentials on the launchers'
# identity. Azure role assignments cannot be conditioned on a resource's
# tag, so the scope is the limit, and the reaper checks the owner tag
# itself before every delete. In the tenant's directory it holds one
# custom directory role that reads and deletes Entra applications, for the
# integrations' applications a run left, and no Microsoft Graph
# application permission; nothing is registered there.

locals {
  subscription = "/subscriptions/${var.subscription_id}"
  run_groups   = { for name in var.run_resource_group_names : name => "${local.subscription}/resourceGroups/${name}" }
}

# The identity lives apart from the groups it may delete in, so a delete
# there can never remove the identity or its federated credential.
resource "azurerm_resource_group" "reaper" {
  name     = "infraweave-reaper-ci-rg"
  location = var.location
}

resource "azurerm_user_assigned_identity" "reaper" {
  name                = "infraweave-lab-reaper"
  resource_group_name = azurerm_resource_group.reaper.name
  location            = azurerm_resource_group.reaper.location
}

resource "azurerm_federated_identity_credential" "github" {
  name                      = "github-cloud-cleanup"
  user_assigned_identity_id = azurerm_user_assigned_identity.reaper.id
  issuer                    = "https://token.actions.githubusercontent.com"
  audience                  = ["api://AzureADTokenExchange"]
  subject                   = var.subject
}

# The readback searches the whole subscription for the owner tag, so it
# must see everything; Reader changes nothing.
resource "azurerm_role_assignment" "reader" {
  scope                = local.subscription
  role_definition_name = "Reader"
  principal_id         = azurerm_user_assigned_identity.reaper.principal_id
  principal_type       = "ServicePrincipal"
}

# The delete role is defined at the subscription and assignable only at the
# run groups. Defined inside a run group, its own */delete would reach the
# definition itself.
resource "azurerm_role_definition" "reaper" {
  name        = "infraweave lab reaper"
  scope       = local.subscription
  description = "Deletes what cloud runs leave in infraweave's run resource groups."

  permissions {
    actions = [
      "*/read",
      "*/delete",
      # Azure detaches a NAT gateway from a subnet by writing the subnet,
      # and a public address from its NAT gateway by writing the gateway
      # or the address; an attached one refuses its delete, so these
      # three writes are what deleting them takes.
      "Microsoft.Network/virtualNetworks/subnets/write",
      "Microsoft.Network/natGateways/write",
      "Microsoft.Network/publicIPAddresses/write",
      "Microsoft.Resources/deployments/*",
    ]
    # A lock is the maintainer's way to keep a resource from the reaper.
    not_actions = ["Microsoft.Authorization/locks/delete"]
  }

  assignable_scopes = values(local.run_groups)
}

resource "azurerm_role_assignment" "reaper" {
  for_each           = local.run_groups
  scope              = each.value
  role_definition_id = azurerm_role_definition.reaper.role_definition_resource_id
  principal_id       = azurerm_user_assigned_identity.reaper.principal_id
  principal_type     = "ServicePrincipal"
}

# The records a platform apply creates in the lab zone. The role deletes
# record sets of those three types and never the zone.
resource "azurerm_role_definition" "records" {
  name        = "infraweave lab record reaper"
  scope       = var.lab_dns_zone_id
  description = "Deletes the A, CNAME and TXT record sets cloud runs leave in infraweave's lab zone."

  permissions {
    actions = [
      "Microsoft.Network/dnszones/read",
      "Microsoft.Network/dnszones/*/read",
      "Microsoft.Network/dnszones/A/delete",
      "Microsoft.Network/dnszones/CNAME/delete",
      "Microsoft.Network/dnszones/TXT/delete",
    ]
  }

  assignable_scopes = [var.lab_dns_zone_id]
}

resource "azurerm_role_assignment" "records" {
  scope              = var.lab_dns_zone_id
  role_definition_id = azurerm_role_definition.records.role_definition_resource_id
  principal_id       = azurerm_user_assigned_identity.reaper.principal_id
  principal_type     = "ServicePrincipal"
}

# The Entra applications the runs' servers create for Azure integrations
# as the operator application, which a run that died before its teardown
# leaves. Microsoft Graph refuses the reaper's app-only listing of
# applications without an application permission, so the reaper holds
# Application.Read.All, which reads applications and their owners and
# writes nothing. The custom role adds only the delete. Neither lets the
# reaper add a credential to an application or act as one. Both reach every
# application of the tenant, so the limit is infraweave-lab reap's filter,
# which deletes an application only when the operator application owns
# it, its display name has the integration prefix and it is older than the
# longest run. A delete is soft: the application stays in the tenant's
# deleted items for 30 days, and the role holds no permanent delete.
# Custom directory roles need Entra ID P1, and creating and assigning one
# needs a Privileged Role Administrator, who applies this root.
resource "azuread_custom_directory_role" "applications" {
  display_name = "infraweave reaper applications"
  description  = "Reads Entra applications and their owners, and deletes the integration applications cloud runs leave."
  enabled      = true
  version      = "1.0"

  permissions {
    allowed_resource_actions = [
      "microsoft.directory/applications/delete",
      "microsoft.directory/applications/owners/read",
      "microsoft.directory/applications/standard/read",
    ]
  }
}

# A custom role is assigned by its object ID; the tenant scope "/" is the
# only scope that reaches applications no administrative unit holds.
resource "azuread_directory_role_assignment" "applications" {
  role_id             = azuread_custom_directory_role.applications.object_id
  principal_object_id = azurerm_user_assigned_identity.reaper.principal_id
  directory_scope_id  = "/"
}

# Assigning the app role is the tenant's admin consent to it, which a
# Privileged Role Administrator gives by applying this root.
data "azuread_application_published_app_ids" "well_known" {}

data "azuread_service_principal" "graph" {
  client_id = data.azuread_application_published_app_ids.well_known.result["MicrosoftGraph"]
}

resource "azuread_app_role_assignment" "read_applications" {
  app_role_id         = data.azuread_service_principal.graph.app_role_ids["Application.Read.All"]
  principal_object_id = azurerm_user_assigned_identity.reaper.principal_id
  resource_object_id  = data.azuread_service_principal.graph.object_id
}

# The operator application's service principal, which owns the
# integrations' applications. The sweep compares an application's owners
# by object ID, so the identifiers carry this one.
data "azuread_service_principal" "operator" {
  client_id = var.operator_application_client_id
}

# A run's worker deployment adds a federated identity credential, named for
# its owner, to workers-identity/azure's launchers' identity, which
# outlives every run in a -ci-rg group the reaper gets nothing in. This
# role reads and deletes those credentials and nothing else, defined for
# the identity's group, as Azure recommends, and assigned on the identity
# alone; it never deletes, retags or reassigns the identity. Without
# launcher_identity_id it grants nothing.
locals {
  launcher_group = var.launcher_identity_id == null ? null : regex("(?i)^/subscriptions/[^/]+/resourceGroups/[^/]+", var.launcher_identity_id)
}

resource "azurerm_role_definition" "launcher_credentials" {
  count       = var.launcher_identity_id == null ? 0 : 1
  name        = "infraweave lab launcher credential reaper"
  scope       = local.launcher_group
  description = "Deletes the federated identity credentials cloud runs leave on infraweave's launchers' identity."

  permissions {
    actions = [
      "Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/read",
      "Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/delete",
    ]
  }

  assignable_scopes = [local.launcher_group]
}

resource "azurerm_role_assignment" "launcher_credentials" {
  count              = var.launcher_identity_id == null ? 0 : 1
  scope              = var.launcher_identity_id
  role_definition_id = azurerm_role_definition.launcher_credentials[0].role_definition_resource_id
  principal_id       = azurerm_user_assigned_identity.reaper.principal_id
  principal_type     = "ServicePrincipal"
}
