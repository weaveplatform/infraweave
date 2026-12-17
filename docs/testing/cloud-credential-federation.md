# cloud-credential-federation

## What it proves

That real runs reach every cloud along each path infraweave offers,
whichever cloud hosts the deployment and whichever pool runs them. Each
hosting environment attaches an EKS, an AKS and a GKE pool and proves
every credential issuing path from runs on each worker pool cloud into
roles in each run deploys into cloud (`aws`, `azure`, `gcp`): all 27
combinations, none excluded.

- **`infraweave-issued-oidc-token`:** a run assumes a cloud role that
  trusts the deployment's issuer, with tokens the server signs with its
  cloud KMS key, and a phase that outlives its token federates again with
  the refreshed file;
- **`server-assumed-cloud-role`:** an integration whose role trusts the
  server's own cloud identity, the hosting environment's, including roles
  in the other two clouds;
- **`worker-assumed-cloud-role`:** an integration in worker mode, assumed
  by the identity of the pool the run executes on (EKS Pod Identity, AKS
  workload identity, GKE workload identity), into each of the three
  clouds.

Every refusal, such as a role whose condition names another space, is
refused by the cloud itself.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `aws` | none | `managed-cloud-platform` and the relying-party roots | not built |
| `azure` | none | `managed-cloud-platform` and the relying-party roots | not built |
| `gcp` | none | `managed-cloud-platform` and the relying-party roots | not built |

## Run trigger cadence

`weekly-if-changed`, with the other cloud capability profiles, each run
approved once by a maintainer, and skipped when nothing the capability
profile covers changed since its last pass. `pre-release` and
`manual-dispatch` always run.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never: pull requests run run credentials against `awsfake`, `entrafake` and `gcpfake` in the `run-credentials` parallel job partition |
| `main-publish`, `nightly-if-changed` | nothing |
| `weekly-if-changed`, `pre-release`, `manual-dispatch` | `aws/cloud-credential-federation`, `azure/cloud-credential-federation` and `gcp/cloud-credential-federation` |

## Provisioned test infrastructure and prerequisites

[`managed-cloud-platform`](provisioned-test-infrastructure.md#managed-cloud-platform)
applies the hosting environment's cloud deployment in its dedicated
account, then in each of the three clouds' dedicated accounts the worker
pool and the relying parties: roles and their trust of the deployment's
issuer, the hosting environment's server identity and all three pools'
identities, and one readable value per role, so each run proves which
role it holds. The `aws`, `azure` and `gcp` relying-party roots are built,
below, and no run applies any of them yet. The one-time roots
and their secrets come from [bootstrap](bootstrap.md). Everything
[`cross-cloud-workers`](cross-cloud-workers.md#provisioned-test-infrastructure-and-prerequisites)
needs applies. No cloud is optional.

### Server identities

The server on each hosting environment runs as one identity that outlives
every run: on `aws` the role `iw-workers-server`, on `azure` the
user-assigned identity `infraweave-lab-server`, on `gcp` the platform
service account. The cloud run writes its `cloud` section from the three
clouds' `serverIdentity` and `serverTrust` inputs, so it signs in to the
other two with no key or client secret:

| Server on | `cloud.aws` | `cloud.azure` | `cloud.gcp` |
|---|---|---|---|
| `aws` | `identity: default` | `identity: aws`, the dedicated tenant, the operator application's client ID | `identity: aws`, the dedicated project, `server_providers.aws`, the platform service account |
| `azure` | `identity: azure`, the `infraweave-azure-server` role, `audience` the operator application's client ID | `identity: default`, the dedicated tenant, `client_id` the server identity's client ID | `identity: azure`, the dedicated project, `server_providers.azure`, the platform service account, `audience` the operator application's client ID |
| `gcp` | `identity: gcp`, the `infraweave-gcp-server` role | `identity: gcp`, the dedicated tenant, the operator application's client ID | `identity: default`, the dedicated project |

On `azure` the server identity owns the applications integrations
register, through Microsoft Graph's `Application.ReadWrite.OwnedBy`; on
`aws` and `gcp` the operator application does, which
`workers-identity/azure` creates, single tenant and issuing v2.0 access
tokens, and grants that app role. The `server-cloud-trust`
prerequisite fails preflight, naming the missing input and the
maintainer step that supplies it, when any value of the hosting
environment's row is absent.

### Launcher identities

Each worker pool cloud's launchers, the worker controller's Pods, run as
one identity that outlives every run, which the worker pool deployment
binds to the controller's service account and declares as each
WorkerPool's identity:

| Launchers on | Identity | Bound by | Reaches AWS as |
|---|---|---|---|
| `aws` | the role `iw-workers-launcher` | an EKS Pod Identity association, which the deployment's teardown removes | the role itself, which also asks for web identity tokens for Entra ID and Google |
| `azure` | the user-assigned identity `infraweave-lab-launcher` | a federated identity credential named for the run's owner, for the cluster's OIDC issuer; the reaper removes one whose run is gone | the `infraweave-azure-launcher` role, `audience` the operator application's client ID |
| `gcp` | the service account `infraweave-lab-launcher` | Workload Identity Federation for GKE, which grants it to `iw-workers/workers-worker-controller` alone | the `infraweave-gcp-launcher` role |

The worker pool deployment outputs the launchers' provider, issuer,
subject and AWS principal as `launcher_identity`, which the cloud run
records in the manifest's workers entry, so a relying party trusts that
one principal. The cloud run writes each deployment's `launcher` from the
three clouds' `launcherIdentity` inputs, and the `launcher-cloud-identity`
prerequisite fails preflight, naming the missing input and the
maintainer step that supplies it, when a worker pool cloud's are
incomplete.

### Relying parties on `aws`

[`test/terraform/cloud/credential-federation/aws`](../../test/terraform/cloud/credential-federation/aws/README.md)
creates an IAM OIDC provider for the deployment's issuer and one role per
relying party, `<owner>-fed-<key>`, whose only permission is
`ssm:GetParameter` on its own String parameter `/<owner>/federation/<key>`,
which holds 32 random bytes as hex. Each refusing role's trust is its
granting twin's with one value changed:

| Credential issuing path | Granted | Refused |
|---|---|---|
| `infraweave-issued-oidc-token` | `token`: the issuer's tokens for the run space's `fed-aws-token` runs, with the account's audience | `token-other-space`: the same for the space `other-<owner>`, which no run is in |
| `server-assumed-cloud-role` | `server`: the hosting environment's server role with the external IDs of `fed-aws-server` | `server-other-stack`: the same for the stack `fed-aws-elsewhere` |
| `worker-assumed-cloud-role` | `worker-aws`, `worker-azure`, `worker-gcp`: each attached pool's launcher role with the custom external ID `<owner>-worker` | `worker-untrusted`: the account with an external ID no integration is given, so no launcher |

Its `relying_parties` output is what the deployment manifest carries: per
role the path, `expect`, the role ARN, the region and the custom external ID,
the parameter's name and its value's SHA-256, never the value. Its
`inventory` output lists the provider, the roles and the parameters, and the
[reaper](provisioned-test-infrastructure.md#what-the-reaper-deletes-on-aws)
deletes all three kinds by the owner tag. The unit tests in
`internal/devtools/lab/relyingparty` evaluate the root and hold each trust to
the requests a run sends.

### Relying parties on `azure`

[`test/terraform/cloud/credential-federation/azure`](../../test/terraform/cloud/credential-federation/azure/README.md)
creates, in the worker stages' resource group that `workers-identity/azure` keeps
(`resource_group_name`), a storage account named for the owner that allows no
shared keys and one private container per
relying party, each holding one blob of 32 random bytes as hex. Entra matches
a federated credential's issuer, subject and audience exactly, so a token
identity holds one credential per run type and scope of its stack. On the
server-assumed and worker-assumed paths a run acts as its Azure integration's
Entra application, which exists only once the run creates the integration, so
a gherkin step grants it the container at run time:

| Credential issuing path | Granted | Refused |
|---|---|---|
| `infraweave-issued-oidc-token` | `token`: an identity whose five credentials trust the issuer for the run space's `fed-azure-token` runs, Storage Blob Data Reader on its container | `token-other-stack`: the same credentials for the stack `fed-azure-elsewhere`, so Entra refuses the exchange |
| `server-assumed-cloud-role` | `server`: granted at run time to the application of `fed-azure-server`'s integration | `server-ungranted`: never granted, so Azure Storage refuses the read |
| `worker-assumed-cloud-role` | `worker-aws`, `worker-azure`, `worker-gcp`: granted at run time to the application of `fed-azure-worker-<worker pool cloud>`'s worker identity integration | `worker-ungranted`: never granted, whatever pool a run is on |

Its `relying_parties` output carries per container the path, `expect`, the
`grant`, the principal (an identity's client and tenant IDs, or the tenant,
subscription and container scope a step grants), the blob's URL and its
content's SHA-256, never the content. Its `inventory` output lists the account,
the identities and the role assignments, and never the group, which the root
only reads. `workers-identity/azure`'s CI identity applies and destroys it in
that group: Contributor there covers the account, its containers, the
identities and their credentials, and its conditioned assignment right covers
Storage Blob Data Reader and Storage Blob Data Contributor to service
principals; the applier writes the blobs as Storage Blob Data Contributor on
the account. The
[reaper](provisioned-test-infrastructure.md#what-the-reaper-deletes-on-azure)
finds an orphaned run's account and identities by their owner tag and the role
assignments through the account and its containers, and deletes the
assignments first. The unit tests
in `internal/devtools/lab/relyingparty` evaluate the root, write out every
subject and match each credential as Entra does.

### Relying parties on `gcp`

[`test/terraform/cloud/credential-federation/gcp`](../../test/terraform/cloud/credential-federation/gcp/README.md)
creates, in the federation project, one workload identity pool, `iwfed-<short ID>`,
with a provider per issuer a run's credential comes from, two service
accounts, and one bucket per relying party, each holding one object of 32
random bytes as hex. A run exchanges its token at the Security Token Service
through a provider, then reads the object as the federated principal or as
a service account it impersonates. Each refusal is its granting twin with
one value changed:

| Credential issuing path | Granted | Refused |
|---|---|---|
| `infraweave-issued-oidc-token` | `token-impersonated`: the `deployment` provider admits the issuer's tokens in the run space, and `fed-gcp-token`'s runs impersonate the token service account; `token-direct`: the same runs read as their federated principal | `token-other-space`: the provider for the space `other-<short ID>`, which no run is in, so the exchange is refused |
| `server-assumed-cloud-role` | `server`: granted at run time to `fed-gcp-server`'s dedicated service account | `server-ungranted`: never granted, so Cloud Storage refuses the read |
| `worker-assumed-cloud-role` | `worker-aws`, `worker-azure`, `worker-gcp`: each attached pool's provider admits only its launcher's identity, which impersonates the worker service account | `worker-untrusted`: Google's issuer with a subject no launcher has, so every pool's exchange is refused |

Its `relying_parties` output carries per relying party the path, `expect`,
the `grant`, the principal (the provider, the service account and, on the
worker path, the audience the launcher requests; or the project and bucket a
step grants), the object's URL and its content's SHA-256, never the content.
Its `inventory` output lists the buckets, the pool and the service accounts.
Google IAM cannot hold a grant on workload identity pools or service
accounts to names, so the right to create them in a project reaches every
one there. The root therefore applies into a federation project of its
own, which `landing-zone/gcp` creates beside the test project and where no
CI, reaper or key-encryption identity lives; `workers-identity/gcp`'s CI
service account administers pools, service accounts and buckets there and
nowhere else, and applies and destroys the root. The
[reaper](provisioned-test-infrastructure.md#what-the-reaper-deletes-on-gcp)
searches the federation project too, and finds an orphaned run's buckets
by their owner label and the pool and the service accounts by their
`iwfed-<short ID>` IDs. The unit tests in
`internal/devtools/lab/relyingparty` evaluate the root, exchange each token
as the Security Token Service does and decide each read as IAM does.

## Entry point

```sh
infraweave-lab run --hosting-environment aws --capability-profile cloud-credential-federation
infraweave-lab run --hosting-environment azure --capability-profile cloud-credential-federation
infraweave-lab run --hosting-environment gcp --capability-profile cloud-credential-federation
```

None of these is runnable yet, and no Make target or CI job calls them.

## System under test

The cloud deployment, reached at its public URL, and real OpenTofu runs
on each of the three pools, each with the run deploys into cloud's
provider from the registry. Onboarding alone signs in through the
runner's Dex, over the tunnel, and writes the tenants' key files;
gherkin feature scenarios authenticate with those key files and create
everything in the run space.

## Evidence

The run's journal: exact revisions and image digests, Cucumber counts
with every step passing, the cloud's audit records of each assumed
session (CloudTrail on `aws`; on `gcp` the Data Access audit logs of the
Security Token Service, IAM Credentials and Cloud Storage, which
`landing-zone/gcp` turns on in the federation project; the `azure` ticket
chooses its source), and the post-destroy inventory. Account and tenant
IDs are redacted.

The coverage the run copies out of the server's containers and the
workers' Pods before destroying them merges into `main`'s coverage
baseline.

## Cleanup and readback

Copy out coverage, then destroy in reverse, per cloud: the relying
parties, then the pool; the hosting environment's cloud deployment last.
Readback by owner tag or label shows no role, provider, parameter or key
the run owned.

## Pass, skip and fail rules

- Pass: every credential issuing path succeeds from every pool into every
  cloud with the expected role per phase, every refusal is the cloud's,
  and cleanup readback is clean.
- Fail: a missing credential or quota, any failed step, or a failed
  cleanup.
- Skip: none; a missing prerequisite fails.

## Cost and approval

Billable: the hosting environment's cloud deployment, three clusters and
the relying parties in all three clouds, for the run's length. A
maintainer approves each run once in the GitHub environment
`managed-cloud-platform`.

## Owning tickets

- FEDERATION-01 ([#1281](https://github.com/weaveplatform/infraweave/issues/1281)),
  FEDERATION-02 ([#1282](https://github.com/weaveplatform/infraweave/issues/1282)),
  FEDERATION-03 ([#1283](https://github.com/weaveplatform/infraweave/issues/1283)):
  the `aws`, `azure` and `gcp` relying-party roots.
- FEDERATION-04a ([#1289](https://github.com/weaveplatform/infraweave/issues/1289)) to
  FEDERATION-04c ([#1291](https://github.com/weaveplatform/infraweave/issues/1291)):
  the capability profile, its dimensions and its relying parties, and the
  three credential issuing paths on fakes and on the process target.
- FEDERATION-12 ([#1286](https://github.com/weaveplatform/infraweave/issues/1286)):
  a stable server identity the other two clouds trust.
- FEDERATION-13 ([#1288](https://github.com/weaveplatform/infraweave/issues/1288)):
  the product worker module's `launcher_identity` input, and the launcher
  identity each attached pool declares in a run on the fake provider.
- DEPLOY-06 ([#1773](https://github.com/weaveplatform/infraweave/issues/1773)) to DEPLOY-08 ([#1775](https://github.com/weaveplatform/infraweave/issues/1775)): the one-time roots' server and launcher
  identities built from the product's identity modules, and the grant
  steps on a cloud deployment.
- DEPLOY-09 ([#1292](https://github.com/weaveplatform/infraweave/issues/1292)) to
  DEPLOY-12 ([#1295](https://github.com/weaveplatform/infraweave/issues/1295)):
  the live runs on `aws`, `azure` and `gcp`, and the delivery proof.
