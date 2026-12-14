# INFRAWEAVE_TEST_AZUREKV_URL, which the live test reads: the key's URL
# without a version.
output "key_url" {
  value = "${azurerm_key_vault.kek.vault_uri}keys/${azurerm_key_vault_key.kek.name}"
}

# INFRAWEAVE_TEST_AZUREKV_SIGNING_KEY, which the signing live test reads:
# the signing key's ID with its version, which the backend signs with.
output "signing_key_id" {
  value = azurerm_key_vault_key.signing.id
}

# INFRAWEAVE_TEST_AZUREKV_FEDERATION_KEY, which the signing live test signs
# RS256 and PS256 with: the RSA key's ID with its version.
output "federation_key_id" {
  value = azurerm_key_vault_key.federation.id
}

# KEK_AZURE_CLIENT_ID, KEK_AZURE_TENANT_ID and KEK_AZURE_SUBSCRIPTION_ID:
# what the key-encryption-keys environment's jobs sign in as the CI
# identity with.
output "client_id" {
  value = azurerm_user_assigned_identity.ci.client_id
}

output "tenant_id" {
  value = azurerm_user_assigned_identity.ci.tenant_id
}

output "subscription_id" {
  value = var.subscription_id
}
