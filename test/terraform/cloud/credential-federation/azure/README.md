# Relying parties on azure

The relying parties a [`cloud-credential-federation`](../../../../../docs/testing/cloud-credential-federation.md)
run deploys into on azure, in the lab subscription
[`landing-zone/azure`](../../landing-zone/azure) adopts, which the root takes
by ID in `subscription_id`, and in the worker stages' resource group
`workers-identity/azure` keeps, which the root reads by `resource_group_name`
and never changes: a storage account, `iwfed<short ID>`, with one private
container per relying party, each holding one block blob, `value`, of 32 random bytes as hex. A run
that reads the blob proves which principal it holds by the content's SHA-256.
The account allows no shared keys, so every read goes through Entra ID as
the principal the run holds.

A cloud run applies this root after onboarding and worker attach and destroys
it first in teardown, before the pools and the hosting deployment.

## The relying parties

Each container is named for its relying party. Every credential issuing path
has relying parties that grant and one that refuses:

| Key | Credential issuing path | Expect | Grant | Principal | Why it grants or refuses |
|---|---|---|---|---|---|
| `token` | `infraweave-issued-oidc-token` | granted | `direct` | the user-assigned identity `<owner>-fed-token`, `{client_id, tenant_id}` | five federated credentials trust `issuer` for `audience` and the exact subjects of the run space's `fed-azure-token` runs; the identity is Storage Blob Data Reader on its container |
| `token-other-stack` | `infraweave-issued-oidc-token` | refused | `direct` | the identity `<owner>-fed-token-other-stack` | the same five credentials for the stack `fed-azure-elsewhere`, so Entra refuses `fed-azure-token`'s exchange; Storage Blob Data Reader on its own container |
| `server` | `server-assumed-cloud-role` | granted | `granted-at-run-time` | `{tenant_id, subscription_id, scope}`, `scope` the container's ID | the Entra application the server creates for `fed-azure-server`'s Azure integration, which a gherkin step grants the container |
| `server-ungranted` | `server-assumed-cloud-role` | refused | `never` | as `server` | its application is consented to and no step grants it, so Azure Storage refuses the read |
| `worker-aws`, `worker-azure`, `worker-gcp` | `worker-assumed-cloud-role` | granted | `granted-at-run-time` | as `server` | the application of the worker identity integration of `fed-azure-worker-<worker pool cloud>`, which a gherkin step grants the container |
| `worker-ungranted` | `worker-assumed-cloud-role` | refused | `never` | as `server` | its application is consented to and no step grants it, whatever pool a run is on |

The subjects follow the default subject template,
`space:<space_id>:stack:<stack>:run_type:<run type>:scope:<read or write>`,
one credential per run type and scope a run of the stack presents, named as
the fakes' fixture `test/fixtures/federation/azure/federated-credentials.json`
names them: `tracked-read`, `tracked-write`, `proposed-read`, `task-write` and
`destroy-write`. Entra compares a credential's issuer, subject and audience
exactly and has no wildcard, so the stacks' slugs are fixed; the run space is
the run's own, so they cannot collide. An identity holds five of Entra's 20
credentials.

On the server-assumed and worker-assumed paths a run acts as its Azure
integration's Entra application, which the product creates when the run
creates the integration, after this root is applied. A
gherkin step of the proofs creates its service principal and assigns it
Storage Blob Data Reader on the `server` or `worker-<cloud>` container's
`scope`; nothing here grants them. A role assignment takes up to two minutes
to reach the data plane, and the steps poll for it.

## What the applier is granted

The blobs are written through the data plane, which no management role
reaches, so the root makes whoever applies it Storage Blob Data Contributor on
the account, assigned to `applier_principal_type`. That and the two token
identities' readers are the root's only role assignments, each to a service
principal by default.

`workers-identity/azure`'s CI identity applies and destroys the root in its
group with what it holds there: Contributor creates and deletes the account,
its containers and blobs, the identities and their federated credentials, and
its conditioned Role Based Access Control Administrator assigns Storage Blob
Data Reader and Storage Blob Data Contributor, among its `assignable_roles`, to
service principals. It needs nothing at the subscription.

## Variables

| Variable | Required | Meaning |
|---|---|---|
| `subscription_id` | yes | `landing-zone/azure`'s `subscription_id`, a lower-case GUID |
| `ownership` | yes | `{owner, hosting_environment, expires_at, labels}`, as the cloud run supplies it to every stage; `owner` is a run's, `iw-lab-` and at most 60 more characters, so the longest name, the identity `<owner>-fed-token-other-stack`, is 89 of Azure's 128, and `labels` carries `io.infraweave.lab.owner` with its value |
| `issuer` | yes | the deployment's public URL, `auth.federation.issuer`: an `https` URL without a trailing slash, at most 600 characters |
| `audience` | yes | `<issuer host>/<account slug>`, the aud of the account's tokens, at most 600 characters |
| `resource_group_name` | yes | `workers-identity/azure`'s `resource_group_name`, the worker stages' group, which every resource sits in and takes its region from; never a `*-ci-rg` group |
| `space_id` | yes | the run space; at most 539 characters, so the longest subject fits Entra's 600 |
| `applier_principal_type` | no | the applier's principal type, `ServicePrincipal` by default for the CI identity, whose assignment right requires it, or `User` |

## Outputs

`relying_parties` is what the deployment manifest carries: one entry per
container, `{cloud = "azure", credential_issuing_path, worker_pool_cloud,
name, expect, grant, stack, principal, value = {locator, sha256}}`.
`worker_pool_cloud` is the pool a worker relying party is read from and null
elsewhere, `worker-ungranted` included, which every pool is refused; `stack`
is the stack whose runs a proof makes, `fed-azure-worker-ungranted` for
`worker-ungranted`, which no grant names; `locator`
is the blob's URL. The blob's content is in no output.

`inventory` lists the account, the identities and the role assignments in the
hosting root's format, and never the group, which outlives the run. The
containers and blobs go with the account and the federated credentials with
their identity. The [reaper](../../../../../docs/testing/provisioned-test-infrastructure.md#what-the-reaper-deletes-on-azure)
finds an orphaned run's account and identities by their owner tag, and the
role assignments through the account and its containers, and deletes the
assignments before them.

## Tests

`internal/devtools/lab/relyingparty` loads this root and holds it to its
rules: every subject is written out to the character and every credential is
matched as Entra matches it, every path pairs a grant with a refusal, only the
token identities are granted, no output holds a blob's content, every name
fits Azure's limits at the longest owner and no two runs share one in the
group, the inventory lists what the reaper deletes, and every role assignment
is one `workers-identity/azure`'s CI identity may make. Its tests also evaluate altered copies of this root, each of
which must fail.
