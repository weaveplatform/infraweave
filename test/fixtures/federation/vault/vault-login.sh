# Logs in to Vault's jwt auth method with the run's OIDC federation token,
# as the Vault provider's auth_login_jwt does: the role VAULT_ROLE of the
# method at VAULT_AUTH_PATH, at VAULT_ADDR, with the token
# /mnt/workspace/infraweave.oidc holds. It then reads the KV secret at the
# API path VAULT_SECRET with the Vault token the login answered. It prints
# the secret's value, or Vault's error, and never a token.
set -eu
token=$(cat /mnt/workspace/infraweave.oidc)
if ! answer=$(printf '{"role":"%s","jwt":"%s"}' "$VAULT_ROLE" "$token" |
  curl -sS --fail-with-body -X POST -H 'Content-Type: application/json' --data @- \
    "$VAULT_ADDR/v1/auth/$VAULT_AUTH_PATH/login"); then
  echo "vault: refused: $answer"
  exit 1
fi
client=$(printf %s "$answer" | sed -n 's/.*"client_token":"\([^"]*\)".*/\1/p')
if ! secret=$(printf 'X-Vault-Token: %s\n' "$client" |
  curl -sS --fail-with-body -H @- "$VAULT_ADDR/v1/$VAULT_SECRET"); then
  echo "vault: the secret is refused: $secret"
  exit 1
fi
echo "vault: read $(printf %s "$secret" | sed -n 's/.*"value":"\([^"]*\)".*/\1/p')"
