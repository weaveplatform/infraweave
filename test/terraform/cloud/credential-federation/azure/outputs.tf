# What a run is handed for each relying party. A token identity's
# principal is the identity a run's token is exchanged for; on the
# server-assumed and worker-assumed paths it is the integration's
# application, which the run creates, so the principal is the scope a
# gherkin step grants it.
locals {
  principals = merge(
    {
      for key in keys(local.identities) : key => {
        client_id = azurerm_user_assigned_identity.token[key].client_id
        tenant_id = azurerm_user_assigned_identity.token[key].tenant_id
      }
    },
    {
      for key, p in local.parties : key => {
        tenant_id       = data.azurerm_client_config.current.tenant_id
        subscription_id = var.subscription_id
        scope           = azurerm_storage_container.party[key].id
      } if p.grant != "direct"
    },
  )
}

# The relying parties a run proves, one per container, as the deployment
# manifest carries them. value.sha256 is what a run that read the blob
# must answer; the content itself is no output.
output "relying_parties" {
  value = [for key, p in local.parties : {
    cloud                   = "azure"
    credential_issuing_path = p.credential_issuing_path
    worker_pool_cloud       = p.worker_pool_cloud
    name                    = key
    expect                  = p.expect
    grant                   = p.grant
    stack                   = p.stack
    principal               = local.principals[key]
    value = {
      locator = azurerm_storage_blob.value[key].url
      sha256  = sha256(random_id.value[key].hex)
    }
  }]

  # A run handed an identity before it may read its container, or before
  # Entra holds its credentials, would be refused for the wrong reason.
  depends_on = [azurerm_role_assignment.reader, azurerm_federated_identity_credential.run]
}

# Every resource this root creates that the owner tag search finds, and
# the role assignments, which carry no tag and are found through the
# account they sit on, for cleanup's readback in the hosting root's
# format. The containers, blobs and federated credentials go with their
# account and identities.
locals {
  owned = concat(
    [
      { kind = "Microsoft.Resources/resourceGroups", id = azurerm_resource_group.federation.id },
      { kind = "Microsoft.Storage/storageAccounts", id = azurerm_storage_account.federation.id },
    ],
    [for i in azurerm_user_assigned_identity.token : { kind = "Microsoft.ManagedIdentity/userAssignedIdentities", id = i.id }],
    [for a in concat(values(azurerm_role_assignment.reader), [azurerm_role_assignment.writer]) : { kind = "Microsoft.Authorization/roleAssignments", id = a.id }],
  )
}

output "inventory" {
  value = [for e in local.owned : merge(e, {
    scope     = "/subscriptions/${var.subscription_id}"
    owned     = true
    owner     = var.ownership.owner
    lifecycle = "deployment"
  })]
}
