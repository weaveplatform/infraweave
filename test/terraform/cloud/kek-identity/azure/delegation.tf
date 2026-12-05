# The provisioner can assign and remove only the role/principal pairs the
# fixture root uses, anywhere inside the dedicated fixture resource group.
resource "azurerm_role_assignment" "fixture_delegation" {
  scope                = azurerm_resource_group.fixtures.id
  role_definition_name = "Role Based Access Control Administrator"
  principal_id         = local.provisioner.principal_id
  principal_type       = "ServicePrincipal"
  condition_version    = "2.0"

  condition = join(" AND ", [
    for action, source in { write = "Request", delete = "Resource" } :
    join(" ", [
      "((!(ActionMatches{'Microsoft.Authorization/roleAssignments/${action}'})) OR (",
      join(" OR ", [
        for pair in local.fixture_assignments :
        "(@${source}[Microsoft.Authorization/roleAssignments:RoleDefinitionId] ForAnyOfAnyValues:GuidEquals {${pair.role}} AND @${source}[Microsoft.Authorization/roleAssignments:PrincipalId] ForAnyOfAnyValues:GuidEquals {${pair.principal}})"
      ]),
      "))"
    ])
  ])
}
