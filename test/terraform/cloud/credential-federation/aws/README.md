# Relying parties on aws

The relying parties a [`cloud-credential-federation`](../../../../../docs/testing/cloud-credential-federation.md)
run deploys into on aws, in the dedicated account
[`landing-zone/aws`](../../landing-zone/aws) creates: an IAM OIDC provider for
the deployment's issuer, and one role per relying party whose only permission
is `ssm:GetParameter` on a String parameter of its own,
`/<owner>/federation/<key>`, holding 32 random bytes as hex. A run that reads
the parameter proves which role it holds by the value's SHA-256.

A cloud run applies this root after onboarding and worker attach, once the
server's and the launchers' identities exist, and destroys it first in
teardown, before the pools and the hosting deployment.

## What each role trusts

Each role is `<owner>-fed-<key>`. Every credential issuing path has roles that
grant and one that refuses, whose trust is its granting twin's with one value
changed: a run it refuses is refused for that value alone.

| Key | Credential issuing path | Expect | Principal | Actions | Condition |
|---|---|---|---|---|---|
| `token` | `infraweave-issued-oidc-token` | granted | the OIDC provider of `issuer` | `sts:AssumeRoleWithWebIdentity` | `StringEquals` `<issuer host>:aud` = `audience`; `StringLike` `<issuer host>:sub` = `space:<space_id>:stack:fed-aws-token:run_type:*:scope:*` |
| `token-other-space` | `infraweave-issued-oidc-token` | refused | as `token` | as `token` | as `token`, with the space `other-<owner>`, which no run of the deployment is in |
| `server` | `server-assumed-cloud-role` | granted | `server_principal_arn` | `sts:AssumeRole`; `sts:TagSession` without the condition | `StringLike` `sts:ExternalId` = `<account_slug>@*@fed-aws-server@*` |
| `server-other-stack` | `server-assumed-cloud-role` | refused | as `server` | as `server` | as `server`, with the stack `fed-aws-elsewhere` |
| `worker-aws`, `worker-azure`, `worker-gcp` | `worker-assumed-cloud-role` | granted | that worker pool cloud's `worker_principal_arns` entry; no role for a null one | `sts:AssumeRole`; `sts:TagSession` without the condition | `StringEquals` `sts:ExternalId` = `<owner>-worker`, the integration's custom external ID |
| `worker-untrusted` | `worker-assumed-cloud-role` | refused | the account root, so no launcher's role by name | `sts:AssumeRole`; `sts:TagSession` without the condition | `StringEquals` `sts:ExternalId` = `<owner>-no-pool`, which no integration is given |

`sts:TagSession` is its own statement for the same principal, without the
external ID: an EKS Pod Identity session's tags are transitive, so STS
authorizes that action beside the `sts:AssumeRole` of every EKS launcher, and
`sts:ExternalId` is no condition key of it. Under the condition it would be
denied whatever external ID the launcher gives. A role that names another
external ID still refuses, at `sts:AssumeRole`.

The server's external ID is `<account slug>@<integration ULID>@<stack
slug>@<read or write>`, and the integration's ULID exists
only once a gherkin step creates it, so its trust matches with `StringLike`.
On the `aws` hosting environment `server_principal_arn` is the stable server
role; on `azure` and `gcp` it is the role of `workers-identity/aws` the server
reaches with its host identity, from whose sessions every role here is
assumed chained, for an hour at most, so no role asks for a longer session.

## Variables

| Variable | Required | Meaning |
|---|---|---|
| `ownership` | yes | `{owner, hosting_environment, expires_at, labels}`, as the cloud run supplies it to every stage; `owner` is `iw-lab-` and at most 34 more characters, so the longest role name, `<owner>-fed-server-other-stack`, fits IAM's 64, and `labels` carries `io.infraweave.lab.owner` with its value |
| `issuer` | yes | the deployment's public URL, `auth.federation.issuer`: an `https` URL without a trailing slash |
| `account_slug` | yes | the account the runs belong to |
| `audience` | yes | `<issuer host>/<account_slug>`, the aud of the account's tokens and the provider's one client ID |
| `space_id` | yes | the run space |
| `server_principal_arn` | yes | the IAM role the server's sessions come from |
| `worker_principal_arns` | yes | `{aws, azure, gcp}`: each worker pool cloud's launcher role, or null for a pool that is not attached |
| `role_scope` | no | `workers-identity/aws`'s `stage_scope` when its CI role applies the root: the roles take its path and boundary |
| `landing_zone_role_arn` | no | `landing-zone/aws`'s `role_arn` |
| `region` | no | the parameters' region, `eu-north-1` by default |

`account_slug`, `space_id` and `issuer` stand in trust patterns, so a
wildcard in any of them is refused.

## Outputs

`relying_parties` is what the deployment manifest carries: one entry per role,
`{cloud = "aws", credential_issuing_path, worker_pool_cloud, name, expect,
grant = "direct", stack, principal = {role_arn, region, external_id}, value =
{locator, sha256}}`. `worker_pool_cloud` is the pool a worker role trusts and
null elsewhere, `worker-untrusted` included, which every pool is refused;
`stack` is the stack whose runs a proof makes, `fed-aws-<name>` on the
worker-assumed path, whose trust names no stack; `external_id` is the custom external ID
the integration is given, null when the server generates it; `locator` is
the parameter's name. The parameter's value is in no output.

`inventory` lists the provider, every role and every parameter in the
hosting root's format. The owner tag search of a region lists the
parameters; the reaper lists the provider and the roles through IAM.

## Tests

`internal/devtools/lab/relyingparty` loads this root and holds it to its
rules: every path pairs a grant with a refusal, every role reads one
parameter, each refusal differs from its twin in one value, and no output
holds a value. Its tests also evaluate each trust against the requests a run
sends, and against altered copies of this root that each must fail.
