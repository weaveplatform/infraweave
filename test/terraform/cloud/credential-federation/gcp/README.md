# Relying parties on gcp

The relying parties a [`cloud-credential-federation`](../../../../../docs/testing/cloud-credential-federation.md)
run deploys into on gcp, in the federation project
[`landing-zone/gcp`](../../landing-zone/gcp) creates beside the lab project,
which the root takes by `project_id` and `project_number`: one workload
identity pool, `iwfed-<short ID>`, with a provider per issuer a run's
credential comes from, two service accounts a run or a launcher
impersonates, and one bucket per relying party, `<owner>-fed-<key>`,
holding one object, `value`, of 32 random bytes as hex. A run that reads
the object proves which principal it holds by the content's SHA-256. Every bucket has uniform bucket-level access and
enforced public access prevention, so every read goes through IAM as the
principal the run holds.

The short ID is the first 10 hex characters of the owner's SHA-256, as the
hosting root's names use it: a service account ID takes at most 30
characters and a pool or provider ID 32, so no ID carries the owner itself.
Google keeps a deleted pool's ID for 30 days, so the ID is the run's alone.

A cloud run applies this root after onboarding and worker attach and destroys
it first in teardown, before the pools and the hosting deployment.

## The relying parties

Every credential issuing path has relying parties that grant and one that
refuses:

| Key | Credential issuing path | Expect | Grant | Principal | Why it grants or refuses |
|---|---|---|---|---|---|
| `token-impersonated` | `infraweave-issued-oidc-token` | granted | `direct` | `{workload_identity_provider, service_account}`: the `deployment` provider and `iwfed-<short ID>-token` | the provider admits `issuer`'s tokens for `audience` in the space `space_id`; the principal set of the caller `fed-gcp-token` may impersonate the token service account, which reads the bucket |
| `token-direct` | `infraweave-issued-oidc-token` | granted | `direct` | `{workload_identity_provider}`: the `deployment` provider | the same exchange; the principal set of the caller `fed-gcp-token` reads the bucket itself, with no service account |
| `token-other-space` | `infraweave-issued-oidc-token` | refused | `direct` | the `other-space` provider and the token service account | the same provider but for the space `other-<short ID>`, which no run is in, so the Security Token Service refuses the exchange |
| `server` | `server-assumed-cloud-role` | granted | `granted-at-run-time` | `{project, bucket}` | the stack `fed-gcp-server`'s dedicated service account, which the product creates with the run's GCP integration and a gherkin step grants the bucket |
| `server-ungranted` | `server-assumed-cloud-role` | refused | `never` | as `server` | no step grants it, so Cloud Storage refuses the read |
| `worker-aws`, `worker-azure`, `worker-gcp` | `worker-assumed-cloud-role` | granted | `direct` | `{workload_identity_provider, service_account, audience}`: the pool cloud's `worker-<cloud>` provider and `iwfed-<short ID>-worker` | the provider admits only that pool's launcher identity, by its issuer, token audience and subject, and the launcher's principal may impersonate the worker service account, which reads the `worker` bucket |
| `worker-untrusted` | `worker-assumed-cloud-role` | refused | `direct` | the `worker-untrusted` provider and the worker service account | Google's issuer with the subject `nobody-<short ID>`, which no launcher has, so the exchange is refused from every pool |

The deployment providers map `google.subject` from `sub`,
`attribute.space` from `spaceId`, `attribute.caller` from `callerId` and
`attribute.scope` from `scope`, as the fakes' fixture
`test/fixtures/federation/gcp/provider.json` maps them, and condition on
the space's ID. `google.subject` takes at most 127 bytes, so `space_id`
takes at most 71 characters: the longest subject of the token stack's runs,
`space:<space_id>:stack:fed-gcp-token:run_type:PROPOSED:scope:write`, is
then 127. The worker providers map only `google.subject`.

A worker provider is created only for a pool cloud whose
`worker_identities` entry is set; a null entry is a pool that is not
attached, with no provider, no impersonation grant and no relying party.
On EKS and GKE the launcher requests its token for the provider's default
audience, `https://iam.googleapis.com/<provider's resource name>`, so the
`aws` and `gcp` entries' `audience` is that; on AKS it requests the
integration's audience, the entry's `audience`, which is the identifier URI
of an Entra application. The provider admits the entry's `token_audience`,
the token's `aud`: the same value for `aws` and `gcp`, and for `azure` the
application's ID, since a v2.0 Entra token names its audience by ID and
never by URI.

## The federation project

The root creates a workload identity pool and its providers, two service
accounts and their IAM policies, and buckets with their objects and IAM
policies. Google IAM cannot hold a grant on workload identity pools or
service accounts to names, so whoever may create them in a project may
change every pool and service account there. In the lab project that
would reach the CI's own pool and service account, and the reaper's and
the key-encryption tests'. So the relying parties live in a project of
their own, which `landing-zone/gcp` creates with the lab project's billing
account and parent and only the IAM, IAM Credentials, Security Token
Service, Cloud Storage and Resource Manager APIs, and where no CI, reaper
or key-encryption identity lives.

`workers-identity/gcp`'s CI service account holds Workload Identity Pool
Admin, Service Account Admin, Storage Admin, Cloud Asset Viewer for the
cleanup readback, and Service Usage Consumer on the federation project, and
nothing that sets its IAM policy, so it applies and destroys the root
there. The federation project's Data Access audit logs of the Security Token
Service, IAM Credentials and Cloud Storage record each run's exchange,
impersonation and object read.

## Variables

| Variable | Required | Meaning |
|---|---|---|
| `project_id` | yes | `landing-zone/gcp`'s `federation_project_id` |
| `project_number` | yes | `landing-zone/gcp`'s `federation_project_number`, which principal identifiers name the pool by |
| `region` | no | the buckets' location, `us-central1` by default |
| `ownership` | yes | `{owner, hosting_environment, expires_at, labels}`, as the cloud run supplies it to every stage; `owner` is a run's, `iw-lab-` and at most 33 more hexadecimal digits or hyphens, so the longest bucket name, `<owner>-fed-token-impersonated`, fits Cloud Storage's 63 and no bucket name holds the word Google, which Cloud Storage refuses, and `labels` carries `io.infraweave.lab.owner` with its value |
| `issuer` | yes | the deployment's public URL, `auth.federation.issuer`: an `https` URL without a trailing slash |
| `audience` | yes | `<issuer host>/<account slug>`, the aud of the account's tokens |
| `space_id` | yes | the run space; at most 71 characters, so the longest subject fits `google.subject`'s 127 bytes |
| `worker_identities` | yes | exactly the keys `aws`, `azure` and `gcp`, each null or `{issuer, subject, audience, token_audience}`: what that pool's launcher presents to Google, `audience` being what it requests its token for and `token_audience` the token's `aud` |

## Outputs

`relying_parties` is what the deployment manifest carries: one entry per
relying party, `{cloud = "gcp", credential_issuing_path, worker_pool_cloud,
name, expect, grant, stack, principal, value = {locator, sha256}}`.
`worker_pool_cloud` is the pool a worker relying party is read from and
null elsewhere, `worker-untrusted` included, which every pool is refused;
`stack` is the stack whose runs a proof makes, `fed-gcp-worker-untrusted`
for `worker-untrusted`, whose provider trusts no launcher;
`locator` is the object's
`https://storage.googleapis.com/storage/v1/b/<bucket>/o/value?alt=media`
URL. The object's content is in no output.

`inventory` lists the buckets, the pool and the service accounts in the
hosting root's format. The providers go with the pool, the objects with
their bucket and the IAM members with what they are set on. The
[reaper](../../../../../docs/testing/provisioned-test-infrastructure.md#what-the-reaper-deletes-on-gcp)
searches the federation project as well as the lab project. It finds an
orphaned run's buckets by their owner label, and the pool and the service
accounts, which take no labels, by their IDs: the pool is
`iwfed-<short ID>` and each account's e-mail starts `iwfed-<short ID>-`.
It deletes an account only while its display name carries the owner.

## Tests

`internal/devtools/lab/relyingparty` loads this root and holds it to its
rules: every principal is written out to the character and every token is
exchanged and every impersonation and read decided as Google decides them,
every path pairs a grant with a refusal that differs only in what refuses
it, every principal reads only its own buckets, no output holds an object's
content, every ID fits Google's limits at the longest owner, the buckets
carry the owner's labels, and the inventory lists what the reaper deletes.
Its tests also evaluate altered copies of this root, each of which must
fail.
