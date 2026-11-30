# Exchanges the run's OIDC federation token for an Azure Resource Manager
# token as the azurerm provider does with ARM_USE_OIDC: the client
# credentials grant of the application ARM_CLIENT_ID in the tenant
# ARM_TENANT_ID, at the authority AZURE_AUTHORITY_HOST, with the token
# ARM_OIDC_TOKEN_FILE_PATH holds as the client assertion, which Entra ID
# matches to one of the application's federated credentials. It prints
# that Entra issued a token, or Entra's error, and never a token.
set -eu
[ "$ARM_USE_OIDC" = true ]
token=$(cat "$ARM_OIDC_TOKEN_FILE_PATH")
if ! answer=$(curl -sS --fail-with-body "$AZURE_AUTHORITY_HOST/$ARM_TENANT_ID/oauth2/v2.0/token" \
  --data-urlencode grant_type=client_credentials \
  --data-urlencode "client_id=$ARM_CLIENT_ID" \
  --data-urlencode scope=https://management.azure.com/.default \
  --data-urlencode client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer \
  --data-urlencode "client_assertion=$token"); then
  echo "entra: refused: $(printf %s "$answer" | jq -r .error_description)"
  exit 1
fi
echo "entra: issued a $(printf %s "$answer" | jq -r .token_type) token"
