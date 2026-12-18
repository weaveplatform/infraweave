# Exchanges the run's OIDC federation token for a Google Cloud access
# token as Google's external account credentials do, reading the
# credential configuration GOOGLE_APPLICATION_CREDENTIALS names: the
# Security Token Service at token_url exchanges the token its
# credential_source file holds for the workload identity provider the
# audience names, and, when the configuration names a
# service_account_impersonation_url, IAM Credentials there issues the
# service account's token to that federated token; without one the
# federated token is the access token. It prints which step answered, or
# Google's error, and never a token. When EXCHANGE_ANSWER names a file,
# the last answer, which holds the access token or the refusal, is
# written there for the caller to read it from.
set -eu
config="$GOOGLE_APPLICATION_CREDENTIALS"
keep() {
  if [ -n "${EXCHANGE_ANSWER:-}" ]; then
    printf %s "$1" >"$EXCHANGE_ANSWER"
  fi
}
token=$(cat "$(jq -r .credential_source.file "$config")")
if ! answer=$(curl -sS --fail-with-body "$(jq -r .token_url "$config")" \
  --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  --data-urlencode "audience=$(jq -r .audience "$config")" \
  --data-urlencode scope=https://www.googleapis.com/auth/cloud-platform \
  --data-urlencode requested_token_type=urn:ietf:params:oauth:token-type:access_token \
  --data-urlencode "subject_token_type=$(jq -r .subject_token_type "$config")" \
  --data-urlencode "subject_token=$token"); then
  keep "$answer"
  echo "gcp sts: refused: $answer"
  exit 1
fi
impersonation=$(jq -r '.service_account_impersonation_url // ""' "$config")
if [ -z "$impersonation" ]; then
  keep "$answer"
  echo "gcp: exchanged the token for a federated access token"
  exit 0
fi
federated=$(printf %s "$answer" | jq -r .access_token)
if ! answer=$(curl -sS --fail-with-body "$impersonation" \
  -H "Authorization: Bearer $federated" -H "Content-Type: application/json" \
  -d '{"scope":["https://www.googleapis.com/auth/cloud-platform"],"lifetime":"3600s"}'); then
  keep "$answer"
  echo "gcp iam: refused: $answer"
  exit 1
fi
keep "$(printf %s "$answer" | jq '{access_token: .accessToken, expireTime}')"
echo "gcp: impersonated the service account until $(printf %s "$answer" | jq -r .expireTime)"
