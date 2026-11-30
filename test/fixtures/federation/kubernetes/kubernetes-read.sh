# Reads ConfigMaps of the default namespace from the Kubernetes API server
# at KUBERNETES_URL, whose certificate authority KUBERNETES_CA holds
# base64-encoded, with the run's OIDC federation token as the bearer
# token, as kubectl does with a token credential. KUBERNETES_CONFIGMAPS
# names the ConfigMaps, space-separated. It prints each one's value, or
# the status the API server answered and its message: a 403 is the RBAC
# authorizer's decision, after which the run goes on, and a 401 refuses
# the token, which fails the run. It never prints the token.
set -eu
ca=$(mktemp)
printf %s "$KUBERNETES_CA" | base64 -d >"$ca"
token=$(cat /mnt/workspace/infraweave.oidc)
refused=0
for name in $KUBERNETES_CONFIGMAPS; do
  answer=$(mktemp)
  code=$(printf 'Authorization: Bearer %s\n' "$token" |
    curl -sS -o "$answer" -w '%{http_code}' --cacert "$ca" -H @- \
      "$KUBERNETES_URL/api/v1/namespaces/default/configmaps/$name")
  # The API server indents the JSON it answers curl, so it is read as one
  # line.
  if [ "$code" = 200 ]; then
    echo "kubernetes: read $name: $(tr -d '\n' <"$answer" | sed -n 's/.*"value": *"\([^"]*\)".*/\1/p')"
  else
    echo "kubernetes: $code reading $name: $(tr -d '\n' <"$answer" | sed -n 's/.*"message": *"\(.*\)", *"reason".*/\1/p')"
  fi
  if [ "$code" = 401 ]; then
    refused=1
  fi
done
exit "$refused"
