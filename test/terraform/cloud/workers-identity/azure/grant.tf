# The grant principal: the Entra application a cloud run's grant steps
# sign in as, standing in for a customer's administrator. A relying party
# of the server-assumed and worker-assumed paths is read as the
# application the server creates for an Azure integration, which can read
# nothing until the tenant consents to it and a role is assigned to it;
# the grant principal does exactly that, and nothing else:
#
#   consent      a custom directory role whose one permission creates
#                service principals, so the principal can give an
#                integration's application its service principal in the
#                tenant, and can read, change or delete no directory
#                object;
#   reader role  Role Based Access Control Administrator on the worker
#                group, where credential-federation/azure keeps its
#                relying parties' containers, conditioned to creating and
#                deleting assignments of Storage Blob Data Reader to
#                service principals alone.
#
# It owns no application and holds no Microsoft Graph permission, so it
# can never act as the operator application or change an integration's
# application. Only a job in the managed-cloud-platform environment signs
# in as it, through GitHub's OIDC token, the same subject as the CI
# identity's. A custom directory role needs a Microsoft Entra ID P1
# licence in the tenant, and creating it needs a Privileged Role
# Administrator, as whom the maintainer applies this root.
# ref: https://learn.microsoft.com/en-us/entra/identity/role-based-access-control/custom-enterprise-app-permissions

resource "azuread_application" "grant" {
  display_name     = "infraweave lab grant principal"
  sign_in_audience = "AzureADMyOrg"
}

resource "azuread_service_principal" "grant" {
  client_id = azuread_application.grant.client_id
}

resource "azuread_application_federated_identity_credential" "github" {
  application_id = azuread_application.grant.id
  display_name   = "github-managed-cloud-platform"
  issuer         = "https://token.actions.githubusercontent.com"
  audiences      = ["api://AzureADTokenExchange"]
  subject        = var.subject
}

resource "azuread_custom_directory_role" "consent" {
  display_name = "infraweave lab consent"
  description  = "Creates the service principal of an application in the tenant, which consents to it, and nothing else."
  enabled      = true
  version      = "1.0"

  permissions {
    allowed_resource_actions = ["microsoft.directory/servicePrincipals/create"]
  }
}

resource "azuread_directory_role_assignment" "consent" {
  role_id             = azuread_custom_directory_role.consent.object_id
  principal_object_id = azuread_service_principal.grant.object_id
  directory_scope_id  = "/"
}

# 2a2b9908-6ea1-4ae2-8e65-a410df84e7d1 is Storage Blob Data Reader's
# built-in role definition ID, the same in every tenant; the condition
# compares bare GUIDs, and names it literally so the role it admits is
# read from the file alone.
locals {
  grant_condition = trimspace(<<-EOT
  (
   (
    !(ActionMatches{'Microsoft.Authorization/roleAssignments/write'})
   )
   OR
   (
    @Request[Microsoft.Authorization/roleAssignments:RoleDefinitionId] ForAnyOfAnyValues:GuidEquals {2a2b9908-6ea1-4ae2-8e65-a410df84e7d1}
    AND
    @Request[Microsoft.Authorization/roleAssignments:PrincipalType] ForAnyOfAnyValues:StringEqualsIgnoreCase {'ServicePrincipal'}
   )
  )
  AND
  (
   (
    !(ActionMatches{'Microsoft.Authorization/roleAssignments/delete'})
   )
   OR
   (
    @Resource[Microsoft.Authorization/roleAssignments:RoleDefinitionId] ForAnyOfAnyValues:GuidEquals {2a2b9908-6ea1-4ae2-8e65-a410df84e7d1}
    AND
    @Resource[Microsoft.Authorization/roleAssignments:PrincipalType] ForAnyOfAnyValues:StringEqualsIgnoreCase {'ServicePrincipal'}
   )
  )
  EOT
  )
}

resource "azurerm_role_assignment" "grant_reader" {
  scope                = azurerm_resource_group.workers.id
  role_definition_name = "Role Based Access Control Administrator"
  principal_id         = azuread_service_principal.grant.object_id
  principal_type       = "ServicePrincipal"
  condition_version    = "2.0"
  condition            = local.grant_condition
}
