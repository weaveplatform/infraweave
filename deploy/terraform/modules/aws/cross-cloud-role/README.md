# aws/cross-cloud-role

The AWS roles of infraweave processes hosted on Azure or Google Cloud. A
server or launcher there holds no AWS key: it assumes its role with its own
host's token, `sts:AssumeRoleWithWebIdentity`, and assumes each AWS
integration's role from that session.

Each identity you give gets one role whose trust admits exactly its
`subject` and `audience`, and whose only policy, `infraweave-integrations`,
is `sts:AssumeRole` and `sts:TagSession` on `integration_role_arns`.

- **Azure** (`provider = "azure"`): a managed identity's or AKS workload
  identity's token for the Entra application `audience` names. The module
  creates one IAM OIDC provider per tenant, for its v2.0 issuer
  `https://login.microsoftonline.com/<tenant>/v2.0`, listing the
  applications' client IDs; the v1 issuer `https://sts.windows.net/<tenant>/`
  is refused. The application's manifest must set
  `requestedAccessTokenVersion: 2` for its tokens to carry the v2.0 issuer.
  The role conditions on the token's `sub` (the identity's object ID) and
  `aud` (the application's client ID).
- **Google Cloud** (`provider = "gcp"`): a service account's ID token for
  `sts.amazonaws.com`, through AWS's built-in `accounts.google.com`
  provider, so no OIDC provider is created. The issuer must be
  `https://accounts.google.com`, and `subject` and `audience` are both the
  account's numeric unique ID, never its email. The role conditions on
  `accounts.google.com:sub`, `accounts.google.com:aud` (the token's `azp`)
  and `accounts.google.com:oaud` (`sts.amazonaws.com`).

## Sessions last an hour at most

An integration's role is assumed from this role's session, which is role
chaining, and AWS caps a chained session at one hour. An integration whose
`durationSeconds` is above 3600 therefore fails on a server or launcher
hosted on Azure or Google Cloud. The roles' maximum session duration is
3600 seconds for the same reason.

## Inputs

| Name | Default | Meaning |
|---|---|---|
| `name_prefix` | required | Each role is named `<name_prefix><identity name>`. |
| `role_scope` | `null` | `{path, name_prefix, permissions_boundary}`: the IAM path and permissions boundary every role carries, and a prefix its name must start with. |
| `integration_role_arns` | `["arn:aws:iam::*:role/*"]` | The roles each role may assume: the AWS integrations' roles, which live in customers' accounts. |
| `identities` | required | By name, `{provider = "azure" \| "gcp", issuer, subject, audience}`: the `issuer` and `subject` the hosting cloud's `server-identity` outputs, or a launcher's. A provider other than `azure` and `gcp`, or an issuer that is not an https URL, fails validation. |

## Outputs

| Name | Value | Where it goes |
|---|---|---|
| `role_arns` | each identity's role ARN, by name | a server's `cloud.aws.role_arn`, with `cloud.aws.identity: azure` and `cloud.aws.audience` (the Entra application) or `cloud.aws.identity: gcp`; a launcher's `launcher.cloud.aws.role_arn` the same way |
| `policies` | each identity's role's inline policy, by name, as IAM holds it | a reader checking what each role may do beyond its trust |
