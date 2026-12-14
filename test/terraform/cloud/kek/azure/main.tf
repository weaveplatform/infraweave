# The Azure keys the azurekv live tests use: an RSA key the KEK provider
# wraps data keys with (decision 0013), an EC key on P-256 the signing
# backend signs ES256 with, which their recorded fixtures were recorded
# against, and an RSA 3072 key it signs the federation keys' RS256 and
# PS256 with (decision 0006), in a vault that authorizes through Azure RBAC, with
# Key Vault Crypto Officer, which creates the keys and uses them, for
# whoever applies this root, and Key Vault Crypto User, which only uses
# them, for one identity that only a job in the repository's
# key-encryption-keys environment can sign in as, through GitHub's OIDC
# token. No key material leaves Key Vault, and nothing is registered in the
# tenant's directory.

data "azurerm_client_config" "current" {}

locals {
  # Vault names are global, 3 to 24 letters, digits and hyphens; a hash of
  # the subscription keeps the name stable and unique.
  vault_name = "iwkekci${substr(sha256(var.subscription_id), 0, 12)}"
}

resource "azurerm_resource_group" "kek" {
  name     = "infraweave-kek-ci-rg"
  location = var.location
}

resource "azurerm_key_vault" "kek" {
  name                       = local.vault_name
  resource_group_name        = azurerm_resource_group.kek.name
  location                   = azurerm_resource_group.kek.location
  tenant_id                  = data.azurerm_client_config.current.tenant_id
  sku_name                   = "standard"
  rbac_authorization_enabled = true
  soft_delete_retention_days = 7
  purge_protection_enabled   = false
}

resource "azurerm_role_assignment" "caller" {
  scope                = azurerm_key_vault.kek.id
  role_definition_name = "Key Vault Crypto Officer"
  principal_id         = data.azurerm_client_config.current.object_id
}

resource "azurerm_key_vault_key" "kek" {
  name         = "kek"
  key_vault_id = azurerm_key_vault.kek.id
  key_type     = "RSA"
  key_size     = 3072
  key_opts     = ["wrapKey", "unwrapKey"]

  # The data plane answers only once the role assignment has reached it.
  depends_on = [azurerm_role_assignment.caller]
}

resource "azurerm_key_vault_key" "signing" {
  name         = "signing"
  key_vault_id = azurerm_key_vault.kek.id
  key_type     = "EC"
  curve        = "P-256"
  key_opts     = ["sign", "verify"]

  depends_on = [azurerm_role_assignment.caller]
}

resource "azurerm_key_vault_key" "federation" {
  name         = "federation"
  key_vault_id = azurerm_key_vault.kek.id
  key_type     = "RSA"
  key_size     = 3072
  key_opts     = ["sign", "verify"]

  depends_on = [azurerm_role_assignment.caller]
}

# The key-encryption-keys environment's identity: Key Vault Crypto User on
# this vault alone, which wraps, unwraps, signs and verifies with its keys
# and can neither create nor delete one.
resource "azurerm_user_assigned_identity" "ci" {
  name                = "infraweave-kek-ci"
  resource_group_name = azurerm_resource_group.kek.name
  location            = azurerm_resource_group.kek.location
}

resource "azurerm_federated_identity_credential" "github" {
  name                      = "github-key-encryption-keys"
  user_assigned_identity_id = azurerm_user_assigned_identity.ci.id
  issuer                    = "https://token.actions.githubusercontent.com"
  audience                  = ["api://AzureADTokenExchange"]
  subject                   = var.subject
}

resource "azurerm_role_assignment" "ci" {
  scope                = azurerm_key_vault.kek.id
  role_definition_name = "Key Vault Crypto User"
  principal_id         = azurerm_user_assigned_identity.ci.principal_id
  principal_type       = "ServicePrincipal"
}
