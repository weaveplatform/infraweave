# Exchanges the run's credential for an Azure Resource Manager token as
# the azurerm provider does: the client credentials grant of the
# application ARM_CLIENT_ID in the tenant ARM_TENANT_ID, at the authority
# AZURE_AUTHORITY_HOST. With ARM_USE_OIDC, the token
# ARM_OIDC_TOKEN_FILE_PATH holds is the client assertion, which Entra ID
# matches to one of the application's federated credentials; without it,
# ARM_CLIENT_SECRET is the client secret. It prints that Entra issued a
# token, or Entra's error, and never a token or a secret.
set -eu
if [ "${ARM_USE_OIDC:-}" = true ]; then
  set -- --data-urlencode client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer \
    --data-urlencode "client_assertion=$(cat "$ARM_OIDC_TOKEN_FILE_PATH")"
else
  set -- --data-urlencode "client_secret=$ARM_CLIENT_SECRET"
fi
if ! answer=$(curl -sS --fail-with-body "$AZURE_AUTHORITY_HOST/$ARM_TENANT_ID/oauth2/v2.0/token" \
  --data-urlencode grant_type=client_credentials \
  --data-urlencode "client_id=$ARM_CLIENT_ID" \
  --data-urlencode scope=https://management.azure.com/.default \
  "$@"); then
  echo "entra: refused: $(printf %s "$answer" | jq -r .error_description)"
  exit 1
fi
echo "entra: issued a $(printf %s "$answer" | jq -r .token_type) token"
