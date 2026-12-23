# aws/server-identity

The infraweave server's AWS identity: one IAM role per process mode
(`serve` and `scheduler` by default), or the roles you give it. Each role
holds the integration grants as its one inline policy, `infraweave-integrations`:

- `sts:AssumeRole` and `sts:TagSession` on `integration_role_arns`, every
  role in every account by default, because each AWS integration's role is
  the customer's, in the customer's account, and names the server's role in
  its trust with the integration's external ID. On EKS, whose Pod Identity
  sessions carry transitive tags, or for an integration that tags its
  sessions, that trust also needs a separate statement that allows the
  server's role `sts:TagSession` without the external ID, which is no
  condition key of that action;
- `sts:GetWebIdentityToken`, when `outbound_web_identity` is true: the web
  identity token the server signs in to Entra ID with
  (`cloud.azure.identity: aws`) and exchanges at Google's Security Token
  Service (`cloud.gcp.identity: aws`). With `web_identity_token_audiences`
  set, a role may ask a token only for those audiences
  (`sts:IdentityTokenAudience`, under `ForAllValues:StringEquals`), and a
  request that names no audience is refused; unset, it may ask for any
  audience.

The storage, database and key grants are the hosting module's, which
attaches them to the roles this module outputs. The installation creates no
other AWS principal: every integration role is the customer's.

## Outbound identity federation

`sts:GetWebIdentityToken` answers only once the account has enabled
outbound identity federation (`iam:EnableOutboundWebIdentityFederation`).
That setting is account-wide, so this module does not enable it: it grants
the action and reads the account's issuer,
`https://<id>.tokens.sts.global.api.aws`, which must already exist when
`outbound_web_identity` is true. Only regional STS endpoints answer the
call.

## Inputs

| Name | Default | Meaning |
|---|---|---|
| `name_prefix` | required | Each created role is named `<name_prefix><process mode>`. |
| `process_modes` | `["serve", "scheduler"]` | One role per process mode. |
| `service_principal` | `pods.eks.amazonaws.com` | The compute that assumes the roles. EKS Pod Identity gets `sts:AssumeRole` and `sts:TagSession`; any other service, such as `ecs-tasks.amazonaws.com`, gets `sts:AssumeRole` under `aws:SourceAccount` of this account. |
| `roles` | `null` | Existing role ARNs by process mode. Given, the module creates no role and attaches the integration grants to these. |
| `role_scope` | `null` | `{path, name_prefix, permissions_boundary}`: the IAM path and permissions boundary every created role carries, and a prefix its name must start with. |
| `integration_role_arns` | `["arn:aws:iam::*:role/*"]` | The roles the server may assume for AWS integrations. Narrow it only when you know every integration's account. |
| `outbound_web_identity` | `false` | Grant `sts:GetWebIdentityToken` and output the account's issuer. |
| `web_identity_token_audiences` | `null` | The only audiences the roles may ask a web identity token for: `api://AzureADTokenExchange` for `cloud.azure.identity: aws`, and the `https://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>` name of each Google provider for `cloud.gcp.identity: aws`. Null allows every audience. Needs `outbound_web_identity`. |

## Outputs

`identities`, by process mode:

| Field | Value | Where it goes |
|---|---|---|
| `role_arn`, `role_name` | the role | the hosting module's EKS Pod Identity association and its storage, database and key grants; the server then runs with `cloud.aws.identity: default` |
| `issuer` | the account's outbound identity federation issuer, empty without `outbound_web_identity` | `azure/operator-application`'s `federated_credentials` (`cloud.azure.identity: aws`) and `gcp/integration-project`'s `federated_servers` (`cloud.gcp.identity: aws`) |
| `subject` | the role's ARN, the `sub` of its web identity tokens | the same two, beside `issuer` |
