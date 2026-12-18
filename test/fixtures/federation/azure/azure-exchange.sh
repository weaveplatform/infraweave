# Exchanges the run's credential for an Azure Resource Manager token as
# the azurerm provider does: the client credentials grant of the
# application ARM_CLIENT_ID in the tenant ARM_TENANT_ID, at the authority
# AZURE_AUTHORITY_HOST. With ARM_USE_OIDC, the client assertion is
# ARM_OIDC_TOKEN when the run has it, or else the token
# ARM_OIDC_TOKEN_FILE_PATH holds, which Entra ID matches to one of the
# application's federated credentials; without it, ARM_CLIENT_SECRET is
# the client secret. AZURE_TOKEN_SCOPE names the scope, Azure Resource
# Manager's by default. It prints that Entra issued a token, or Entra's
# error, and never a token or a secret. When EXCHANGE_ANSWER names a
# file, Entra's answer, which holds the token or the refusal, is written
# there for the caller to read. curl reads the assertion or the secret
# from its standard input, so neither is in a process's arguments.
set -eu
if [ "${ARM_USE_OIDC:-}" = true ]; then
  credential=${ARM_OIDC_TOKEN:-$(cat "$ARM_OIDC_TOKEN_FILE_PATH")}
  set -- --data-urlencode client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer \
    --data-urlencode client_assertion@-
else
  credential=$ARM_CLIENT_SECRET
  set -- --data-urlencode client_secret@-
fi
if ! answer=$(printf %s "$credential" | curl -sS --fail-with-body "$AZURE_AUTHORITY_HOST/$ARM_TENANT_ID/oauth2/v2.0/token" \
  --data-urlencode grant_type=client_credentials \
  --data-urlencode "client_id=$ARM_CLIENT_ID" \
  --data-urlencode "scope=${AZURE_TOKEN_SCOPE:-https://management.azure.com/.default}" \
  "$@"); then
  if [ -n "${EXCHANGE_ANSWER:-}" ]; then
    printf %s "$answer" >"$EXCHANGE_ANSWER"
  fi
  echo "entra: refused: $(printf %s "$answer" | jq -r .error_description)"
  exit 1
fi
if [ -n "${EXCHANGE_ANSWER:-}" ]; then
  printf %s "$answer" >"$EXCHANGE_ANSWER"
fi
echo "entra: issued a $(printf %s "$answer" | jq -r .token_type) token"
