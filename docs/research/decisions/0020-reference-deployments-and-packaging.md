# 0020: Reference deployments and packaging

Status: Accepted

## Context

infraweave is self-hosted software, so how it is built, shipped, installed
and upgraded is part of the product. Self-hosted Spacelift sets the bar
([24](../reference/24-self-hosted-reference.md)):
- **One binary.** Every backend process is the same binary, started with a
  different subcommand: a stateless server, a stateless drain that consumes
  the queues and fires cron, and an optional VCS gateway
  ([24 section 2.1](../reference/24-self-hosted-reference.md#21-process-inventory)).
- **Two hard dependencies.** PostgreSQL and object storage are required. The
  queue, encryption and the worker broker each have a built-in form
  ([24 section 3](../reference/24-self-hosted-reference.md#3-external-dependencies)).
- **Reference artefacts.** A Helm chart and Terraform modules for ECS, EKS,
  AKS and GKE, plus an on-prem path on any Kubernetes cluster with
  S3-compatible storage
  ([24 section 6](../reference/24-self-hosted-reference.md#6-the-four-reference-deployments-compared)).
- **Upgrades.** Zero-downtime rollouts with migrations at start, and module
  majors tied to application versions, which the upgrade notes have to call
  out one by one
  ([24 section 9](../reference/24-self-hosted-reference.md#9-upgrades-the-v2-to-v3-kit-and-what-changed)).

This record decides packaging and deployment: the artefacts, how the
process modes of decision 0004 are deployed, the reference deployments, and
the upgrade rules. Decision 0004 owns the code structure and the process
modes. Decisions 0005 (persistence and object
storage), 0008 (workers and runner images), 0012 (the VCS agent) and 0013
(keys) own the behaviour that the artefacts carry.

## Decision

### Two binaries, one server binary with several process modes

The repository builds two Go binaries with `CGO_ENABLED=0`. Their code
layout is decision 0004's. Release builds of both set `GOFIPS140=certified`,
so every released binary and image carries the CMVP-validated Go
Cryptographic Module and runs in FIPS 140-3 mode by default
([0013](0013-secrets-at-rest.md#fips-140-3)).

- **`infraweave`** (`cmd/infraweave`) is every operator and worker
  process. Each process is a subcommand of it:

| Subcommand | Runs | State | Listeners |
|---|---|---|---|
| `infraweave serve` | the API process mode (table below) | stateless | API and admin |
| `infraweave scheduler` | the scheduler process mode (table below) | stateless | admin only |
| `infraweave all` | `serve` and `scheduler` in one process, for single-node installs | stateless | API and admin |
| `infraweave launcher` | Docker launcher: registration, work delivery and run containers (decision 0008) | private local recovery cache | admin only |
| `infraweave worker-controller` | Kubernetes worker pool/slot/Pod lifecycle over the same protocol (P14 intended addition) | non-secret CRD status and Lease; ephemeral preparation cache | admin only |
| `infraweave runner` | hidden; the runner, which executes a run's phases inside the run container (decision 0008) | none | none |
| `infraweave vcs-agent` | the VCS agent (decision 0012) | none | admin only |
| `infraweave flows-agent` | Flows app execution ([0018](0018-flows-runtime.md)) | none | admin only |
| `infraweave migrate up`, `infraweave migrate status` | the schema migrations of decision 0005, then exit | none | none |
| `infraweave version` | build information from `internal/platform/buildinfo` | none | none |
| `infraweave auth hash-password` | the break-glass password hash of decision 0006, then exit | none | none |
| `infraweave secrets generate-kek`, `rewrap`, `rotate` | the key operations of decision 0013, then exit | none | none |

- **`infraweavectl`** (`cmd/infraweavectl`) is the client CLI over
  `pkg/sdk`: the commands that replace spacectl, including
  `infraweavectl mcp` ([0019](0019-ai-provider-boundary.md)). Its design is
  outside this record.

Operators and workers download `infraweave`; users download `infraweavectl`.

Server process modes:

| Process mode | Does | Scales on |
|---|---|---|
| `serve` | The REST API, the console's assets ([0023](0023-console.md)), inbound VCS webhooks, the registry protocol ([0014](0014-module-and-provider-registry.md)), the state backend (decision 0010), `/mcp` ([0019](0019-ai-provider-boundary.md)), the worker long-poll endpoints (decision 0008), the VCS agent endpoints ([0012](0012-vcs-integration-model.md)), the Flows endpoints and agent gateway ([0018](0018-flows-runtime.md)), and the launcher downloads below | request rate and CPU |
| `scheduler` | The consumers of the persistent work queue (decision 0011), including the outbox, the scheduler ticker and cron, event delivery ([0015](0015-events-notifications-webhooks-audit.md)) and notification policies | queue depth |

- **Single node.** `infraweave all` is a complete installation in one
  process.
- **VCS agents.** The VCS agent's long-poll endpoints are part of `serve`
  (decision 0012). They become a process mode of their own only if their
  connections need their own scaling, as decision 0004 states.
- **Coordination.** Process modes never coordinate through process memory. Any
  number of `serve` and `scheduler` replicas may run against one database, so
  every process mode relies on decision 0011's claims and decision 0005's
  multi-replica rules.

Listeners:

| Setting | Default | Serves | Exposure |
|---|---|---|---|
| `server.listen` | `:8080` | `serve` traffic | behind the ingress or load balancer; TLS ends there or at `server.tls` |
| `server.admin_listen` | `:9090` | `/livez`, `/readyz`, `/startupz`, `/metrics`, `/metrics/accounts` ([0017](0017-observability-and-health.md)) | cluster-internal only; the chart's `NetworkPolicy` admits only the namespaces in `metrics.allowedNamespaces` |

### Artefacts

| Artefact | Content | Published as |
|---|---|---|
| Release archives | `infraweave` for `linux`, `darwin` and `windows` on `amd64` and `arm64` (the Makefile's `PLATFORMS`), `SHA256SUMS`, a Sigstore bundle per file | GitHub release assets |
| Server image | `infraweave` built with `GOFIPS140=certified` at `/usr/local/bin/infraweave` on the worker image's base, `gcr.io/distroless/static-debian13:nonroot` pinned by digest, whose system CA roots verify TLS to the database and cloud services; user `65532`, read-only root file system, no shell; `ENTRYPOINT ["/usr/local/bin/infraweave", "all"]`, so a single-node deployment passes only `--config`, and a deployment of `serve` and `scheduler` apart, such as the `infraweave` chart's, replaces the entrypoint per process mode; exposes `server.listen`'s and `server.admin_listen`'s defaults, 8080 and 9090; built from `deploy/docker-bake.hcl` with the worker image's binaries | `ghcr.io/weaveplatform/infraweave:<version>`, multi-arch |
| Worker image | `infraweave` built with `GOFIPS140=certified` at `/usr/local/bin/infraweave` on `gcr.io/distroless/static-debian13:nonroot` pinned by digest, user `1983`, no shell; the worker controller's image and each run Pod's bootstrap image, built from `deploy/docker-bake.hcl` | `ghcr.io/weaveplatform/infraweave-worker:<version>`, multi-arch |
| Runner images | Built from the repository's runner image definitions under `deploy/images/` as the `runner-<kind>` targets of `deploy/docker-bake.hcl`, one per vendor, whose contents decision 0008 defines: the tools a phase's shell needs and pinned verified Terraform/OpenTofu CLIs. `infraweave-image runner` records, verifies and promotes them. The application and acceptance harness consume the same published immutable digests; explicit requested versions retain signed verified acquisition and read-only overrides (0016) | `ghcr.io/weaveplatform/infraweave-runner-<vendor>:<version>` |
| First-party Flows apps | One OCI image per app version, a Go program on `pkg/flows/appsdk` that serves the `App` service ([0018](0018-flows-runtime.md)) | Multi-arch images under `ghcr.io/weaveplatform`, listed in infraweave's first-party app registry |
| Helm chart | `infraweave` (`serve` and `scheduler`) and `infraweave-workers` (`infraweave worker-controller`) | `oci://ghcr.io/weaveplatform/charts/<chart>:<version>` |
| Terraform modules | `deploy/terraform/modules/<cloud>` (see reference deployments) | Git source in this repository at the release tag |
| Compose file | `deploy/compose/compose.yaml` | Release asset |

- **Signing.** Every image and archive is signed with keyless Sigstore
  signatures from the owning release workflow's GitHub OIDC identity. Every image
  carries SLSA provenance and an SPDX SBOM as attestations. Verification
  pins the certificate identity to `release-please.yml` on `main` and the
  issuer to `https://token.actions.githubusercontent.com`. Runner environments use
  `runner-images.yml` on `main`; their bootstrap previews have a separately
  recorded feature-branch identity and are signed again by main before promotion.
  The worker image and the `infraweave-workers` chart use `worker-artifacts.yml`
  on `main`, which `release-please.yml` calls for each release; the release's
  `worker-artifacts.json` asset records their digests, the binaries' SHA-256
  and the runner image digests the release pins. The server image uses
  `server-image.yml` on `main`, which `release-please.yml` also calls; the
  release's `server-image.json` asset records its digest, platforms,
  entrypoint, ports and the binaries' SHA-256, and is what a deployment pins
  its image from. A publication of either workflow without a version, a
  dispatch or a call from another workflow of this repository on `main` or a
  `cloud-run/*` branch, publishes a preview of the commit its run is on and
  also each image's `-cover` twin, `<repository>:<version>-cover`, whose
  binaries are instrumented for coverage, for test deployments that collect
  coverage; the run's artifact holds `images.json`, which names both by
  digest. Each publication is signed with its workflow's identity at its
  run's ref, so releases and `main`'s previews keep the
  `…@refs/heads/main` identity, and a branch preview carries its branch's,
  which its contract records and which never verifies as `main`. A release
  publishes no instrumented image.
- **Versioning.** release-please produces one version for the binary, the
  application image, both charts, the modules and the compose file. Runner
  environments release independently when their upstream tools, base or packages
  change: `<baked-tool-version>-r<N>` for Terraform/OpenTofu/Pulumi/Ansible
  environments and `r<N>`
  for the minimal test-support fixture. Build inputs and resolved digest outputs
  are separate. The application and acceptance harness consume the same committed
  digest pins; retained released digests support rollback. A chart's
  `version` equals its `appVersion`. Modules take the version through
  their Git `ref`, so no separate compatibility table between module and
  application versions exists.
- **Image references.** The `infraweave` chart references images by tag and
  accepts `image.digest`. When a digest is set, the tag is ignored. The
  `infraweave-workers` chart takes digests only, and its published package's
  default values carry the digest of its version's worker image.
- **Additional tools.** A process mode that needs a binary beside `infraweave`, such
  as `git` for raw-git sources, gets it only if its owning decision names
  it. The image then switches to a distroless base that carries that tool,
  and the change is recorded here. Go-native libraries are preferred.

### Launcher distribution

The `serve` process mode serves the `infraweave` Linux binaries of its own version, which workers run as `infraweave launcher`:
- `GET /downloads/launcher/<version>/linux-<arch>`, for `amd64` and `arm64`;
- `GET /downloads/launcher/<version>/SHA256SUMS`;
- the matching Sigstore bundles.

The server image carries both Linux binaries, the sums and the bundles under
`/usr/share/infraweave/launcher/`, so an air-gapped install has nothing to
upload. Launchers run on Linux hosts only, so no other platform is served.
VM-based workers download from the server they register with and verify the
checksum and the signature before running. They never need egress to a
vendor download host. Kubernetes bootstrap uses the same-version infraweave image to copy this static
binary into a Pod-local volume; the run uses its selected published runner image.
The worker chart runs `infraweave worker-controller`, never a Docker daemon.

### Configuration in deployments

- **One file.** Every artefact passes configuration as infraweave's strict
  YAML file (`--config`), and secrets as environment variables or files the
  file references. The chart renders `values.config` into a `ConfigMap`, so
  a key that infraweave does not know fails the pod at start rather than
  being ignored.
- **Public URL.** `server.public_url`, required when the `serve` process mode runs,
  is the HTTPS origin that clients and workers use. Every absolute URL
  infraweave emits derives from it: the registry host
  ([0014](0014-module-and-provider-registry.md)), webhook and Slack
  callbacks ([0015](0015-events-notifications-webhooks-audit.md)), the token
  issuer of decision 0006, and the launcher downloads. The chart sets it
  from `ingress.host`, and the cloud modules from their DNS name input.
- **Strict chart values.** `values.schema.json` sets
  `additionalProperties: false` at every level, so `helm install` rejects a
  misspelt value.
- **Secrets.** The database URL, object-store credentials (when workload
  identity is not used), the local key of decision 0013, and the operator
  keys of decision 0006 (`auth.operator.keys`) come from `secrets.existingSecret` or from
  the cloud's secret store through the CSI driver. The chart never writes a
  secret value into a `ConfigMap`.

### Reference deployments

Every reference deployment lives under `deploy/` and runs the same
subcommands:

| Reference | Compute | PostgreSQL | Object storage | Key root (decision 0013) | Identity for storage and keys | Server identity to AWS and Entra ID (`cloud.aws.identity`, `cloud.azure.identity`) |
|---|---|---|---|---|---|---|
| `deploy/compose` | one `infraweave all` plus one `infraweave launcher` on Docker | `postgres` container, volume | local disk volume (decision 0005) | local key file | none | `default`: the AWS SDK's chain and the Azure SDK's environment |
| `deploy/helm` on any Kubernetes | chart Deployments | operator-supplied | any driver of decision 0005: S3-compatible, Cloud Storage, Blob Storage or a local persistent volume | local key in a Secret | none | `default`; `gcp` on GKE (see [Hosting on Google Cloud](#hosting-on-google-cloud)); `azure` for AWS on AKS, `aws` or `platform` for Entra ID on EKS (see [Hosting across AWS and Azure](#hosting-across-aws-and-azure)) |
| `deploy/terraform/modules/aws` | EKS, Auto Mode | RDS for PostgreSQL, Multi-AZ, IAM authentication | S3, one bucket with store prefixes | AWS KMS | EKS Pod Identity | `default`: EKS Pod Identity for AWS; `aws`: the Pod's role's web identity token for Entra ID, with no client secret ([Hosting across AWS and Azure](#hosting-across-aws-and-azure)) |
| `deploy/terraform/modules/azure` | AKS | Azure Database for PostgreSQL Flexible Server, private access, Entra authentication | Blob Storage, one account | Azure Key Vault key | Microsoft Entra Workload ID | `azure`: the workload identity's token for AWS, with no AWS key, and for Entra ID a client assertion of the operator application, with no client secret ([Hosting across AWS and Azure](#hosting-across-aws-and-azure)) |
| `deploy/terraform/modules/gcp` | GKE Autopilot, private nodes | Cloud SQL for PostgreSQL, private IP, IAM authentication | Cloud Storage | Cloud KMS | GKE Workload Identity Federation | `gcp`: the service account's ID token, with no AWS key or client secret ([Hosting on Google Cloud](#hosting-on-google-cloud)) |

Every reference deployment that serves Azure or Google Cloud integrations
signs in to Entra ID as the installation's one operator application and
creates Google service accounts in a project of their own, whatever cloud
it runs on ([Installation identities](#installation-identities)).

Rules every cloud module follows:

- **Inputs.** It takes a network (or creates one when `create_network` is
  true), a DNS name, and a certificate source. It creates object storage
  for decision 0005's logical stores: one bucket with store prefixes by default, or one bucket per store when `separate_buckets`
  is true. It also creates a database at decision 0005's version floor,
  the key, the cluster, and a `helm_release` of the chart.
- **Database sizing.** It sets PostgreSQL's `max_connections` to at least
  the sum over server replicas of `database.max_conns` plus one listening
  connection (decision 0005), plus 20% headroom. For two servers
  with the default pool of 20 connections each the database has at least
  4 GB of memory, a cautious figure from the lab and not a measured limit.
  It puts no transaction-mode pooler in front of the database.
- **Images.** It pins the chart and images to the module's own release.
- **No static credentials.** Workloads use the cloud's workload identity,
  one identity per process mode, which the module's `server-identity`
  submodule creates or takes ([Installation identities](#installation-identities)),
  with least privilege: `scheduler` deletes expired
  objects and `serve` does not, because `serve` holds no delete
  ([0005](0005-persistence-postgresql.md#object-storage)). Object storage is
  private, and browsers and workers reach it through pre-signed URLs only.
  The database is reached with `database.iam_auth` set to the module's
  cloud, so no database password exists either.
- **Least privilege per process mode.** Each identity is granted exactly:

  | Grant | `serve` | `scheduler` |
  |---|---|---|
  | AWS S3 | `s3:GetObject`, `s3:PutObject`, `s3:AbortMultipartUpload` on the bucket's objects, and `s3:ListBucket` on the bucket | the same plus `s3:DeleteObject` |
  | Google Cloud Storage | a custom role with `storage.objects.get` and `storage.objects.create`, and `iam.serviceAccounts.signBlob` on its own service account for signed URLs | the same plus `storage.objects.delete` |
  | Azure Blob Storage | a custom role with the blob `read`, `write` and `add/action` data actions, and `generateUserDelegationKey/action` for SAS | the same plus the blob `delete` data action |
  | Database | `rds-db:connect` for its database user (AWS); an Entra principal mapped to its PostgreSQL role (Azure); `roles/cloudsql.instanceUser` (Google) | the same |
  | Key root | the KMS key's encrypt and decrypt, and sign when the signing backend is `kms` ([0006](0006-authentication-and-tokens.md#signing-keys)) | the same |

  Google Cloud Storage needs `storage.objects.delete` to overwrite an
  object, and `serve` never overwrites one (0005's keys are written once),
  so create alone suffices. S3 answers `403` rather than `404` for a key
  that does not exist unless the caller holds `s3:ListBucket`, so without
  it the driver could not tell a missing object from a refused one. The
  grants that reach integrations' clouds are the same for both process
  modes, because `serve` creates integrations and hands runs their
  credentials and `scheduler` rotates client secrets and reconciles
  federated credentials; [Installation identities](#installation-identities)
  lists them.
- **Outputs.** It outputs the server URL and the worker registration
  endpoint.
- **Examples.** Each module has one example root per scenario under
  `deploy/terraform/examples/<cloud>/<scenario>`: `minimal`,
  `vcs-agent`, `public-worker-pool`. The example is the documentation the
  consumer copies.

The chart deploys `serve` and `scheduler` as separate Deployments by default,
because they scale on different signals:

| Value | Default |
|---|---|
| `serve.replicas`, `scheduler.replicas` | `2`, `2` |
| `serve.autoscaling` | CPU-based `HorizontalPodAutoscaler`, off |
| `scheduler.autoscaling` | on `infraweave_queue_jobs` with `state="pending"` ([0017](0017-observability-and-health.md)), through KEDA when installed, off |
| `publicWorkerPool.enabled` | `false`: the public worker pool, which the operator runs for every organization's accounts ([0008](0008-run-execution-and-worker-protocol.md#pools), [0021](0021-capability-scope-and-supersession.md)) |
| `podDisruptionBudget.maxUnavailable` | `1` per process mode |
| `terminationGracePeriodSeconds` | `serve` 45, `scheduler` 120; both exceed 0017's ready delay, request drain and flush caps combined |
| `migrations.mode` | `hook`: a `pre-install,pre-upgrade` Job runs `infraweave migrate up`, and the process modes run with `database.migrate: check`; `startup` leaves decision 0005's default, `database.migrate: auto` |

### Hosting on Google Cloud

A server or launcher on Google Cloud holds no AWS key and no Entra client
secret: it reaches AWS and Entra ID with its Google service account's ID
token, which the metadata server issues for an audience it names, so the
organization can enforce `iam.disableServiceAccountKeyCreation` and hold
no static cloud credential at all.

| Setting | Effect |
|---|---|
| `cloud.aws.identity: gcp`, `cloud.aws.role_arn` | The server assumes `role_arn` with `sts:AssumeRoleWithWebIdentity` and a token for `sts.amazonaws.com`, session `infraweave-server`, and assumes each AWS integration's role from that session. |
| `cloud.azure.identity: gcp` | The server signs in as the operator's Entra application, `cloud.azure.client_id`, with a client assertion: a token for `api://AzureADTokenExchange`. |
| `launcher.cloud.aws.identity: gcp`, `launcher.cloud.aws.role_arn` (`worker_controller.cloud.aws.*`, chart `cloud.aws.*`) | The launcher assumes `role_arn` the same way, session `infraweave-launcher`, and each `WORKER_CREDENTIALS` integration's role from it. |
| `cloud.gcp.project`, `cloud.gcp.identity: default` | The server creates each stack's Google Cloud integration's service account in `project`, the installation's integration project, and mints its access tokens as its host's own service account, whose token the metadata server issues for the `cloud-platform` scope. That account lives in the hosting project and holds `roles/iam.serviceAccountAdmin` and `roles/iam.serviceAccountTokenCreator` in the integration project only. A `project` on a host whose metadata server answers no token stops the server, naming `cloud.gcp.identity`. |

`default` keeps each SDK's own chain. Both settings are strict: `gcp`
needs `role_arn` for AWS, and `role_arn` without `gcp` is refused. A
`WORKER_IDENTITY` Azure integration needs no launcher setting: its
application trusts the pool's declared `GCP_SERVICE_ACCOUNT`.

Use one service account per process role, the server's and the
launchers', so each AWS role and federated credential admits exactly one.
Each trusts the account's numeric unique ID, never its email, because a
deleted account's email can be reused by a new account with a new ID.

The AWS role of each service account trusts Google's built-in provider,
with no OIDC provider in the account:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {"Federated": "accounts.google.com"},
    "Action": "sts:AssumeRoleWithWebIdentity",
    "Condition": {"StringEquals": {
      "accounts.google.com:sub": "<unique ID>",
      "accounts.google.com:aud": "<unique ID>",
      "accounts.google.com:oaud": "sts.amazonaws.com"
    }}
  }]
}
```

AWS documents `accounts.google.com:aud` as the token's `azp`, which a
service account's token sets to its unique ID, and `oaud` as its `aud`.
Which keys STS evaluates for a service account's token is to be confirmed
by the real-cloud proof (RV-29); until then the template conditions on
all three.
That role may only `sts:AssumeRole` (and `sts:TagSession`) the AWS
integrations' roles, which name it in their trust policy with the
integration's external ID. A role assumed from another role's session is
role chaining, which AWS caps at one hour, so an integration's
`durationSeconds` above 3600 fails on a Google-hosted server or launcher.

The operator's Entra application holds one federated identity credential
per server service account:

```json
{
  "name": "infraweave-server",
  "issuer": "https://accounts.google.com",
  "subject": "<unique ID>",
  "audiences": ["api://AzureADTokenExchange"]
}
```

On Cloud Run and Compute Engine the metadata server answers ID tokens of
the attached service account. On GKE, Workload Identity Federation for
GKE answers ID tokens only when the Kubernetes service account is bound
to an IAM service account (`iam.gke.io/gcp-service-account`), so
`deploy/terraform/modules/gcp` binds one and the workers chart sets
the annotation through `serviceAccount.annotations`; a
principal identifier alone gets access tokens but no ID token. Each
process reads the metadata server at `169.254.169.254:80`, which a
network policy must admit, and refreshes its AWS session hourly.
`deploy/terraform/modules/aws/cross-cloud-role` creates the AWS role and
`deploy/terraform/modules/azure/operator-application` the federated
credential ([Installation identities](#installation-identities)).

### Hosting across AWS and Azure

A server or launcher on Azure holds no AWS key, and one on AWS holds no
Entra client secret: each reaches the other cloud with its own host's
identity, through the same token seam as on Google Cloud.

| Setting | Effect |
|---|---|
| `cloud.aws.identity: azure`, `cloud.aws.role_arn`, `cloud.aws.audience` | The server assumes `role_arn` with `sts:AssumeRoleWithWebIdentity` and its managed identity's token for the Entra application `audience` names, session `infraweave-server`, and assumes each AWS integration's role from that session. |
| `launcher.cloud.aws.identity: azure`, `launcher.cloud.aws.role_arn`, `launcher.cloud.aws.audience` (`worker_controller.cloud.aws.*`, chart `cloud.aws.*`) | The launcher assumes `role_arn` the same way, session `infraweave-launcher`, and each `WORKER_CREDENTIALS` integration's role from it. |
| `cloud.azure.identity: aws` | The server signs in as the operator's Entra application with a client assertion that AWS's outbound identity federation issues: `sts:GetWebIdentityToken` for `api://AzureADTokenExchange`, RS256, five minutes, called with the host's role session at `cloud.aws.sts_endpoint` or the SDK's regional endpoint. |
| `cloud.azure.identity: platform` | The server signs in with an assertion its own federation key ring signs: `iss` the installation's federation issuer, `sub` `infraweave.server`, `aud` `api://AzureADTokenExchange`, five minutes. |
| `cloud.azure.identity: azure` | The Azure-hosted server signs in as the operator's Entra application with a client assertion: its managed identity's token, or AKS workload identity's, for `api://AzureADTokenExchange`, whose `iss` is the tenant's v2.0 issuer and whose `sub` is the identity's object ID. `AZURE_CLIENT_ID`, when set, names the managed identity, not the application. |
| `cloud.gcp.identity: aws`, `cloud.gcp.workload_identity_provider`, `cloud.gcp.service_account` | The server exchanges its role's web identity token, for the audience `https://iam.googleapis.com/` and the provider's name, at Google's Security Token Service through `workload_identity_provider`, and impersonates `service_account`, which holds `roles/iam.serviceAccountAdmin` and `roles/iam.serviceAccountTokenCreator` in `cloud.gcp.project`. |
| `cloud.gcp.identity: azure`, `cloud.gcp.workload_identity_provider`, `cloud.gcp.service_account`, `cloud.gcp.audience` | The same with its managed identity's token for the Entra application `audience` names, which the provider allows. |
| Pool identity `AWS_IAM_ROLE` | A `WORKER_IDENTITY` Azure integration's application trusts the pool's account issuer and role ARN, and the launcher exchanges `sts:GetWebIdentityToken`'s token for its role at Entra ID before each phase. |

`azure` needs both `role_arn` and `audience`, and `audience` without
`azure` is refused. `cloud.gcp.identity` `aws` and `azure` need
`workload_identity_provider` and `service_account`, which `default`
refuses; `cloud.gcp.audience` is required with `azure` and refused
otherwise; `cloud.gcp.iam_endpoint`, `iamcredentials_endpoint` and
`sts_endpoint` are https URLs, Google's when empty, and `cloud.gcp.ca_file`
adds a PEM bundle to the roots they are trusted with. No key file is read. A managed identity's token for an application is a
v2.0 token when the application's manifest sets
`requestedAccessTokenVersion: 2`: its `iss` is
`https://login.microsoftonline.com/<tenant>/v2.0`, its `aud` the
application's client ID, its `azp` the identity's own client ID and its
`sub` the identity's object ID. STS matches a token's `azp`, when it has
one, against the IAM OIDC provider's client IDs and the trust's `aud` key,
and its `aud` claim against `oaud`
([IAM's condition keys](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_iam-condition-keys.html)).
The provider pins that v2.0 issuer, never the v1
`https://sts.windows.net/<tenant>/` form (RV-31), and lists the identity's
client ID; one that lists the application alone answers
`InvalidIdentityToken`:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {"Federated": "arn:aws:iam::<account>:oidc-provider/login.microsoftonline.com/<tenant>/v2.0"},
    "Action": "sts:AssumeRoleWithWebIdentity",
    "Condition": {"StringEquals": {
      "login.microsoftonline.com/<tenant>/v2.0:sub": "<object ID>",
      "login.microsoftonline.com/<tenant>/v2.0:aud": "<identity client ID>",
      "login.microsoftonline.com/<tenant>/v2.0:oaud": "<application client ID>"
    }}
  }]
}
```

The role is chained to each integration's role as on Google Cloud, so
an integration's `durationSeconds` above 3600 fails on an Azure-hosted
server or launcher. On AKS the workers chart labels the controller's Pod
`azure.workload.identity/use` when `cloud.aws.identity` is `azure`, and
`controller.podLabels` adds the label for a launcher that signs in to
Entra ID or Google Cloud only, whose pool declares
`KUBERNETES_SERVICE_ACCOUNT` and whose service account needs no managed
identity; for AWS the service account carries the
`azure.workload.identity/client-id` annotation through
`serviceAccount.annotations`.

On AWS, `aws` needs the account to enable outbound identity federation
(`iam:EnableOutboundWebIdentityFederation`), which gives the account
its issuer, `https://<id>.tokens.sts.global.api.aws`, and the host's
role `sts:GetWebIdentityToken`, which only regional endpoints answer.
The token's `sub` is the role's ARN. The operator's application holds a
federated identity credential for it:

```json
{
  "name": "infraweave-server",
  "issuer": "https://<id>.tokens.sts.global.api.aws",
  "subject": "arn:aws:iam::<account>:role/<server role>",
  "audiences": ["api://AzureADTokenExchange"]
}
```

`platform` needs no AWS feature: the credential trusts the
installation's public federation issuer with the subject
`infraweave.server`. A run's subject is rendered from its template's
segments, which admit no `.`, and slugs and ULIDs carry none, so no run's
federation token can match that credential, and runs' credentials name
run subjects, never `infraweave.server`. It needs the federation issuer
reachable from Entra ID, which a run's federation already needs. Which
of `aws` and `platform` the AWS reference deployment uses is settled by
the real-cloud proof (RV-30); both ship, and `aws` is the default the
module documents.
`deploy/terraform/modules/aws/cross-cloud-role` and
`deploy/terraform/modules/azure/operator-application` create this
cross-cloud trust ([Installation identities](#installation-identities)).

### Installation identities

An installation holds cloud identities of two kinds. **Process
identities** are what its server process modes and its launchers run as;
the modules create or take them, and output what the other clouds need
to trust them. **Integration principals** are what the server creates at
run time for Azure and Google Cloud integrations; each cloud has exactly
one owner for them per installation, so the installation can always list
and delete what it created.

| Identity | Used by | Created by | May do |
|---|---|---|---|
| Server identity, one per process mode | `serve` and `scheduler` | `deploy/terraform/modules/<cloud>/server-identity`, or the operator when the submodule is given existing identities | the storage, database and key grants of [Reference deployments](#reference-deployments), and the integration grants below |
| Launcher identity, one per worker pool | `infraweave worker-controller` and `infraweave launcher` | the operator; the worker module takes it as `launcher_identity` and creates none | only what the integrations that trust it allow |
| Operator application, one per installation | the server's sign-in to Entra ID, on every host | `deploy/terraform/modules/azure/operator-application`, or the operator | Microsoft Graph's `Application.ReadWrite.OwnedBy`, nothing else |
| Installation service account | the server's Google identity when it is hosted off Google Cloud | `deploy/terraform/modules/gcp/integration-project` | `roles/iam.serviceAccountAdmin` and `roles/iam.serviceAccountTokenCreator` in the integration project |
| Integration application, one per Azure integration | the integration's runs | the server, signed in as the operator application, which owns it | what the customer's tenant consents to and grants |
| Integration service account `iw-<stack ULID>` | a server-minted Google Cloud integration's runs | the server, in the integration project | what the customer grants it |
| AWS integration role | an AWS integration's runs | the customer | what the customer grants it |

The installation creates no AWS principal: every AWS role is the
customer's, as in Spacelift.

**Server identity per host.** `server-identity` takes the names, the
process modes (`serve` and `scheduler` by default) and the compute that
assumes the identity, and creates one identity per process mode, unless
it is given existing ones; either way it grants the integration grants
and outputs, per process mode, the identity, the issuer and the subject
that the other clouds' trust names:

| Host | Identity | Existing identities taken as | Integration grants | Issuer and subject it outputs |
|---|---|---|---|---|
| aws | an IAM role that `pods.eks.amazonaws.com` assumes, or the service principal the caller names, under an optional `role_scope` (path, name prefix, permissions boundary) | `roles`, role ARNs | `sts:AssumeRole` and `sts:TagSession` on `integration_role_arns`, every role by default, because customers' roles live in their own accounts; `sts:GetWebIdentityToken` when `outbound_web_identity` is true | the account's outbound identity federation issuer and the role's ARN |
| azure | a user-assigned managed identity, with a federated credential for each Kubernetes service account in `kubernetes_subjects` | `identities`, resource IDs | none in Microsoft Graph: it signs in as the operator application with `cloud.azure.identity: azure` | `https://login.microsoftonline.com/<tenant>/v2.0` and the identity's object ID |
| gcp | a service account in the hosting project, bound to each Kubernetes service account in `kubernetes_service_accounts` | `service_accounts`, emails | the integration project's grants, given by `integration-project`; none in the hosting project | `https://accounts.google.com` and the account's unique ID |

**Trust in each target cloud.** A server or launcher hosted on one cloud
reaches the other two through one module per target cloud, which takes
the issuers and subjects the hosting cloud's modules output:

- **AWS.** `deploy/terraform/modules/aws/cross-cloud-role` creates one role
  per foreign identity with the trust templates of
  [Hosting on Google Cloud](#hosting-on-google-cloud) and
  [Hosting across AWS and Azure](#hosting-across-aws-and-azure), and the
  IAM OIDC provider of the Entra tenant's v2.0 issuer when an Azure
  identity is among them. Each role may only `sts:AssumeRole` and
  `sts:TagSession` the integration roles. It outputs the roles' ARNs, the
  `role_arn` of `cloud.aws` and of `launcher.cloud.aws`.
- **Entra ID.** `deploy/terraform/modules/azure/operator-application`
  creates the installation's operator application in the operator's
  tenant, single tenant, with `requestedAccessTokenVersion: 2`, and assigns
  its service principal Microsoft Graph's `Application.ReadWrite.OwnedBy`,
  which needs a privileged role administrator's consent; or it takes an
  existing application's IDs and creates only its federated credentials.
  It holds one federated identity credential per server identity, whatever
  the host: the AWS issuer and the role's ARN, Google's issuer and the
  account's unique ID, the tenant's v2.0 issuer and the managed identity's
  object ID, or the installation's federation issuer and
  `infraweave.server` for `platform`. It outputs the tenant and client IDs
  of `cloud.azure`.
- **Google Cloud.** `deploy/terraform/modules/gcp/integration-project`
  creates the integration project in a folder or organization the operator
  names, or takes an existing empty one, and grants the server's members
  Service Account Admin and Token Creator in it. For a server hosted off
  Google Cloud it creates, in an identity project the operator names, the
  installation service account, a workload identity pool with one provider
  per foreign server identity, each pinning the exact `sub`, and
  `roles/iam.workloadIdentityUser` on the account for each. It outputs
  `cloud.gcp.project`, `workload_identity_provider` and `service_account`.

**One operator application owns every integration application.** The
installation has one operator application, and on every host the server
signs in to Entra ID as it: `aws` or `platform` from AWS, `gcp` from Google
Cloud, `azure` from Azure. No server identity holds a Microsoft Graph
permission of its own. Moving an installation to another host changes the
operator application's federated credentials and nothing else, so every
integration application keeps its owner. Two installations never share an
operator application, so the applications it owns are exactly the
applications the installation created.

**The integration project holds only integration service accounts.**
`cloud.gcp.project` is required to be a project of its own, holding only
the `iw-` accounts the server creates. Service Account Admin authorizes
`iam.serviceAccounts.create` on the project, which no IAM condition on an
account's name narrows, and together with Token Creator it reaches every
account in the project. In a project of its own that reach is the
installation's own accounts. The server's own service accounts, the
installation service account and the workload identity pool live outside
it. The documentation of every module and of `cloud.gcp` states the
requirement.

**The launcher's identity.** A launcher runs as the identity its pool's
controller service account is bound to, which the operator creates, as
Spacelift leaves a private worker's identity to its customer. It may
assume the AWS roles of `WORKER_CREDENTIALS` integrations (directly on
AWS, through its `cross-cloud-role` from Azure or Google Cloud) and
present its own token to the applications of `WORKER_IDENTITY` Azure
integrations and to customers' workload identity providers. It holds no
Microsoft Graph permission, no Google IAM administration and no grant on
the installation's storage, database or keys. Run Pods receive no cloud
identity. The pool declares the identity in `identity`, and the worker
never reports it. `deploy/terraform/examples/<cloud>/worker-pool-launcher-identity`
creates one on each cloud around the worker module: an EKS Pod Identity
role, the controller's AKS service account, with a managed identity for
AWS, or a GKE service account, with its
`cross-cloud-role` where it reaches AWS from elsewhere, and passes it as
`launcher_identity`.

**Uninstall.** `infraweave uninstall --delete` removes an installation's
data through the server's API, with the calls that already delete one
thing at a time, organization by organization: it deletes the
organization's stacks, each of which deletes the stack's Google Cloud
service account in the same call; then its Azure, Google Cloud and AWS
integrations, the Azure one deleting its Entra application first and
staying, so the call can be retried, when Microsoft Graph refuses; it reads
each deletion back as a `404`, and deletes the organization last, reading
it back as a `404`. The organization's purge then finds no cloud principal
left. Last, it lists the Entra applications the operator application still
owns and the service accounts of `cloud.gcp.project` whose ID starts
`iw-`, which only a failed call leaves, and deletes them with the cloud
calls the API's deletions make. Without `--delete` it lists what it would
delete. One thing it cannot delete is named and makes it exit non-zero. It
runs while the server serves, before the process modes stop and the
modules are destroyed, which then removes the operator application, the
integration project and the process identities. It says that the
installation created no AWS principal, that Entra keeps a deleted
application restorable for 30 days, and that each customer tenant keeps
its service principal of an integration application until that tenant's
administrator removes it.

### Worker hosting subset

P14 pulls forward only `deploy/terraform/modules/workers/{aws,azure,gcp}`
and `deploy/helm/infraweave-workers`, with managed EKS Auto Mode, AKS and GKE
Standard hosting or explicitly named existing managed clusters. The strict
chart/config/CRD/secret-reference contract is [worker pool contracts](../../implementation/worker-pool-contracts.md#hosting-chart-and-evidence).
The [managed Kubernetes hosting contract](../../implementation/worker-hosting-contracts.md)
settles shared semantic inputs/outputs, explicit cloud IDs, secret transport,
managed-profile compatibility and cleanup ownership. Every cloud delivery ships
its `test/terraform/cloud/workers/{aws,azure,gcp}` acceptance root calling the
shared module in the same PR; modules alone do not complete cloud delivery.
Cluster infrastructure and worker deployment use separate state so finalizers,
protocol deregistration and ownership release finish before cluster teardown.
Existing clusters/networks/Secrets and shared CRDs retain external ownership.
Implementing owners verify and pin providers, tools and supported Kubernetes
versions, and record actual managed admission/resource envelopes before approval
for a live apply. A chart default, including the 12 GiB storage budget, is not a
managed-service admission guarantee or reserved node capacity.

One chart runs on every cloud; cloud is not a tier entitlement. Several distinct
stable pools/clusters may run concurrently, each with configured capacity;
this introduces no queue-driven cross-cloud autoscaler.

Terraform cloud provisioner, scoped controller management API key, pool protocol
key/certificate and worker-session/run credentials have separate authority.
Run pods receive no cloud identity. The launchers' cloud identity is the
operator's, which the worker modules take as `launcher_identity`
([Installation identities](#installation-identities)). Full
server/database/object-store/key-root modules above stay packaging work,
rather than becoming prerequisites of worker hosting. Keep published
runner CLIs and explicit version overrides; Terraform acceptance infrastructure
is not a replacement tool-image build.

Local Kubernetes infrastructure extends `test/terraform/local-docker-services`; real-cloud roots
are `test/terraform/cloud/workers/{aws,azure,gcp}`. Retain isolated owner/state,
exact version evidence and destroy plus real cloud absence checks, including
another owner's survival. k3s success cannot stand in for managed-cloud proof.

### Upgrades

- **Versions.** infraweave follows semantic versioning through
  release-please. Upgrading within a major may skip minors. Crossing a
  major requires the last minor of the previous major first. This record
  asks decision 0005's migration runner to refuse otherwise and name that
  version.
- **Mixed versions during a rollout.** Version N and N-1 of every server
  process mode run together against the schema of version N, under decision 0005's
  forward-only migration rules.
- **Order.** Infrastructure (a module upgrade), then `migrate up`, then the
  server process modes by rolling update, then the launchers. The chart and the
  modules encode this order, so an operator applies one release.
- **Launchers.** A launcher older than the server by one minor keeps
  working: decision 0008 versions the worker protocol, and the server
  accepts the previous minor's launchers. A launcher refreshes its binary
  from the server's downloads when it restarts.
- **Rollback.** Rolling back to the previous minor is supported, because
  its schema is a subset. Rolling back across a release that removed
  schema needs a database restore, and that release's notes say so.
- **Database majors.** PostgreSQL major upgrades are the operator's.
  infraweave tolerates the downtime: the queue is in the database, and
  inbound VCS webhooks retry from the VCS side or are redelivered by hand
  (decision 0012).
- **Moving from Spacelift.** This is a data import (decision 0001), not an
  upgrade path, and it is outside this record.

### Backup and recovery

| Element | What the operator protects |
|---|---|
| PostgreSQL | Point-in-time backups; the queue is covered by them |
| Object storage | Replication or versioning for the classes decision 0005 marks durable (state, registry artefacts, run logs, policy samples); the rest is transient |
| Key root | The KMS key's replication, or the local key file kept outside the cluster; losing it loses every sealed value (decision 0013) |
| Server process modes | Nothing: stateless, redeployed |

## Rationale

- **One server binary with process modes, not one binary per service.** The
  process modes share the domain, the store and the queue. Separate binaries would add
  images, release steps and version skew between processes that must agree
  on a schema. `infraweave all` makes the compose path and local
  development a single command. The client CLI is separate because users
  need none of the server's dependencies. Splitting `serve` from `scheduler` in Kubernetes
  keeps a webhook or delivery backlog from taking API capacity, as
  Spacelift's own split does.
- **Rejected: a cron process apart from the queue consumers.** Spacelift
  folded its scheduler into the drain, and the `scheduler` process mode does the
  same; decision 0011's claims make cron safe on any number of
  `scheduler` replicas.
- **Kubernetes on every cloud, not ECS.** Three Kubernetes modules (EKS, AKS
  and GKE) share one chart, so behaviour is defined once, and Docker Compose
  covers the single host. An ECS module would be a second compute model with
  its own task definitions, health checks and identity wiring, tested
  separately.
- **No separate FIPS image.** With FIPS 140-3 in every release build, one
  image serves every operator, and no deployment has to choose a variant.
- **Modules in this repository, not separate module repositories.**
  Spacelift's separate repositories carry their own majors, which then have
  to be matched to application versions. One tag for everything removes
  that matrix.
- **The server hosts launcher downloads.** Workers already reach the
  server, and air-gapped installs have nothing else to reach. A vendor
  download host would add egress and a second trust root.
- **Strict configuration end to end.** The repository's strict YAML rule
  would be undermined if the chart silently dropped unknown values.
- **One operator application on every host, not the server's own identity
  on Azure.** With the managed identity as owner on Azure and the operator
  application elsewhere, an installation's applications would have two
  possible owners, re-hosting would orphan them, and no single sign-in
  could list them. One owner per installation makes ownership the list
  of what the installation created, which is what uninstall deletes.
- **A dedicated Google project, not a condition on the grant.** An IAM
  condition on the account name cannot limit `iam.serviceAccounts.create`,
  which is authorized on the project, so only a project of its own bounds
  what the server's Service Account Admin and Token Creator reach.
- **Uninstall through the API's own deletions.** Each deletion the API
  serves already removes its cloud principal in the same call, so the
  command, like the cloud runs' teardown, runs those calls in sequence and
  adds no second way to delete a principal; the owner and the project then
  find what a failed call left.
- **No Spacelift precedent for cross-cloud server identities.**
  Self-hosted Spacelift integrates with AWS only
  ([26 section 2.3](../reference/26-scope-and-tiers.md#23-self-hosted)) and
  leaves a private worker's identity to its customer; infraweave's
  launcher identity follows the latter, and its server identities are its
  own design.
- **Departure from Spacelift:** no ECS or CloudFormation reference
  deployment.
- **Departure from Spacelift:** modules and chart share the application's
  version.
- **Departure from Spacelift:** launchers download from the installation
  itself and are verified with Sigstore, rather than with GPG keys from a
  public key server.
- **Departure from Spacelift:** no licence token. Spacelift's self-hosted
  limits (no public pool, no Azure or GCP integration;
  [26 section 2.3](../reference/26-scope-and-tiers.md#23-self-hosted)) are not inherited; the
  public worker pool is a chart option ([0021](0021-capability-scope-and-supersession.md)).
- **Departure from Spacelift:** no MQTT broker listener, following 0021's
  supersession test; decision 0008 owns the transport.
- **Departure from Spacelift:** no VCS gateway process or gRPC listener.
  VCS agents long-poll `serve` over HTTP (decision 0012).

## Constraints

- **PostgreSQL is the only database**, at the version floor decision 0005
  sets. The modules create no read replica, because no decision uses one.
- **The S3-compatible store must support** what decision 0005's contract
  needs: pre-signed URLs, multipart uploads and `x-amz-checksum-sha256`. It
  needs neither bucket versioning nor lifecycle expiry: decision 0005 writes
  every state version as its own immutable object and expires objects
  itself. Spacelift asks for both for its own install
  ([24 section 3.2](../reference/24-self-hosted-reference.md#32-object-storage-buckets)),
  which is a departure. An operator may still add a lifecycle rule as a
  backstop, set longer than the store's retention. The compose reference
  uses local disk, so a single host needs no object store at all.
- **Real-cloud applies** of the modules run only in a protected GitHub
  environment with the maintainer's approval, through OIDC to lab
  accounts. They are not part of the pull-request gate.
- **Kubernetes versions.** The chart supports the Kubernetes minors that
  the three managed services all support at release time.

## Verification

- `make build` cross-compiles every target in `PLATFORMS`.
- `TestUnitServerListeners` checks that each subcommand binds only its
  own listeners.
- `deploy/check.sh`, run in the quality gate:
  - `helm lint` and `helm template` with `values.schema.json` against
    every example values file, plus `kubeconform` on the output;
  - `tofu fmt -check`, `tofu validate` and `tflint` on every module and
    example;
  - `tofu test` with mocked providers for the module contract: inputs,
    outputs, workload identity, no static keys, and the bucket rules
    decision 0005 names;
  - `tofu test` for the identity submodules: `server-identity` creates one
    identity per process mode or takes the given ones, grants exactly the
    integration grants and outputs each issuer and subject;
    `cross-cloud-role` trusts exactly the subjects it is given;
    `operator-application` holds one federated credential per server
    identity and the Graph permission `Application.ReadWrite.OwnedBy` only;
    `integration-project` grants Service Account Admin and Token Creator in
    the integration project and nowhere else.
- `test/acceptance/features/deploy/uninstall.feature` (`@postgres`): against
  the Entra ID and Google Cloud fakes, `infraweave uninstall --delete`
  deletes each organization's stacks, integrations and the organization
  through the API, each read back as a `404`, and leaves none of the
  applications and accounts the installation created and every one of
  another installation's; a Microsoft Graph refusal keeps its integration
  and the command exits non-zero naming it.
- The cloud credential federation proof's 27 combinations pass live on each
  hosting environment ([0016](0016-testing-and-acceptance.md)), with the
  lab's hosting roots calling these submodules, and its teardown deletes
  through the API every stack and integration the run created, each read
  back as a `404`, before it deletes the run's organizations.
- `test/acceptance/features/deploy/compose.feature` (`@postgres`): the
  compose file starts, a launcher downloads and verifies its binary from
  the server, and a tracked run finishes on it.
- `test/acceptance/features/deploy/upgrade.feature` (`@postgres`
  `@objectstore`):
  - the previous release's binary and the candidate run together against
    one database after `migrate up`, and both serve reads and writes;
  - `migrate up` refuses to skip a major.
- `test/acceptance/features/deploy/helm.feature` (`@kubernetes`
  `@postgres` `@objectstore`): the chart installs into the k3s container
  of [0016](0016-testing-and-acceptance.md), every process mode reports `/readyz`,
  and one tracked run finishes on an `infraweave-workers` launcher.
- **Release.** The release workflow verifies every signature and
  attestation it produced with `cosign verify` before it publishes the
  release, and checks that each built binary reports FIPS 140-3 mode and a
  certified module version (decision 0013).

## References

- [24: process inventory](../reference/24-self-hosted-reference.md#21-process-inventory),
  [external dependencies](../reference/24-self-hosted-reference.md#3-external-dependencies),
  [networking](../reference/24-self-hosted-reference.md#4-networking-and-ports),
  [reference deployments](../reference/24-self-hosted-reference.md#6-the-four-reference-deployments-compared),
  [Helm chart values](../reference/24-self-hosted-reference.md#7-helm-chart-values),
  [upgrades](../reference/24-self-hosted-reference.md#9-upgrades-the-v2-to-v3-kit-and-what-changed),
  [disaster recovery](../reference/24-self-hosted-reference.md#11-disaster-recovery).
- [10: launcher distribution](../reference/10-workers-and-execution.md#45-launcher-distribution),
  [runner images](../reference/10-workers-and-execution.md#6-runner-images).
- [26: self-hosted](../reference/26-scope-and-tiers.md#23-self-hosted),
  [FedRAMP](../reference/26-scope-and-tiers.md#24-fedramp).
- Decisions 0001, 0004, 0005, 0006, 0008, 0010, 0011, 0012 and 0013.
- [Sigstore cosign](https://docs.sigstore.dev/cosign/),
  [SLSA provenance](https://slsa.dev/spec/v1.0/provenance),
  [Go FIPS 140-3 mode](https://go.dev/doc/security/fips140).
