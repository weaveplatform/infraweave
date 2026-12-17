# Proves which relying party of FEDERATION_CLOUD (aws, azure or gcp) a run
# reached by reading the value only that relying party's principal may
# read. With FEDERATION_EXCHANGE token, the default, the run's OIDC
# federation token is exchanged first by the cloud's exchange script
# beside this one, at the endpoints its variables name or the cloud's
# own. The value at FEDERATION_VALUE_LOCATOR is then read with the
# credential the exchange answered, using curl alone: on aws the Systems
# Manager parameter it names, through GetParameter signed with
# curl --aws-sigv4 in AWS_REGION at AWS_ENDPOINT_URL_SSM; on azure the
# blob URL it names, with the bearer token and x-ms-version; on gcp the
# Cloud Storage object URL it names, with the access token. The read is
# tried FEDERATION_READ_ATTEMPTS times, 1 by default, 10 seconds apart,
# again only while the service answers that the principal may not read
# the value or that it does not exist yet, as a grant made at run time
# takes a while to reach it; Systems Manager answers both 400, as
# AccessDeniedException and ParameterNotFound. It prints
# "federation: admitted <principal>" and "federation: value sha256 <hash>",
# or "federation: refused <code>" and exits 1. It never prints a token, a
# credential or the value: each is kept in a file only this script reads,
# and curl reads a credential from its standard input, so none is in a
# process's arguments.
set -eu
here=$(dirname "$0")
attempts=${FEDERATION_READ_ATTEMPTS:-1}
umask 077
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
EXCHANGE_ANSWER="$dir/exchange"
export EXCHANGE_ANSWER
answer="$dir/answer"
headers="$dir/headers"

refused() {
  echo "federation: refused ${1:-unknown}"
  exit 1
}

# exchange runs the cloud's exchange script and, when the token service
# refuses, prints its error code.
exchange() {
  case "${FEDERATION_EXCHANGE:-token}" in
  token) ;;
  *)
    echo "federation: FEDERATION_EXCHANGE is ${FEDERATION_EXCHANGE}, not token" >&2
    exit 2
    ;;
  esac
  if sh "$here/$FEDERATION_CLOUD-exchange.sh"; then
    return 0
  fi
  [ -s "$EXCHANGE_ANSWER" ] || refused
  case "$FEDERATION_CLOUD" in
  aws) refused "$(sed -n 's|.*<Code>\([^<]*\)</Code>.*|\1|p' "$EXCHANGE_ANSWER")" ;;
  azure) refused "$(jq -r '[(.error_codes // [])[] | "AADSTS\(.)"] + [.error_description // "" | capture("(?<c>AADSTS[0-9]+)") | .c] + [.error] | first' "$EXCHANGE_ANSWER")" ;;
  *) refused "$(jq -r 'if (.error | type) == "object" then .error.status else .error end' "$EXCHANGE_ANSWER")" ;;
  esac
}

# xml is the text of the element name in the exchange's XML answer.
xml() {
  tr -d '\n' <"$EXCHANGE_ANSWER" | sed -n "s|.*<$1>\([^<]*\)</$1>.*|\1|p"
}

# read_aws signs GetParameter with the assumed role's session and answers
# the HTTP status, writing the answer to $answer.
read_aws() {
  ssm=${AWS_ENDPOINT_URL_SSM:-https://ssm.$AWS_REGION.amazonaws.com}
  printf 'user = "%s:%s"\nheader = "X-Amz-Security-Token: %s"\n' \
    "$(xml AccessKeyId)" "$(xml SecretAccessKey)" "$(xml SessionToken)" |
    curl -sS -K - -o "$answer" -w '%{http_code}' --aws-sigv4 "aws:amz:$AWS_REGION:ssm" \
      -X POST "${ssm%/}/" \
      -H 'Content-Type: application/x-amz-json-1.1' \
      -H 'X-Amz-Target: AmazonSSM.GetParameter' \
      --data "$(jq -cn --arg name "$FEDERATION_VALUE_LOCATOR" '{Name: $name, WithDecryption: true}')"
}

# read_bearer gets the value's URL with the exchange's access token and
# answers the HTTP status, writing the content to $answer and the
# headers to $headers.
read_bearer() {
  printf 'header = "Authorization: Bearer %s"\n' "$(jq -r .access_token "$EXCHANGE_ANSWER")" |
    curl -sS -K - -o "$answer" -D "$headers" -w '%{http_code}' \
      -H 'x-ms-version: 2021-08-06' "$FEDERATION_VALUE_LOCATOR"
}

# code is the service's error code for the read's answer.
code() {
  case "$FEDERATION_CLOUD" in
  aws) jq -r '.__type // "unknown"' "$answer" 2>/dev/null || echo unknown ;;
  azure) tr -d '\r' <"$headers" | grep -i '^x-ms-error-code:' | tail -n 1 | cut -d: -f2 | tr -d ' ' ;;
  *) jq -r '.error.status // "unknown"' "$answer" 2>/dev/null || echo unknown ;;
  esac
}

# again reports whether a read that answered status may succeed later.
again() {
  case "$1" in
  403 | 404) return 0 ;;
  400) [ "$FEDERATION_CLOUD" = aws ] && case "$(code)" in AccessDeniedException | ParameterNotFound) true ;; *) false ;; esac ;;
  *) return 1 ;;
  esac
}

case "$FEDERATION_CLOUD" in
aws | azure | gcp) ;;
*)
  echo "federation: FEDERATION_CLOUD is ${FEDERATION_CLOUD:-unset}, not aws, azure or gcp" >&2
  exit 2
  ;;
esac
exchange
case "$FEDERATION_CLOUD" in
aws) principal=$(xml Arn) ;;
azure) principal=$ARM_CLIENT_ID ;;
*)
  config="$GOOGLE_APPLICATION_CREDENTIALS"
  principal=$(jq -r '.service_account_impersonation_url // "" | capture("serviceAccounts/(?<sa>[^:]+):").sa // empty' "$config")
  [ -n "$principal" ] || principal=$(jq -r '.audience | ltrimstr("//iam.googleapis.com/")' "$config")
  ;;
esac
echo "federation: admitted $principal"

n=1
while :; do
  if [ "$FEDERATION_CLOUD" = aws ]; then
    status=$(read_aws) || status=000
  else
    status=$(read_bearer) || status=000
  fi
  [ "$status" = 200 ] && break
  if [ "$n" -ge "$attempts" ] || ! again "$status"; then
    refused "$(code)"
  fi
  n=$((n + 1))
  sleep 10
done
if [ "$FEDERATION_CLOUD" = aws ]; then
  hash=$(jq -j .Parameter.Value "$answer" | sha256sum)
else
  hash=$(sha256sum <"$answer")
fi
echo "federation: value sha256 ${hash%% *}"
