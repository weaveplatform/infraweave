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
| `aws` | [`test/lab/hosting-environments/aws/cloud-credential-federation.yaml`](../../test/lab/hosting-environments/aws/cloud-credential-federation.yaml) | `managed-cloud-platform` and the relying-party roots | proven live ([run 52019751263](https://github.com/weaveplatform/infraweave/actions/runs/52019751263), 2026-12-27) |
| `azure` | [`test/lab/hosting-environments/azure/cloud-credential-federation.yaml`](../../test/lab/hosting-environments/azure/cloud-credential-federation.yaml) | `managed-cloud-platform` and the relying-party roots | proven live ([run 52707675821](https://github.com/weaveplatform/infraweave/actions/runs/52707675821), 2026-12-30) |
| `gcp` | [`test/lab/hosting-environments/gcp/cloud-credential-federation.yaml`](../../test/lab/hosting-environments/gcp/cloud-credential-federation.yaml) | `managed-cloud-platform` and the relying-party roots | proven live ([run 52895237002](https://github.com/weaveplatform/infraweave/actions/runs/52895237002), 2026-12-31) |

Each file declares the three dimensions, `credential-issuing-path`,
`worker-pool-cloud` and `run-deploys-into-cloud`, with all three values
each: a grid of 27 combinations, none excluded. Its gherkin feature file is
[`test/acceptance/features/cloud/cloud_credential_federation.feature`](../../test/acceptance/features/cloud/cloud_credential_federation.feature),
in which every combination is one gherkin feature scenario tagged
`@credential-issuing-path:<path>`, `@worker-pool-cloud:<cloud>` and
`@run-deploys-into-cloud:<cloud>`. `cloud-credential-federation` is the last
capability profile each `environment.yaml` lists, so a whole run proves it
on a deployment the other capability profiles have already used.

## Run trigger cadence

`weekly-if-changed`, with the other cloud capability profiles, each run
approved once by a maintainer, and skipped when nothing the capability
profile covers changed since its last pass. `pre-release` and
`manual-dispatch` always run.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never as a capability profile: the gherkin feature file runs on the local machine against `awsfake`, `entrafake` and `gcpfake` in the `run-credentials` parallel job partition |
| `main-publish`, `nightly-if-changed` | nothing |
| `weekly-if-changed`, `pre-release`, `manual-dispatch` | `aws/cloud-credential-federation`, `azure/cloud-credential-federation` and `gcp/cloud-credential-federation` |

## Gherkin feature scenarios

The gherkin feature file holds, for each of the three credential issuing
paths, `Scenario Outline`s of granted runs and of refused runs whose
`Examples:` blocks of one row give each combination of worker pool cloud
and run deploys into cloud one granted and one refused row: 54 rows.
`infraweave-issued-oidc-token`'s granted rows reach `token` on `aws` and
`azure`, `token-direct` from `gcp` pools and `token-impersonated` from
the others on `gcp`, and its refused rows reach `token-other-space` on
`aws` and `gcp` and `token-other-stack` on `azure`. The two granting
`gcp` relying parties share the stack `fed-gcp-token`, and a
gherkin feature scenario holds one stack, so each is proven from some pools.
The assumed-role paths read `server` and `worker-<worker pool cloud>`,
and are refused by the cloud's refusing relying party of the path:

| Credential issuing path | `aws` | `azure` | `gcp` |
|---|---|---|---|
| `server-assumed-cloud-role` | `server-other-stack` refuses the server when the stack attaches its AWS integration, and the attachment answers 422 naming the role | `server-ungranted` refuses the read of the integration's application | `server-ungranted` refuses the read of the stack's service account |
| `worker-assumed-cloud-role` | `worker-untrusted` refuses the launcher, and the run fails in preparation naming the integration | `worker-ungranted` refuses the read of the integration's application | `worker-untrusted` refuses the launcher's exchange, and the run fails in preparation naming the integration |

Every step is target-neutral; `TestUnitTheFederationFeatureUsesNoProcessOnlyStep`,
`TestUnitEveryFederationExampleNamesItsThreeDimensions` and
`TestUnitTheGridHasAGrantingAndARefusingExampleForEveryCombination` in
`test/acceptance` hold the file to that and to one granted and one
refused row per combination.

A run proves which relying party admitted it by what it read. Its stack,
named with the relying party's `stack` slug in the run space, tracks a
repository holding one `terraform_data` resource,
[`federation-read.sh`](../../test/fixtures/federation/federation-read.sh)
and each cloud's exchange script, and its `beforePlan` and `beforeApply`
hooks run `federation-read.sh` with the variables a context attached to
the stack sets. On the token path the script exchanges the run's token as the
cloud's SDK does; on the assumed-role paths it takes the credential the
product handed the run: an AWS session, which `GetCallerIdentity` names,
an Azure client secret or worker assertion, which it exchanges at Entra
ID, or a Google Cloud access token, which `tokeninfo` names. It reads
the relying party's value with the credential it got, using curl alone
(`ssm:GetParameter` signed with `curl --aws-sigv4`, Get Blob with a
storage token, or `objects.get` with an access token), and prints
`federation: admitted <principal>` and `federation: value sha256 <hash>`,
or `federation: refused <code>`, never a token, a credential or the
value; `TestAccFederationReadScriptPrintsNoSecret` runs it in the
OpenTofu runner image against the fakes and scans its output. The
verdict step reads the run's `PLANNING` log, holds the principal and hash
to the relying party's, and appends the admission to `admissions.json`.
A relying party no step grants must refuse the read of a run that signed
in: a refused sign-in fails the step, since it proves nothing about the
grant.
The AWS outlines whose runs apply trigger a tracked run, confirm it once
it is `UNCONFIRMED` and wait for `FINISHED`; their verdict step holds both
the `PLANNING` and the `APPLYING` log to the principal and hash, and on
the local machine requires the fake to have served the value to the
principal in each phase.

| Step | Local machine | Cloud hosting environment |
|---|---|---|
| the servers and the launchers hold the cloud identities | gives the servers the fakes' AWS session, Entra ID application and Google Cloud service account, and each pool's launcher its worker pool cloud's host identity, which the other two clouds' fakes trust | the deployment's own; the step does nothing |
| a stack with an integration | creates the stack and its AWS, Azure or Google Cloud integration on the server-assumed or worker-assumed path, consenting the Azure application in `entrafake` | the same, with the manifest's tenant and subscription, consenting the Azure application (`POST /v1.0/servicePrincipals`) as the grant principal the manifest's `federation.azure.grantClientId` names, with the federated token in `AZURE_FEDERATED_TOKEN_FILE`, whether or not a later step grants it; one a worker signs in as is given 30 seconds for its federated credential to propagate |
| the grant at run time | grants the integration's application the container in `entrafake`, or its service account the bucket in `gcpfake`; a relying party not granted at run time fails the step | on `azure`, as the grant principal, assigns the service principal of the integration's application Storage Blob Data Reader on the relying party's container; on `gcp`, as the run's Google Cloud identity, adds `roles/storage.objectViewer` for the integration's service account to the bucket's policy under the etag it read, trying again for up to two minutes while Google Cloud answers that the account does not exist yet; a relying party not granted at run time fails the step |
| the relying parties of a cloud | serves `awsfake`, `entrafake` and `gcpfake`, holding the relying parties of `test/fixtures/federation/<cloud>/relying-party-<name>.json`, each with a value of random content only its principal reads | the manifest's `relyingParties` of that cloud; none fails the step |
| a worker pool on a worker pool cloud | creates a pool whose launcher holds that cloud's fake host identity, which the pool declares | attached pool 1 of that cloud |
| the stack of a relying party | the fakes' endpoints | the cloud's own endpoints; a gherkin feature scenario holds the stack's slug until it ends, since parallel ones share one server |
| the verdict | the log, and the fake's record of the exchange and the read | the log |

The release index steps of the background serve the recorded indexes on
the local machine, where a run resolves its OpenTofu version from them,
and leave a deployment its own.

## Provisioned test infrastructure and prerequisites

[`managed-cloud-platform`](provisioned-test-infrastructure.md#managed-cloud-platform)
applies the hosting environment's cloud deployment in its dedicated
account, then in each of the three clouds' dedicated accounts the worker
pool and the relying parties: roles and their trust of the deployment's
issuer, the hosting environment's server identity and all three pools'
identities, and one readable value per role, so each run proves which
role it holds. Each `environment.yaml` lists one `credential-federation`
root per run deploys into cloud,
`test/terraform/cloud/credential-federation/<cloud>`. A run that selects
`cloud-credential-federation`, as a run of every capability profile does,
applies the root of each run deploys into cloud it selects as a stage of
that cloud, once onboarding and every worker pool cloud's attach have
passed and before any gherkin feature scenario starts. Its state is kept at
`runs/<owner>/<cloud>/credential-federation/` in the run-state store. Every
root takes `ownership`, `issuer` (the deployment's public URL), `audience`
(the issuer's host and the account's slug, `<host>/<account>`) and
`space_id` (the run space onboarding created). The `aws` root also takes
the account's slug, the server's principal, each attached pool's launcher
principal and, when the aws inputs name them, the CI role's `role_scope`
and the `landing_zone_role_arn`. The `azure` root takes the subscription and
the worker stages' resource group. The `gcp` root takes the federation
project's ID and number, `federation_project_id` and
`federation_project_number` of the gcp inputs, which fail the stage
naming both when either is absent, and what each attached pool's launchers present to Google. A pool
cloud that never attached is `null`, so its root creates no worker relying
party for it. The run holds each root's `relying_parties` output to that
cloud's relying parties and journals it and the root's `inventory` under
the cloud. The one-time roots
and their secrets come from [bootstrap](bootstrap.md). Everything
[`cross-cloud-workers`](cross-cloud-workers.md#provisioned-test-infrastructure-and-prerequisites)
needs applies. No cloud is optional.

### Server identities

The server on each hosting environment runs as one identity that outlives
every run, each built by a product identity module in its
`workers-identity` root: on `aws` the role `iw-workers-server`
(`aws/server-identity`), on `azure` the user-assigned identity
`infraweave-lab-server` (`azure/server-identity`), on `gcp` the platform
service account. Their roles on AWS for the `azure` and `gcp` servers come
from `aws/cross-cloud-role`, the operator application from
`azure/operator-application`, and the Google grants from
`gcp/integration-project`. The cloud run writes its `cloud` section from
the three clouds' `serverIdentity` and `serverTrust` inputs, so it signs
in to the other two with no key or client secret:

| Server on | `cloud.aws` | `cloud.azure` | `cloud.gcp` |
|---|---|---|---|
| `aws` | `identity: default` | `identity: aws`, the dedicated tenant, the operator application's client ID | `identity: aws`, the integration project, `server_providers.aws`, the installation service account |
| `azure` | `identity: azure`, the `infraweave-azure-server` role, `client_id` the identity's own and `audience` the operator application's client ID | `identity: azure`, the dedicated tenant, `client_id` the operator application's client ID | `identity: azure`, the integration project, `server_providers.azure`, the installation service account, `audience` the operator application's client ID |
| `gcp` | `identity: gcp`, the `infraweave-gcp-server` role | `identity: gcp`, the dedicated tenant, the operator application's client ID | `identity: default`, the integration project |

On every hosting environment the server signs in to Entra ID as the
operator application, which `workers-identity/azure` creates, single
tenant and issuing v2.0 access tokens, with one federated credential per
server identity and Microsoft Graph's `Application.ReadWrite.OwnedBy`, so
it owns the applications integrations register. No server identity holds
a Graph permission, and no federated credential on the operator
application or a server identity admits the `managed-cloud-platform` job:
a run deletes what its integrations created through the server's API.

The servers create Google Cloud integrations' service accounts in the
integration project, a project of its own that `landing-zone/gcp`
creates, where they alone hold Service Account Admin and Token Creator:
the `gcp` server as the platform service account, and the `aws` and
`azure` servers as the installation service account
`infraweave-lab-installation`, which they impersonate through the servers
pool's provider of their own identity. `landing-zone/gcp`'s main
project grants neither role. The `server-cloud-trust` prerequisite fails preflight, naming the
missing input and the maintainer step that supplies it, when any value of
the hosting environment's row is absent.

### Launcher identities

Each worker pool cloud's launchers, the worker controller's Pods, run as
one identity that outlives every run, but on `azure`, where the pools
declare the run's own cluster's service account; each is built as the product's
`deploy/terraform/examples/<cloud>/worker-pool-launcher-identity` builds a
customer's, which the worker pool deployment binds to the controller's
service account and passes to the product worker module as
`launcher_identity`, so every WorkerPool declares it:

| Launchers on | Identity | Bound by | Reaches AWS as |
|---|---|---|---|
| `aws` | the role `iw-workers-launcher` | an EKS Pod Identity association, which the deployment's teardown removes | the role itself, which may assume the `iw-lab-*-fed-*` roles and asks for web identity tokens for Entra ID and the federation project's `worker-aws` providers alone; it sits outside the stage boundary, and CI may only pass and read it |
| `azure` | the controller's Kubernetes service account, by the run's cluster's OIDC issuer, which Azure and Google Cloud trust; the user-assigned identity `infraweave-lab-launcher` for AWS | the workload identity webhook, which projects the service account's token; for AWS, a federated identity credential named for the run's owner, for that issuer and service account; the reaper removes one whose run is gone | the `infraweave-azure-launcher` role from `aws/cross-cloud-role`, `audience` the operator application's client ID |
| `gcp` | the service account `infraweave-lab-launcher` | Workload Identity Federation for GKE, which grants it to `iw-workers/workers-worker-controller` alone | the `infraweave-gcp-launcher` role from `aws/cross-cloud-role` |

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

On a cloud deployment the grant at run time is made as `workers-identity/azure`'s
grant principal, an Entra application of that root, which stands in for a customer's administrator: it owns no application
and holds no Graph permission, and the job signs in as it with the same
GitHub token as the CI identity. A custom directory role whose one
permission is `microsoft.directory/servicePrincipals/create` lets it
consent to an integration's application, and Role Based Access Control
Administrator on the worker group, conditioned to assignments of Storage
Blob Data Reader to service principals, lets it assign the reader role on
the relying party's container. No step signs in as the operator
application, which owns the integrations' applications, or as a server
identity. `TestUnitTheGrantPrincipalMayAssignOnlyTheReaderRole` in
`internal/devtools/lab/bootstrap` holds the root to that.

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

On a cloud deployment the grant at run time is made as the run's Google
Cloud identity, `workers-identity/gcp`'s CI service account, whose
Storage Admin in the federation project, which applying this root needs,
already reads and writes a bucket's policy: the step adds
`roles/storage.objectViewer` for the integration's service account and
nothing else.

## Entry point

```sh
infraweave-lab run --hosting-environment aws --capability-profile cloud-credential-federation
infraweave-lab run --hosting-environment azure --capability-profile cloud-credential-federation
infraweave-lab run --hosting-environment gcp --capability-profile cloud-credential-federation
```

Three flags narrow a run to part of the grid, each repeatable or
comma-separated: `--credential-issuing-path`, `--worker-pool-cloud` and
`--run-deploys-into-cloud`. `--run-deploys-into-cloud` also narrows the
credential-federation roots the run applies to those clouds'. A narrowed
run proves less than the capability profile, so its `result.json` lists
what narrowed it and no commit status reports it.

`controls managed-cloud-platform` runs the capability profile on the fake
provider in each hosting environment's whole run: it applies the fixture
credential-federation root of every run deploys into cloud after attach and
destroys them first at teardown. Its stand-in `go test` records the
admissions the gherkin feature scenarios record against the fixture
root's relying parties, which carry the real roots' names, so all 27
combinations are `proven` and the capability profile passes; the control
holds `combinations.json` to 27 `proven` records.
The `<cloud> · managed-cloud-platform` jobs of `cloud-hosting-environments.yml`
run it live.

## System under test

The cloud deployment, reached at its public URL, and real OpenTofu runs
on each of the three pools, each with the run deploys into cloud's
provider from the registry. Onboarding alone signs in through the
deployment's Dex and writes the tenants' key files;
gherkin feature scenarios authenticate with those key files and create
everything in the run space.

## Evidence

The run's journal: exact revisions and image digests, Cucumber counts
with every step passing, and the post-destroy inventory. Account and
tenant IDs are redacted.

The deployment manifest carries every run deploys into cloud's relying
parties as `relyingParties` and, beside it, `federation`: azure's tenant,
subscription, the client ID of the operator application that owns the
applications the server creates, which no step signs in as, and the
client ID of the grant principal the grant steps sign in as, and gcp's
federation project, which the grant steps need.

The capability profile's directory, `profiles/cloud-credential-federation/`,
holds three files, and `INFRAWEAVE_TEST_FEDERATION_EVIDENCE` names it to the
go test:

- **`admissions.json`**, which the gherkin steps append to: a list of
  `{credentialIssuingPath, workerPoolCloud, runDeploysIntoCloud,
  relyingParty, expect, run, valueSHA256}`, one per run a relying party
  admitted (`granted`) or refused (`refused`). A missing file means no
  admissions; a malformed one fails the capability profile.
- **`combinations.json`**, one record per combination of the run's grid,
  `{credentialIssuingPath, workerPoolCloud, runDeploysIntoCloud, outcome}`.
  A combination is `proven` when a granted admission read the value of a
  relying party of its cloud and path, of its worker pool cloud or of every
  one, that the manifest says grants, its SHA-256 the manifest's, and a
  refused admission refused one of its runs; otherwise it is `missing`. Any
  missing record fails the capability profile, which names each. An
  un-narrowed run has 27 records.
- **`audit.json`**, written after the tests: for each proven combination
  into `aws` or `gcp`, the cloud audit records of its runs, waited for up to
  15 minutes; the run prints how many are still pending after each read, and
  stops waiting for a cloud whose audit log cannot be read at all. On
  `aws` they are
  CloudTrail's of the run's region and of `us-east-1`, where launchers
  outside AWS sign in, matched by the granted runs' IDs or, on
  `infraweave-issued-oidc-token`, by the stack the token's subject names; on `gcp` they are the Data Access audit logs of the Security Token
  Service, IAM Credentials and Cloud Storage in the federation project,
  matched by the stack a run's own token names and by the object a granted
  call read, since the service account a server or a launcher acts as names
  neither. A refused call is
  never a record, and the job log says why a log was not read. A
  combination without a record is `audit pending`, which the run's summary
  shows and which fails nothing. The clouds' account identifiers are
  redacted. `azure` keeps no audit log a run reads, so
  its combinations rest on the value's hash alone.

A cloud run keeps `combinations.json` and `audit.json` for 14 days in its
`cloud-<hosting environment>-evidence` artifact.

The coverage the run copies out of the server's containers and the
workers' Pods before destroying them merges into `main`'s coverage
baseline.

## Cleanup and readback

Copy out coverage, then destroy in reverse: the credential-federation
stages first, the last applied first, then each cloud's pool, and the
hosting environment's cloud deployment last. Readback by owner tag or
label, which covers each credential-federation stage's inventory, shows no
role, provider, parameter, container, bucket or key the run owned.

The principals the server creates for integrations, an Entra application
per Azure integration and a service account per stack's Google Cloud
integration, are no stage's. The gherkin feature scenarios' After hooks
delete the integrations they create, and the product deletes each
integration's principal with it; the reaper's
[principal sweep](provisioned-test-infrastructure.md#the-integration-principals-the-reaper-deletes)
removes those of a run that died first.

## Pass, skip and fail rules

- Pass: every credential issuing path succeeds from every pool into every
  cloud with the expected role per phase, every refusal is the cloud's,
  `combinations.json` holds no `missing` record, and cleanup readback is
  clean. An `audit pending` combination fails nothing.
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
