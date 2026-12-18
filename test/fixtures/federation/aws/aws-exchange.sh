# Exchanges the run's OIDC federation token for AWS credentials as the AWS
# SDK's web identity provider does: AssumeRoleWithWebIdentity of the role
# AWS_ROLE_ARN names with the token AWS_WEB_IDENTITY_TOKEN_FILE holds, at
# the STS endpoint AWS_ENDPOINT_URL_STS names. It prints the assumed
# role's ARN, or STS's error, and never the token or a credential. When
# EXCHANGE_ANSWER names a file, STS's answer, which holds the
# credentials or the refusal, is written there for the caller to read.
set -eu
token=$(cat "$AWS_WEB_IDENTITY_TOKEN_FILE")
if ! answer=$(curl -sS --fail-with-body -X POST "$AWS_ENDPOINT_URL_STS" \
  --data-urlencode Action=AssumeRoleWithWebIdentity \
  --data-urlencode Version=2011-06-15 \
  --data-urlencode "RoleArn=$AWS_ROLE_ARN" \
  --data-urlencode "RoleSessionName=$AWS_ROLE_SESSION_NAME" \
  --data-urlencode "WebIdentityToken=$token"); then
  if [ -n "${EXCHANGE_ANSWER:-}" ]; then
    printf %s "$answer" >"$EXCHANGE_ANSWER"
  fi
  echo "aws: refused: $answer"
  exit 1
fi
if [ -n "${EXCHANGE_ANSWER:-}" ]; then
  printf %s "$answer" >"$EXCHANGE_ANSWER"
fi
echo "aws: assumed $(printf %s "$answer" | sed -n 's|.*<AssumedRoleUser>.*<Arn>\([^<]*\)</Arn>.*|\1|p')"
