# Exchanges the run's OIDC federation token for a service account's access
# token as Google's external account credentials do, reading the
# credential configuration GOOGLE_APPLICATION_CREDENTIALS names: the
# Security Token Service at token_url exchanges the token its
# credential_source file holds for the workload identity provider the
# audience names, and IAM Credentials at service_account_impersonation_url
# issues the service account's token to that federated token. It prints
# which step answered, or Google's error, and never a token.
set -eu
config="$GOOGLE_APPLICATION_CREDENTIALS"
token=$(cat "$(jq -r .credential_source.file "$config")")
if ! answer=$(curl -sS --fail-with-body "$(jq -r .token_url "$config")" \
  --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  --data-urlencode "audience=$(jq -r .audience "$config")" \
  --data-urlencode scope=https://www.googleapis.com/auth/cloud-platform \
  --data-urlencode requested_token_type=urn:ietf:params:oauth:token-type:access_token \
  --data-urlencode "subject_token_type=$(jq -r .subject_token_type "$config")" \
  --data-urlencode "subject_token=$token"); then
  echo "google sts: refused: $answer"
  exit 1
fi
federated=$(printf %s "$answer" | jq -r .access_token)
if ! answer=$(curl -sS --fail-with-body "$(jq -r .service_account_impersonation_url "$config")" \
  -H "Authorization: Bearer $federated" -H "Content-Type: application/json" \
  -d '{"scope":["https://www.googleapis.com/auth/cloud-platform"],"lifetime":"3600s"}'); then
  echo "google iam: refused: $answer"
  exit 1
fi
echo "google: impersonated the service account until $(printf %s "$answer" | jq -r .expireTime)"
