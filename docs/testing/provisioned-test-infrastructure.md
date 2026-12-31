# Provisioned test infrastructure

What `infraweave-lab` stands up before tests run. Each capability profile
file names one value in `provisionedTestInfrastructure` and the Terraform
roots it applies in `terraformRoots`, or, for `managed-cloud-platform`,
its hosting environment's `environment.yaml` names them; each value is a package under
`internal/devtools/lab`, registered in `infraweave-lab`'s registry. This
page says, for each value, what it stands up, from which Terraform root,
and how it is removed. The pages of the capability profiles that run on
it say what they prove there.

| Value | Package | Registered | Capability profiles |
|---|---|---|---|
| `local-testcontainers` | `internal/devtools/lab/localtestcontainers` | yes | [`product-feature-acceptance`](product-feature-acceptance.md), [`go-acceptance-packages`](go-acceptance-packages.md), [`scim-protocol-compliance`](scim-protocol-compliance.md) |
| `local-docker-services` | `internal/devtools/lab/localdockerservices` | yes | [`policy-workflows`](policy-workflows.md), [`deployed-server-journeys`](deployed-server-journeys.md) on `local-machine` |
| `local-k3s-cluster` | `internal/devtools/lab/localk3scluster` | yes | [`kubernetes-worker-execution`](kubernetes-worker-execution.md) |
| `hosted-vcs-providers` | `internal/devtools/lab/hostedvcsproviders` | yes | [`vcs-provider-integration`](vcs-provider-integration.md) on `local-machine` |
| `hosted-chat-services` | `internal/devtools/lab/hostedchatservices` | yes | [`chat-service-integration`](chat-service-integration.md) |
| `managed-cloud-platform` | `internal/devtools/lab/managedcloudplatform` | no | [`cross-cloud-workers`](cross-cloud-workers.md), [`cloud-credential-federation`](cloud-credential-federation.md), and `deployed-server-journeys` and `vcs-provider-integration` on `aws`, `azure` and `gcp` |
| `bootstrapped-cloud-resources` | `internal/devtools/lab/cloudresources` | yes | [`object-storage-drivers`](object-storage-drivers.md), [`key-encryption-keys`](key-encryption-keys.md) |

## local-testcontainers

**Stands up.** Nothing ahead of the tests: the acceptance harness, or a
package's own tests, start each dependency a gherkin feature scenario's
tags or a test name on the runner's Docker through testcontainers, from
the digests in `test/deps/images.go`. The capability profiles on it run
`TestAccFeatures` or, for `go-acceptance-packages`, the `TestAcc` go
test functions beside the code.

**Terraform root.** None.

**Removed by.** Each test binary removes its own containers; a runner's
containers end with the runner. The infrastructure provisions, hands over
and removes nothing.

## local-docker-services

**Stands up.** PostgreSQL, RustFS and TLS Gitea on an owned Docker
network, each published to a random `127.0.0.1` port and labelled with
the run's owner, and, for `deployed-server-journeys`, Dex and the server
container beside them. Its capability profiles run `TestE2EFeatures`
against the deployment manifest it writes.

**Terraform root.** `test/terraform/local-docker-services`, with the
`kreuzwerker/docker` provider, at the Terraform release
`test/deps/tools.go` pins.

**Removed by.** Every exit path destroys the root, then reads back an
empty state and no container, volume or network with the run's
`io.infraweave.lab.*` owner labels; `infraweave-lab down` resumes a
cleanup and verifies absence again. Private keys and the saved plan are
deleted only after absence is verified.

## local-k3s-cluster

**Stands up.** `local-docker-services` with a privileged k3s cluster at
the `ImageK3s` digest beside its services, on the same owned network,
publishing its API to a random loopback port, with its image-pulling
add-ons off. Up waits for the cluster: its container's owner labels, then
the kubeconfig it exports reaching a ready API with one Ready node and the
namespace annotated with the owner.

**Terraform root.** `test/terraform/local-docker-services`, with the
cluster enabled.

**Removed by.** As `local-docker-services`; the kubeconfig is deleted
only after absence is verified. `infraweave-lab controls kubernetes`
proves the ownership and readiness failure controls on two owners.

## hosted-vcs-providers

**Stands up.** For the one version control provider
`--version-control-provider` names: two private repositories named
`infraweave-lab-<Unix time>-<run>` and `…-other` on the provider, seeded
with one fixed history by `infraweave-lab seed-repository`; for `gitlab` a GitLab CE container
(`ImageGitLabCE`) and for `bitbucket-data-center` a Bitbucket Data
Center container (`ImageBitbucketDC`), each the run's own; the webhook
path, a `cloudflared` quick tunnel for GitHub, Bitbucket Cloud and Azure
DevOps, proved reachable before any hook points at it (its hostname
resolves through public DNS-over-HTTPS resolvers and a probe through it
reaches the run's listener, within 10 minutes); and a fresh `local-docker-services` deployment for each feature.

**Terraform roots.** `test/terraform/hosted-vcs-providers/<provider>`
(`azure-devops`, `bitbucket-cloud`, `bitbucket-data-center`, `github`,
`gitlab`), and `test/terraform/local-docker-services` for each feature's
deployment.

**Removed by.** Every exit path removes each feature's deployment,
restores the GitHub App's hook or detaches the repository hooks a failed
gherkin feature scenario left, destroys the provider's root, stops the
tunnel and the containers, and reads back that no owned repository or
hook remains. Before applying, a sweep deletes any `infraweave-lab-`
repository older than a day. The cleanup reads the run from its journals,
so `infraweave-lab down` in another process resumes where a run stopped.
[`vcs-provider-integration`](vcs-provider-integration.md#cleanup-and-readback)
has the details per provider.

## hosted-chat-services

**Stands up.** For the one chat service `--chat-service` names: a relay on
the runner's loopback address, inside the process of `infraweave-lab run`,
and one `local-docker-services` deployment. The relay alone holds the
service's credentials. For `teams` also a quick tunnel, which the bot's
messaging endpoint leads to while the run lasts, and a channel for the run.
The apps, the Slack channel and the team are a maintainer's, made once; the
run removes what an earlier one left there before it starts.

**Terraform roots.** `test/terraform/local-docker-services`.

**Removed by.** Every exit path stops the relay and the tunnel, deletes the
app's messages from the Slack channel, or the runs' channels, the app and the
bot's endpoint in Teams, and removes the Docker services.
`infraweave-lab down` finishes in another process what an interrupted run
left. [`chat-service-integration`](chat-service-integration.md#cleanup-and-readback)
has the details.

## managed-cloud-platform

**Stands up.** The hosting environment's cloud deployment in its
dedicated account, then, in each of the three clouds' dedicated accounts
and in parallel, the worker pool's cluster, a TLS check and its
deployment, with a Dex beside the hosting deployment as its identity
provider. `infraweave-lab` registers it, from
`internal/devtools/lab/managedcloudplatform`, with the `aws`, `azure` and
`gcp` providers; `up` provisions it from `--cloud-inputs`,
`--worker-artifacts`, `--server-image` and `--run-state`, and refuses a
run without any of them, naming it.

**Terraform roots.** In the order a run applies them, each under its
role in `environment.yaml`: `test/terraform/local-docker-services`
(`runner-services`, the PostgreSQL, object store and Gitea the manifest's
services section names), `test/terraform/cloud/<cloud>` for
the hosting environment's deployment (`hosting-deployment`:
`test/terraform/cloud/aws`, `test/terraform/cloud/azure` or
`test/terraform/cloud/gcp`), `test/terraform/hosted-vcs-providers/github-run-sources`
(`run-sources`, the run's private source repository), then for each
worker pool cloud
`test/terraform/cloud/workers/<cloud>/cluster` (`worker-cluster`) before
`test/terraform/cloud/workers/<cloud>/deployment`
(`worker-pool-deployment`). After them, the roots a capability profile
applies itself: each run-deploys-into cloud's `credential-federation`
root, and `test/terraform/hosted-vcs-providers/<provider>`
(`version-control-provider`, its provider in `versionControlProvider`)
for `github`, `gitlab`, `bitbucket-cloud` and `azure-devops`, which
[`vcs-provider-integration`](vcs-provider-integration.md#on-a-cloud-hosting-environment)
applies and destroys once for each provider, before the teardown of the
workers and the hosting deployment.

**Proved on a pull request that touches it.** The Quality gate's
`cloud-controls` job runs
[`infraweave-lab controls managed-cloud-platform`](infraweave-lab.md#infraweave-lab-controls-managed-cloud-platform)
for `aws`, `azure` and `gcp` on the fake provider: real Terraform applies
the fixture roots and the runner services root, and no cloud or
secret is reached. The plan selects it for a change under
`test/lab/hosting-environments/aws`, `azure` or `gcp`, the fake
provider's fixture roots or `test/terraform/local-docker-services`, and
for a changed source of a package below
`internal/devtools/lab/managedcloudplatform`, of `internal/devtools/lab`
or of a package they link; any other Go change leaves it skipped.

**Files.** The hosting environment's `environment.yaml` describes the
one deployment; each capability profile file beside it says only what to
test, and the catalogue gives it the environment's roots, worker pool
clouds and bounds
([format](infraweave-lab.md#hosting-environment-files)):

```yaml
# test/lab/hosting-environments/aws/environment.yaml
managedCloudPlatform:
  roots:
    - role: runner-services
      path: test/terraform/local-docker-services
    - role: hosting-deployment
      path: test/terraform/cloud/aws
    - role: worker-cluster
      workerPoolCloud: aws
      path: test/terraform/cloud/workers/aws/cluster
    - role: worker-pool-deployment
      workerPoolCloud: aws
      path: test/terraform/cloud/workers/aws/deployment
    # ... worker-cluster and worker-pool-deployment of azure, then of gcp
  workerPoolClouds: [aws, azure, gcp]
  bounds:
    parallelism: 3
    ttlMinutes: 300
    vcpus: 16
    poolCapacity: 4
    provisionSeconds: 3600
    readinessSeconds: 1200
    cleanupSeconds: 3000
  capabilityProfiles:
    - cross-cloud-workers
  prerequisites:
    - name: github-app
```

```yaml
# test/lab/hosting-environments/aws/cross-cloud-workers.yaml
runTriggerCadence: weekly-if-changed
target: process
provisionedTestInfrastructure: managed-cloud-platform
gherkinPlacement: cross-cloud-workers
gherkinFeaturePath: features/workers/cross_cloud_workers.feature
```

**Removed by.** Every exit path, per cloud and in parallel, copies out
coverage, then destroys `deployment/`, then `cluster/`, then reads back
by owner tag or label that nothing owned remains; the hosting
environment's deployment goes last. A cancelled, failed or lost run's
cleanup resumes on a fresh runner from its state and journal under
`runs/`, and both are deleted once readback finds nothing left. Every
taggable resource carries `io.infraweave.lab.owner` and
`io.infraweave.lab.expires-at`.

- **One-time roots.** `landing-zone/<cloud>`, `dns/<cloud>` and
  `workers-identity/<cloud>`, with remote state, applied through
  [bootstrap](bootstrap.md). The runs depend on them, and no run creates
  or deletes one. The parent domain delegates
  `infraweave-lab.weaveplatform.run` to `dns/aws`, whose zone validates
  the deployment's certificate.
- **Run state.** `--run-state` names the run-state store, and a
  managed-cloud-platform run fails without one; no bucket is built into
  the tool. `s3://<bucket>` is the state bucket (bootstrap.yaml's
  `state.bucket`, `infraweave-lab-tfstate` by default; see
  [bootstrap](bootstrap.md)), reached with the run's credentials through
  `--run-state-role`, the run-state role `workers-identity/aws` creates,
  which reads, writes and deletes only `runs/*`. `file:///<directory>`
  is a directory store with the same layout, for the fake provider's run.
  The run roots under `test/terraform/cloud` declare `backend "s3" {}`,
  which the S3 store configures at `init`; the fake provider's fixture roots declare
  `backend "local"`, for a directory store. A stage whose root declares
  any other backend than its store's, or none, fails at `init`, before it
  plans. Below `runs/<owner>/` the store keeps:

  | Key | What | Written |
  | --- | --- | --- |
  | `journal.json` | the run's journal, `deployment.json` | when the run creates it, before any apply, and at every later write |
  | `<stage>/variables.tfvars.json` | the stage's variables | after the variables file is written, before `init` |
  | `<stage>/terraform.tfstate` | the stage's state | by Terraform's S3 backend, locked by `terraform.tfstate.tflock` beside it; on the local backend of a directory store, copied after every apply, passed or failed |
  | `<stage>/no-state` | an apply on the local backend that left no state file | after that apply |
  | `preflight` | the probe that proves the store is writable | written, read back and deleted at once |

  `<stage>` is the stage's place in the run directory: `hosting`,
  `runner-services`, `<cloud>/cluster` and `<cloud>/pool-deployment`. A
  copy that fails fails its stage, and the run stops while its own
  directory still holds what cleanup needs. Each stage's
  `backend.s3.tfbackend` beside its state names the bucket, key, region,
  encryption, the lockfile and the role. A fresh process with only the
  owner and the store rebuilds a run directory to destroy from: it refuses
  a directory that holds anything and a started stage whose variables, or
  local state without `no-state`, the store lacks, and its journal says
  `"resumed": true`, which the stored copy never carries. Everything
  below `runs/<owner>/` is deleted once cleanup's readback finds nothing
  left. The bucket encrypts with SSE-S3; on `runs/`, noncurrent versions
  expire after 14 days and incomplete uploads are aborted after a day.
- **Terraform.** Never runs in Go's FIPS-only mode, whatever the Go test
  processes use: each stage drops `GOFIPS140` and the `fips140` element of
  `GODEBUG`, keeping its other settings, because the S3 backend computes
  MD5 checksums and the provider installer verifies OpenPGP signatures
  with SHA-1.
- **Credentials.** GitHub's OIDC token, federated to the
  `workers-identity/<cloud>` identity, in the GitHub environment
  `managed-cloud-platform`, which admits `main` and `cloud-run/*`. No key
  is stored.
- **Inputs.** The `WORKERS_<CLOUD>_*` secrets, which name the account and
  hold no credential; [Inputs](#inputs) gives the inputs file's keys.
- **Published artifacts.** The worker artifacts and the server image of
  the commit, from `worker-artifacts.yml` and `server-image.yml`. The
  first that exists is used:
  - the run's own publication of the commit;
  - a run of the commit on the run's branch or on `main`;
  - the newest successful run there, if none of its image's inputs changed
    since that run's commit.

  When none exists, `cloud-hosting-environments.yml` publishes the commit
  itself, calling the same two workflows, before any platform job starts.
  If the platform job still finds nothing to install, it fails before it
  provisions
  ([`publications choose`](infraweave-lab.md#infraweave-lab-publications-choose)).
  A coverage run on `main` also deploys the `-cover` images that the same
  calls publish.
- **Dex.** Each cloud hosting root runs a Dex beside the server, which the
  deployment trusts for onboarding. A run on the runner starts Dex from
  `test/terraform/local-docker-services`. Both run the image `test/deps`
  pins.

### Inputs

Each cloud's inputs file is the secret `WORKERS_<CLOUD>_INPUTS`, which a
run writes to a file only its owner may read and names with
`--cloud-inputs <cloud>=<path>`. A run hosted on one cloud reads all
three: it attaches a worker cluster on each. The file is a JSON object of
at most 64 KiB, holds no private key, and names accounts but no
credential. Its keys:

| Key | Holds | The tool refuses or sets |
|---|---|---|
| `cloud` | the cloud's identifiers, by the provider's key names (aws: `account_id`, `region`, optionally `lab_zone_id`; azure: `tenant_id`, `subscription_id`, `location`, `resource_group_name`, optionally `lab_dns_zone_name` with `lab_dns_zone_resource_group`, and optionally `operator_principal_id`; gcp: `project_id`, `project_number`, `location`, optionally `lab_dns_managed_zone`, and optionally `federation_project_id` with `federation_project_number`, a project other than `project_id`, and optionally `integration_project_id`, a project other than both) | an unknown, missing or malformed identifier, by key |
| `cluster` | the worker cluster root's variables | sets `ownership`, `cloud` and `cluster_stage` |
| `deployment` | the worker pool deployment root's variables, with at least one pool of `capacity` 1 or more and mode `Managed`, `Existing` or `Public` | sets `ownership`, `cloud`, `cluster_stage`, `server`, `module_revision`, `artifacts` and, on a coverage run, `coverage`, and a `Managed` pool's `account` and `space`, which onboarding supplies |
| `setup` | optional: `pool_credentials`, the absolute path of a private file of at most 16 KiB for each `Existing` and `Public` pool, whose Secret the run creates in `deployment.namespace` | anything else; the controller's key comes from onboarding |
| `hosting` | required on the hosting environment's own cloud: the hosting deployment root's variables, and the zone the domain lives in (`zone_name` on aws and gcp, `dns_zone.name` on azure); optional on every other cloud, where it is checked by the same rules and left unused, so one file per cloud serves every hosting environment | sets `ownership`, `operator_keys`, `image`, `domain_name` and, on a coverage run, `coverage` |

A `Managed` pool names no `pool_id`, and its WorkerPool is named after its
`resource_name` unless `settings.workerPoolName` gives another; an `Existing` or
`Public` pool names a `pool_id`. The worker module refuses the other
combinations at plan time.

`cluster.cluster` and `deployment.cluster` describe one cluster. In
`create` mode neither names it: the tool names it `<name prefix><short
ID>`, the short ID being the first 10 hexadecimal digits of the SHA-256
of the run's owner. In `existing` mode both name the adopted cluster and
its `existing_id`. The hosting deployment's domain is `<short ID>.<zone>`.
Errors name the key and the rule, never a value.

Redacted examples, as each cloud's file looks with its `hosting` key, which
serves the runs this cloud hosts and is left unused by the others. The
`cross-cloud-workers` gherkin feature scenarios attach two `aws` pools and
one on each other cloud, each of capacity 1:

```json
{
  "cloud": {"account_id": "<account>", "region": "eu-west-1"},
  "cluster": {
    "cluster": {"mode": "create", "kubernetes_version": "1.33"},
    "network": {"mode": "create", "create": {"vpc_cidr": "10.40.0.0/16", "availability_zones": ["eu-west-1a", "eu-west-1b"]},
                "api_access": {"private": false, "authorized_cidrs": ["0.0.0.0/0"]}},
    "stage_scope": {"name_prefix": "iw-workers-", "iam_path": "/infraweave-workers/", "permissions_boundary": "<arn>"}
  },
  "deployment": {
    "cluster": {"mode": "create", "kubernetes_version": "1.33"},
    "namespace": {"name": "infraweave-workers", "setup_owned": true},
    "pools": [{"resource_name": "stable", "mode": "Managed", "capacity": 1, "credentials_ref": "stable-credentials"},
              {"resource_name": "second", "mode": "Managed", "capacity": 1, "credentials_ref": "second-credentials"}]
  },
  "hosting": {"region": "eu-west-1", "route53_zone_id": "<zone ID>", "zone_name": "infraweave-lab.weaveplatform.run",
              "landing_zone_role_arn": "<arn>"}
}
```

```json
{
  "cloud": {"tenant_id": "<tenant>", "subscription_id": "<subscription>", "location": "westeurope", "resource_group_name": "<group>"},
  "cluster": {"cluster": {"mode": "create", "kubernetes_version": "1.33"}, "network": {"mode": "create"}},
  "deployment": {
    "cluster": {"mode": "create", "kubernetes_version": "1.33"},
    "pools": [{"resource_name": "stable", "mode": "Managed", "capacity": 1, "credentials_ref": "stable-credentials"}]
  },
  "hosting": {"subscription_id": "<subscription>", "location": "westeurope", "resource_group_name": "<group>",
              "dns_zone": {"name": "<zone name>", "resource_group_name": "<group>"}}
}
```

```json
{
  "cloud": {"project_id": "<project>", "project_number": "<number>", "location": "europe-west1"},
  "cluster": {"cluster": {"mode": "create", "kubernetes_version": "1.33"}, "network": {"mode": "create"}},
  "deployment": {
    "cluster": {"mode": "create", "kubernetes_version": "1.33"},
    "pools": [{"resource_name": "stable", "mode": "Managed", "capacity": 1, "credentials_ref": "stable-credentials"}]
  },
  "hosting": {"project_id": "<project>", "region": "europe-west1", "dns_managed_zone": "<zone>", "zone_name": "<zone name>"}
}
```

A run also pins its release afresh: `--worker-artifacts`, the
`worker-artifacts.json` that `worker-artifacts.yml` published (schema 1, a
40-hex `revision`, the controller, bootstrap and runner images pinned by
`@sha256`, and an `oci://` chart with its version, digest and SHA-256),
whose `revision`, images and chart the pool deployments take as
`artifacts`; `--server-image`, the server image pinned by `@sha256`; and
the checkout's `HEAD`, the pool deployments' `module_revision`. Every
problem with them is reported together.

### Identity provider

The cloud deployment fetches its issuer's discovery document itself, and
the acceptance runner signs in at the same issuer, so Dex answers at a
public HTTPS address. The hosting root runs it in the hosting cloud, at an
address the root knows before Dex starts:

| Hosting cloud | Dex | Issuer |
|---|---|---|
| `aws` | an ECS service of one task, behind the platform's load balancer and certificate | `https://<domain>:8443/dex` |
| `azure` | a Container App in the platform's environment | `https://dex.<the environment's default domain>/dex` |
| `gcp` | a Cloud Run service | `https://<service>-<project number>.<region>.run.app/dex` |

None needs a DNS record or certificate beyond the platform's. Dex keeps
its state in memory, so each runs one instance.

`internal/devtools/lab/managedcloudplatform` composes one configuration for
every cloud: the client `infraweave-lab` with the deployment's callback as
its redirect URI, and the run's test user. Each root adds the issuer, the
one value that differs, and names it in its `platform` output. The
configuration holds the client secret and the user's bcrypt hash, so it
reaches Terraform as the sensitive variable `identity_provider`, in the
environment of the hosting stage's commands alone and never in the
variables file. It stays in the stage's state and in Dex's own service for
the life of the run, and both credentials are generated for that run and
open only its Dex. A root applied without `identity_provider` runs no Dex,
which is also how a cleanup in a fresh process, without the run's secrets,
destroys one.

`TestAccDexServesTheConfigurationARunGivesTheHostingRoot` starts the pinned
Dex on that configuration and signs the test user in.

### Bring-up

The hosting deployment comes up, is onboarded and gets its run's source
repository in eight steps:

1. **Secrets.** The run generates its credentials into `<run>/secrets.json`,
   readable by its owner alone and written once: an operator key (a ULID
   and a secret), the break-glass password and its PBKDF2 hash, and Dex's
   client secret, its test user's password and that password's bcrypt
   hash. Each secret is 32 random bytes in base64url, and
   both hashes are computed in process. Every secret is added to the
   run's redactor; a failed hash names its scheme, never the password.
2. **Runner services.** The runner's PostgreSQL, object store and Gitea
   start from the services root, in `<run>/services`. The run's journal
   records the `runner-services` stage: `applied` once its
   `readiness.json` passed, `applying` while what it applied may remain.
3. **Variables.** The hosting root takes the inputs' `hosting` object, the
   run's `ownership`, the pinned server `image`, `domain_name`, the owner's
   short ID in the test DNS zone, and `operator_keys`, the operator key's
   ID and the hex SHA-256 of its secret. No secret, password or hash of a
   password reaches the variables file; Dex's configuration, with the
   redirect URI `https://<domain>/auth/oidc/callback`, goes to the stage's
   environment, as [Identity provider](#identity-provider) describes.
4. **Apply.** The `hosting-deployment` stage applies, and its `platform`
   output must be schema 1 of kind `platform`, name the run's owner and
   hosting environment, and give `public_url` as exactly
   `https://<domain>`, with no path, query or credentials, and `issuer` as
   an HTTPS URL at another origin. The journal records the output as the
   hosting environment's `platform`, and Dex's issuer.
5. **Inventory.** The root's `inventory` output, held to the run's owner,
   is journalled as `platformInventory`.
6. **Readiness.** The deployment's and Dex's discovery documents must both
   answer through TLS the system's roots verify, within the hosting
   environment's `readinessSeconds`, 1200 on each cloud. A name not
   resolving yet is asked again until that deadline. The catalogue refuses
   a `readinessSeconds` below 930: a resolver may cache the new name as
   absent for 900 seconds on Route 53 and 300 on the Azure and Google
   zones.
7. **Onboarding.** Onboarding signs in through Dex's issuer and
   writes each tenant's key into `<run>/onboarding`; the journal records
   the onboarding record each time it grows, so a failed onboarding is
   still offboarded. Dex stays up until the hosting deployment is destroyed, for
   offboarding's sign-in. Right after creating each organization, onboarding puts it on
   the `Enterprise` tier and turns billing on, since a limit is enforced
   only there. Enterprise is the one seeded tier holding
   `multiple-vcs-integrations`, which each gherkin feature scenario needs
   to create its own non-default VCS integration in its own space.
   Onboarding grants the run's organization a `private-workers` limit
   of the capacity of every pool the run attaches together, as the cloud
   inputs give it (4 for two `aws` pools and one each on `azure` and
   `gcp`, every pool one slot): the limit caps the organization's
   private workers on every cloud at once, so each attached slot
   registers and one worker more is refused. Enterprise sets no limit of
   its own, so the second organization's private workers are unlimited.
   A third organization, `<owner>-business`, goes on the `Business` tier
   with no grant, whose own limit of three a gherkin feature scenario
   reaches; its space-admin key file is `businessAdmin`.
   The record, and `evidence/onboarding.json` under `entitlements`,
   carry `{"limit":"private-workers","granted":<n>,"tier":"Enterprise","billing":true}`
   for the run's organization, `{"tier":"Enterprise","billing":true}` for
   the second and `{"tier":"Business","billing":true}` for the third;
   offboarding revokes the grant before it deletes the organization. The
   manifest's `platform.privateWorkers` is the grant, at least the
   `capacity` its `workers` entries hold together, and each entry names
   its cluster's `kubeconfig`.

8. **Run sources.** Once the deployment is ready, the `run-sources` stage
   applies `test/terraform/hosted-vcs-providers/github-run-sources`: one
   private repository in the test organization,
   `infraweave-lab-<owner>-sources`, with its state under
   `runs/<owner>/run-sources/`. The stage alone gets the organization's
   login and admin token, `LAB_GITHUB_ORGANIZATION` and
   `LAB_GITHUB_ADMIN_TOKEN`, as `TF_VAR_organization` and `TF_VAR_token`
   in its environment, never in its variables file. Its `sources` output,
   held to that name, is journalled with its inventory under the hosting
   environment and becomes the manifest's `sources` section. The run
   then waits up to two minutes for the repository to read present, since
   GitHub can answer 404 for a new one. Each
   capability profile's go test reads the repository from the manifest's
   `sources` section, the App from `LAB_GITHUB_APP_ID` and
   `LAB_GITHUB_APP_PRIVATE_KEY`, and pushes as `x-access-token` with
   `LAB_GITHUB_ADMIN_TOKEN`, none of which a version control provider's
   phase replaces: its `INFRAWEAVE_TEST_VCS_*`, `SEED_USER` and
   `SEED_TOKEN` name the provider's own repositories and credential.
   The deployment's server fetches each run's commit through the App
   with an installation token narrowed to the repository, which no run
   receives, and never sees the admin token.

### Failed attempts

A stage's apply or destroy runs up to three times, 30 and then 60 seconds
apart, all within the stage's one bound, when every error Terraform
printed is one a later attempt can pass. Each retried attempt prints a
progress line with its reason.

| Failure | Action |
| --- | --- |
| a rate limit (429, or a 403 that names one) | wait as long as the service asks; fail when that is longer than the time left |
| a server error, a dropped or timed out connection | retry |
| a 404 for a resource the same apply was creating, on a request other than its create | retry |
| a new role, principal or application the cloud has yet to replicate | retry |
| a Cloud Run service whose startup probes timed out, which Google also reports when every instance passed its probe | retry; Terraform replaces the service |
| any other 400, 401, 403, 404 or 422 | fail at once |

A stage whose state could not be saved is not attempted again. A version
control provider's stage follows the same rules through its own loop.
Onboarding sends a request the rate limit refused again, and after a 502,
503 or 504 a read or a write with an idempotency key, three times in all.

### Worker pools

Once the deployment is onboarded, each worker pool cloud attaches its
pools to it, at most `parallelism` clouds at once. A cloud that fails
stops alone; the others run to their end, so each cloud that may own
resources reaches a state its teardown reads. Each cloud runs this chain:

1. **Cluster.** The `worker-cluster` stage applies the inputs' `cluster`
   object with the run's `ownership`, `cloud` (the provider's Terraform
   name and its required identifiers: the optional ones belong to the
   hosting and federation roots, and Terraform drops what a worker root
   does not declare) and, in create mode, `cluster.name`: `iw-workers-`
   and the owner's short ID. Its `cluster` output is refused unless it has
   exactly the keys `schema`, `kind`, `owner`, `hosting_environment`,
   `provider`, `id`, `name`, `endpoint`, `ca_certificate`, `owned` and
   `inventory`; is schema 1 of kind `worker-cluster`; names the run's owner,
   hosting environment and provider; gives the ID the provider derives
   from the name; has an `https` origin as its endpoint and a PEM
   certificate as its CA; and is `owned` exactly in create mode. Its
   inventory is held to the run's owner. The journal records the
   cluster's ID, name, endpoint and ownership, never its CA, and the
   inventory.
2. **Reach.** A TLS handshake with the endpoint must verify the server
   against the output's CA and nothing else within 60 seconds. A
   certificate the CA does not verify fails at once; an API that does not
   answer is asked again until the bound. Either is an untrusted cluster
   API, and the cloud stops before anything touches the cluster.
3. **Kubeconfig.** `<run>/<cloud>/kubeconfig.json`, readable by its owner
   alone, trusts only the output's CA and takes its token from the
   provider's credential plugin on each connection.
4. **Setup**, when the inputs have a `setup` key. The journal records the
   namespace, whether setup owns it, the name of every Secret and the
   status `creating` before the first object is applied, and `created`
   after the last, so a teardown removes a half-made setup. kubectl
   server-side applies, as `infraweave-lab`, the namespace of
   `deployment.namespace`, labelled with the ownership labels, unless
   `setup_owned` is false, when the namespace must already be readable;
   the Secret `deployment.management_credentials_ref` names, holding the
   onboarded worker-pool controller key; and each pool's
   `credentials_ref` Secret, holding a `Managed` pool's P-256 private key,
   generated in process as PKCS#8 PEM, or an `Existing` or `Public` pool's
   `token` and `privateKey` from its private file. Every Secret reaches
   kubectl on standard input alone; no key reaches a command line, the
   journal or a file, and `openssl` is not needed.
4a. **Pool node**, on gcp. GKE creates the autoscaled node pool without a
   node and its autoscaler adds the first after the cluster stage
   returns, while the pool deployment's plan refuses a pool with no node.
   kubectl lists the nodes labelled `cloud.google.com/gke-nodepool` with
   `deployment.cluster.node_pool` every 5 seconds until one is Ready,
   within 10 minutes, or the cloud fails with
   `gcp has no Ready node labelled … within 10m00s: <what it last saw>`.
5. **Pool deployment.** The `worker-pool-deployment` stage applies the
   inputs' `deployment` object with `ownership`, `cloud`, the cluster
   output verbatim as `cluster_stage`, `server` (the deployment's public
   URL, trusted through the system roots), the release's
   `module_revision` and `artifacts`, on a coverage run `coverage = true`,
   and each `Managed` pool's onboarded `account` and run `space`. Its
   `hosting` output is refused unless it
   has exactly the keys `schema`, `kind`, `owner`, `hosting_environment`,
   `expires_at`, `cloud`, `cluster`, `namespace`, `installation`,
   `artifacts`, `pools`, `resources` and `inventory`, and each section
   exactly its own; is schema 1 of kind `worker-hosting`; carries the
   run's owner, hosting environment and expiry and the cloud it was
   given; names the cluster stage's cluster ID, name and ownership; gives
   the release's module revision and images; lists exactly the requested
   pools, each with its requested mode and capacity, a ULID pool ID for
   an `Existing` or `Public` pool and none for a `Managed` one, within
   `poolCapacity`; and holds no private key. Its inventory is journalled
   after the cluster's. A mismatch fails the run before any capability
   profile starts.

### One deployment, every capability profile

[`run --hosting-environment <cloud>`](infraweave-lab.md#a-whole-cloud-hosting-environment)
without `--capability-profile` provisions once, runs every capability
profile `managedCloudPlatform.capabilityProfiles` lists against that one
deployment, and tears down once; `--capability-profile <name>` selects
that one alone, on a deployment of its own. In order:

1. **Selection.** The selected names, in the order the file lists them.
   A name the hosting environment does not list, or a dimension such as
   `--worker-pool-cloud` without `--capability-profile`, is refused
   before anything is provisioned.
2. **Preflight**, requiring only the selection's prerequisites.
3. **Up and Attach**, writing the shared `acceptance.json`, which names
   the selection's first capability profile.
4. **Each capability profile**, in `profiles/<name>/`:
   - it starts only before the last moment a capability profile may
     start, the journal's `expiresAt` less its `cleanupSeconds`, and its
     `go test` is cancelled at that moment, so the teardown keeps its
     whole bound;
   - it runs its own features, tags and gherkin placement against the
     shared manifest and checks its census, writing its `coverage/`,
     `evidence/` and `result.json`;
   - when its tests fail, `refusals.json` records what the clouds and
     providers refused: each distinct refusal's message, how often it was
     seen and, for a refused worker token, whether its issuer is the one
     the pools declare and its audience and authorized party the one the worker asked for,
     with the token's version. IDs
     are replaced, because it is the one part of a capability profile's
     evidence uploaded from a public repository's runner; a source that
     could not be read is listed under `unread`. Beside it,
     `evidence/<name>/server.log` of the run directory keeps what the
     deployed server's replicas logged since the capability profile started,
     each request with its route, status and duration, cleaned the same way:
     the teardown deletes the cloud's own copy. It is written before
     coverage restarts the worker controllers, whose logs it reads;
   - after a failure, the deployment's diagnostics go to its `evidence/`,
     then the health gate: the deployment
     and Dex are ready within 60 seconds, and the running vCPUs are
     within the bound; after a pass, the running vCPUs alone.
5. **Down**, once, on every path on which Up journalled the run, with
   diagnostics again when it fails.
6. **Records.** `profiles.json` and the whole run's `result.json`, which
   passes only when every capability profile and the teardown passed.

The capability profiles share the deployment, so what one leaves is the
next one's starting state; the health gate asks only whether the
deployment is still usable at all.

| What fails | Other capability profiles | Teardown | Run result |
|---|---|---|---|
| preflight | none run (skipped `preflight failed`) | nothing to tear down | failed |
| provisioning | none run (skipped `provisioning failed`) | runs | failed |
| a capability profile's tests, deployment healthy | run | runs once, at the end | failed |
| a capability profile's tests, deployment unhealthy | later ones skipped as failed (`deployment unhealthy after <name>`) | runs | failed |
| the cleanup deadline is reached | later ones skipped as failed (`the run's TTL leaves no time before cleanup`) | runs, with its full bound | failed |
| teardown | already ran; their results stand | reported; the reaper follows | failed |

### Commit statuses and scheduled runs

`infraweave-lab status` reports each capability profile of a cloud run on
the commit it tested, as the commit status
`cloud/<hosting-environment>/<capability-profile>`, with a link to the
Actions run. `--directory <run directory> --hosting-environment <cloud>`
posts one for each `profiles/<name>/result.json`; `--result <file>
--context <context>` posts one.

- **`success`** only when the profile's `result.json` has `passed` true and
  the cleanup of the deployment it ran on is recorded clean. A profile's own
  `result.json` never holds that cleanup, because one teardown ends the
  deployment every profile shared, so the run directory's `result.json`
  supplies it: its `cleanup` is recorded and its `cleanupError` is empty.
  A directory without that file posts nothing and the command fails.
  A capability profile of the bootstrapped cloud resources provisions
  nothing and records no cleanup, so its `result.json` alone decides it.
- **`failure`** otherwise, its description the first line of the profile's
  `error` or the run's `cleanupError`, at most 140 characters. A failed
  teardown therefore fails every profile of the run, since the deployment
  they ran on may still exist.
- **Nothing** for a narrowed run. A result lists in `narrowed` each
  dimension flag (`worker-pool-cloud=gcp`), `tags` and `features` it was
  given, and a parallel job partition; such a run selected fewer
  gherkin feature scenarios than the capability profile's file lists, so
  it proves less than a status says. `status` posts no status of the run, fails
  naming the entries, and the run's last pass stays what it was.

A scheduled run decides what to run from those statuses:
`infraweave-lab changed --status-context cloud/<hosting-environment>/<capability-profile>`
takes the last pass from the newest of `main`'s newest 300 commits whose
combined status holds the context in state `success`, then diffs that
commit to `HEAD` over the capability profile's derived inputs. One job runs
every capability profile of a hosting environment, so no workflow job names
one profile's pass; the status does. A context no commit has counts as a
change. The job that posts needs `permissions: statuses: write`.

### Teardown

[`infraweave-lab down`](infraweave-lab.md#infraweave-lab-down) tears a
run down from its own directory, or with `--owner` from a directory
rebuilt out of the run-state store alone. The whole teardown shares one
deadline, the journal's `cleanupSeconds`, or the hosting environment's
when the journal has none; at most `parallelism` worker pool clouds tear
down at once. One cloud's failure never stops another's teardown.

Each stage's destroy also has a bound of its own, the shorter of it and
the time left before the deadline. The bounds are sized from the destroys
live aws runs took, so that one slow stage fails alone and cannot spend
the time the others need:

| Stage | Destroy bound | Observed |
|---|---|---|
| an added role's, such as `run-sources` or `credential-federation` | 5 minutes | `run-sources` 7 seconds |
| `worker-pool-deployment`, on every cloud | 10 minutes | 19 seconds on aws |
| `worker-cluster` on aws | 15 minutes | 4m58s |
| `worker-cluster` on azure | 20 minutes | 6m49s |
| `worker-cluster` on gcp, and on any other cloud | 40 minutes | more than 28 minutes; a regional GKE cluster with its node pool, NAT, router, subnet and network takes about 30 to 35 |
| `hosting-deployment` on azure | 40 minutes | about 27 minutes, 25m29s of them the Container Apps environment |
| `hosting-deployment` elsewhere | 25 minutes | 5m43s on aws, whose README allows 10 to 15 minutes; about 10 on gcp, by its README |

`cleanupSeconds`, 3000, covers the longest chain: about 3 minutes of owner
checks and added stages, the pool deployments, gcp's 40-minute cluster
bound and a minute of readbacks, with 5 minutes to spare.
`managedcloudplatform.LongestTeardown` computes that chain from the
destroy bounds, and `TestUnitEveryCloudCleanupBoundHoldsTheLongestTeardown`
fails when a hosting environment's `cleanupSeconds` falls below it. The platform
job's `timeout-minutes` is `ttlMinutes` plus that, 350, within the 360
minutes a GitHub-hosted runner allows a job. The reaper's default
`--bound`, 55 minutes, is the longest teardown and 10 minutes for its
direct deletes and readback, and its job's 110 minutes hold it.

| Rule | Why | What a failure looks like |
|---|---|---|
| 1. **Owner.** The journal's owner is the run's, and every stage's variables and state name it, before any stage is destroyed. | A journal or state copied from another run must never destroy that run's resources. | `down` destroys nothing and fails with `Terraform state ownership differs from the cleanup journal; refusing every destroy`, naming the stage; the owner's own journal still cleans up. |
| 2. **Stages.** A `pending` stage without state, on the local backend or a remote one without its state object, is `never-applied`; an empty `state list` is `empty` and not destroyed; otherwise destroy within the stage's destroy bound or the time left, whichever is shorter, then `state list` must be empty. A stage on the local backend saves its state to the store after the destroy. Once the steps end, every stage the journal names that a failure left without an outcome is read back: `never-applied` or `empty` when its state lists nothing, otherwise `kept`. | A stage is destroyed only when it holds something, a destroy is proven by the state it leaves, and no stage a failed cloud skipped goes unrecorded. | The cloud's `error` names the stage and the resources its state still lists, or `<cloud> <role> still holds N resources` for a kept one. |
| 3. **Order.** Every App webhook lease a gherkin feature scenario journalled in the run directory and never restored is parked; then the stages of roles added after the four a run applies, `run-sources` among them, last applied first; then every worker pool cloud's pool deployment; then, side by side, per worker pool cloud its setup removal, cluster and readback, and offboarding followed by the hosting deployment; then the hosting cloud's readback, the readback outside the clouds and the runner. | The pools leave the platform's run space before offboarding deletes it, and a cluster outlives what its controllers own in the cloud. No cluster depends on the hosting deployment, so a slow cluster destroy never holds the deployment back. | The failing cloud's `error`; the other clouds' records show them torn down. |
| 4. **Setup removal.** Delete the Secrets setup created and, when setup owns it, the namespace, reporting what holds a terminating namespace while it waits and, past the bound, as the error. | A namespace held by a finalizer keeps cloud resources its controller owns. | `setup: namespace iw-workers still terminating after …: <blockers>`; past the bound the cloud fails naming them, and its cluster is kept. |
| 4a. **Unverified removal.** When kubectl cannot verify the removal, the cluster is kept and the cloud fails; with `AbandonSetup`, the cluster goes and the journal records `abandoned-with-cluster`. | A retry can still remove what the setup's objects own while the cluster exists. | `…; the cluster is kept so a retry can remove what the setup's objects own`. |
| 4b. **Node pools.** On a cloud whose provider is a `NodePoolDrainer`, gcp's, the instance groups of the node pools of every cluster labelled with the run's owner are scaled to 0 and read back stable or gone before the worker cluster's destroy, within that stage's bound; the destroy has what the drain left of it. The cluster is found by its label, so a cluster whose apply failed on its node pool, which the journal never recorded, is drained too. | A node pool's delete waits on an instance group whose zone cannot supply its machines: the group stays unstable while its target size is above 0, GKE's delete ends `InstanceGroupManager is unstable`, and a destroy past it hangs; at size 0 the group settles and the delete takes seconds. | `node pools: the node pool instance groups are not stable: <zone>/<group>`, naming each group; the cluster is not destroyed and is read back as `kept`. |
| 5. **Offboarding.** Unless resumed, a run with an onboarding record, a platform and its secrets offboards, through the platform's API as the test user and never its database. In each organization the record names, and in each of its accounts: list every kind that keeps a space from being deleted, in the run space or below it, or named `acc-` or `fed-` elsewhere, and record everything found so far in `evidence/leftovers.json`; delete the stacks, each deletion taking the stack's Google Cloud integration and service account with it; delete the modules and Terraform providers; delete the contexts, policies, integrations, each Azure deletion taking its Entra application with it, webhooks and worker pools a gherkin feature scenario named; then delete the spaces, the run space and the keys. Then the operator deletes each organization. Each deletion is read back as 404, and whatever is already absent counts as done, so a repeated teardown passes. Offboarding never waits on an organization's purge. `platform.offboarding` is `offboarded`, `never-onboarded`, `unreachable`, `skipped-resumed`, `platform-destroyed` or `failed`. | The test organizations live in the platform, not in any state; a fresh process has lost the credentials the sign-in needs. Each stack and integration goes through its own call before its organization, so nothing a run created in Entra or in the Google Cloud integration project is left for the organization's purge, and the record comes before the deletion, so cleaning up never hides a leak. | A failed offboarding still destroys the hosting deployment, fails the run and keeps the secrets; a retry finds the platform destroyed and is `platform-destroyed`; a stack that refuses its deletion, such as one with an active run, is named with the answer. When `evidence/leftovers.json` names anything, offboarding deletes it and is `offboarded`, and the cleanup still fails, its `error` naming each leftover. |
| 6. **Hosting.** Destroy the hosting deployment once every pool deployment is gone and offboarding has ended, then, once the hosting cloud's own worker cluster is gone too, read the hosting cloud back. | The deployment goes after everything that reaches the platform through it: the pool deployments, whose pools deregister through it, and offboarding. The hosting cloud's owner search lists what either its deployment or its cluster left. | The hosting cloud's `error` and `readback`. |
| 7. **Readback.** Every 15 seconds until the deadline: the owner search is empty, an owned cluster is absent, and every inventory entry of a kind the owner search cannot list is absent by `Present`. Inventory the run does not own is `borrowed`. | Owner searches lag behind deletes; some kinds carry no labels. Every provider's credentials are renewed every 4 minutes until the teardown ends, as during `up`: a readback can wait for most of the cleanup bound, and a cloud CLI that starts a session from a token file older than its token is refused. | `still present at the deadline`, listing what remains; an answer the cloud cannot give is `unknown` at once, never absent, naming the cloud's answer, such as `ExpiredTokenException`. |
| 8. **Outside the clouds.** Every owned entry of a kind an `External` reads, and the run's source repository by name, polled until absent; an entry of such a kind is seen present before its stage is destroyed. | A credential that cannot see a private repository is told it is absent. | `externals` records `present` or `unknown` with the error; an owned kind nothing reads fails, naming it. |
| 9. **Runner.** Remove the runner's services. | They live on the runner, not in a cloud. | `runner.error`. |
| 10. **Private files.** Only when everything passed: `secrets.json`, `onboarding/`, every `kubeconfig.json` and each stage's variables, plan and state backup go. | A retry needs them while anything remains. | `privateInputsRemoved` is false and the files stay. |
| 11. **Run state.** Only when everything passed: everything below `runs/<owner>/` is deleted. | A fresh process cleans the run up from it. | The store keeps the run. |
| 12. **Record.** `cleanup.json` is always written, its account, subscription, tenant and project identifiers replaced, because `down` prints it and the workflow uploads it, and a cleanup that did not pass fails. | The record is the proof, and the reaper's input. | `passed: false` and `error`. |

The credential token files the providers write are not removed by
`down`: each cloud's provider places them where its constructor says,
which `down` does not know.

### Cleanup without a human

Three layers remove what a cloud run leaves, each without the one
before it:

| Layer | When | What it takes | What it cannot take |
|---|---|---|---|
| The run's own cleanup | the job's `always()` step, as the run ends, passed or failed | everything the run's journal and state name, as [teardown](#teardown) describes | a run whose machine died, taking its directory |
| [`infraweave-lab reap`](infraweave-lab.md#infraweave-lab-reap) | on a schedule, from the run-state store and the clouds' owner labels | a run whose workflow run has ended, even inside its TTL; a run GitHub has no workflow run for, or one started outside a workflow, past its TTL; never a run whose workflow run is active | what carries no owner label and no journal names; what a cloud's provider cannot delete, which it reports as remaining |
| Budget alerts | when spend passes 50 USD a month on each cloud, or 15 USD a day on aws | nothing themselves: they e-mail the maintainer, who removes what the other layers missed | what nobody removes after the e-mail |

`reap` deletes only what names its owner exactly, never reads an answer
a cloud cannot give as absent, and keeps the run state of an owner while
anything of it may remain, so the next reap resumes from it.

Its `reap.json` lists every registered cloud under `clouds` with `read`,
the count of resources listed and any error, so a scheduled run shows
from its report alone that `aws`, `azure` and `gcp` were each read; a run
whose `clouds` hold fewer clouds than the registry, or any with `read`
false, did not read them all and does not pass.

#### What the reaper deletes on aws

The aws provider lists every resource that carries the owner label,
whatever its owner, through the region's tag search, and through IAM's own listings, which
that search does not reach, the IAM roles under `/infraweave-workers/` and
the IAM OIDC providers whose tags carry it. Each kind a run creates
is deleted with the commands below, kinds in this order, all with
`--region <region> --output json`; a resource its service reports as not
existing is deleted, and any other refusal leaves it remaining. A kind
outside the order stays and is reported.

| Kind | Commands |
|---|---|
| `eks:cluster` | `aws eks delete-cluster`, then `describe-cluster` until the cluster is not found |
| `ecs:service` | `aws ecs update-service --desired-count 0`, then `delete-service --force` |
| `ecs:cluster` | `aws ecs delete-cluster` |
| `ecs:task-definition` | `aws ecs deregister-task-definition` |
| `elasticloadbalancing:listener-rule`, `:listener`, `:loadbalancer`, `:targetgroup` | `aws elbv2 delete-rule`, `delete-listener`, `delete-load-balancer`, `delete-target-group`, by ARN |
| `rds:db` | `aws rds modify-db-instance --no-deletion-protection --apply-immediately`, `delete-db-instance --skip-final-snapshot --delete-automated-backups`, then `describe-db-instances` until the instance is not found |
| `rds:subgrp`, `rds:pg` | `aws rds delete-db-subnet-group`, `delete-db-parameter-group` |
| `ec2:vpc-endpoint` | `aws ec2 delete-vpc-endpoints`; an endpoint the answer lists as unsuccessful, other than not found, fails |
| `ec2:natgateway` | `aws ec2 delete-nat-gateway`, then `describe-nat-gateways` until `deleted` |
| `ec2:elastic-ip` | `aws ec2 describe-addresses`; `disassociate-address` when it has an association; `release-address` |
| `ec2:network-interface` | `aws ec2 delete-network-interface` |
| `ec2:security-group` | `aws ec2 describe-security-group-rules`, `revoke-security-group-ingress` and `-egress` for each rule, then `delete-security-group` |
| `ec2:subnet` | `aws ec2 delete-subnet` |
| `ec2:route-table` | `aws ec2 describe-route-tables`, `disassociate-route-table` for each association that is not the main one, then `delete-route-table` |
| `ec2:internet-gateway` | `aws ec2 describe-internet-gateways`, `detach-internet-gateway` from each VPC, then `delete-internet-gateway` |
| `ec2:vpc` | `aws ec2 delete-vpc` |
| `secretsmanager:secret` | `aws secretsmanager delete-secret --force-delete-without-recovery` |
| `logs:log-group` | `aws logs delete-log-group` |
| `acm:certificate` | `aws acm delete-certificate` |
| `kms:key` | `aws kms schedule-key-deletion --pending-window-in-days 7`; a key pending deletion counts as gone |
| `s3:bucket` | `aws s3api list-object-versions` and `delete-objects` in pages of 1000 until the listing is empty, each page passed in a private file and never in the arguments; then `delete-bucket` |
| `iam:role` | `aws iam list-attached-role-policies` and `detach-role-policy`, `list-role-policies` and `delete-role-policy`, then `delete-role` |
| `route53:record` | `aws route53 list-resource-record-sets`, then `change-resource-record-sets`, its request one JSON document with one `DELETE` change for the exact record set |
| `iam:oidc-provider` | `aws iam delete-open-id-connect-provider`, after the roles whose trust names it |
| `ssm:parameter` | `aws ssm delete-parameter`, only for a name under `/<owner>/` |

A delete refuses, before any command, a resource without a valid owner, an
ARN of another account or region, and an ID that does not have its kind's
shape. A Route 53 record carries no tags, so it is deleted only in the
zone named by the identifier `lab_zone_id`, and only when its name is
`<short ID of the owner>.<zone>` or a subdomain of it, which the hosting
deployment's domain and its certificate validation records are. `Owned`
lists the same records for an owner, by reading the zone's name
(`route53 get-hosted-zone`) and its record sets: an A, AAAA, CNAME or TXT
record set whose name is exactly `<short ID>.<zone name>` or ends with
`.<short ID>.<zone name>`, so a reap deletes them with the owner's other
resources. A name that only resembles it, such as another owner's or one
with the short ID as part of a label, is never the owner's. Every command
needs only an action the reaper's role grants.

#### What the reaper deletes on azure

The azure provider lists every resource group and resource of the test
subscription whose tags carry the owner label, whatever its value: a group
is kind `resources:group` and a resource its lowercase ARM type. Azure
cannot limit a role by tag, so the reaper's role reaches every resource
inside the run resource groups, and the provider reads each resource's tags
first and deletes only one whose owner tag equals the owner exactly. A group
is never deleted when it is the run resource group or the test DNS zone's group
the identifiers name, whatever its tags. Kinds are deleted in this order,
each with `--subscription <subscription>` from the identifiers; a resource
Azure reports as `ResourceNotFound` or `ResourceGroupNotFound` is deleted,
and any other refusal leaves it remaining. A kind outside the order stays
and is reported.

| Kind | Commands |
|---|---|
| `resources:group` | `az group delete --yes --no-wait`, then `az group exists` until `false`; everything inside goes with it |
| `microsoft.containerservice/managedclusters` | `az aks delete --yes --no-wait`, then `az aks show` until the cluster is not found; AKS removes its node resource group |
| `microsoft.authorization/roleassignments` | `az role assignment delete --ids`, only when the first resource of the assignment's scope carries the owner tag |
| the hosting deployment's types: container apps, managed environments and their certificates, Log Analytics workspaces, PostgreSQL flexible servers, Key Vault vaults, storage accounts, private DNS zones and their network links | `az resource delete --ids` |
| `microsoft.network/natgateways` | `az network vnet subnet update --remove natGateway` for each subnet of `az network nat gateway show`, then `az resource delete --ids` |
| `microsoft.network/publicipaddresses`, `microsoft.network/virtualnetworks`, `microsoft.managedidentity/userassignedidentities` | `az resource delete --ids` |
| `network:dns-record` | `az network dns record-set <type> delete --yes` |

A soft-deleted Key Vault is not purged: the reaper's role holds no purge
action and a soft-deleted vault costs nothing. A DNS record set carries no
tags, so it is deleted only when it is an A, CNAME or TXT record set of the
zone and group named by the identifiers `lab_dns_zone_name` and
`lab_dns_zone_resource_group`, and only when its name is the owner's short
ID or a name below it. `Owned` lists the same record sets for an owner by listing the
zone's, and the role assignments on each resource that carries the owner
tag and on each container of such a storage account, from
`az storage container-rm list`, which is how a role assignment is attributed
to the owner. A delete refuses a resource without a valid owner, an
ID outside the identifiers' subscription and an ID that is not its kind's.
Every command needs only an action the reaper's role grants.

A run also defines custom roles for its server, named
`infraweave platform <grant> <owner>`. The reaper reports those and doesn't
delete them, because its identity may not. After the owners are taken it
lists the subscription's custom roles with
`az role definition list --custom-role-only true`, which includes those
defined on a single resource. A role of that name is reported when it was
created before the cutoff of the principal sweep, or at no time Azure names,
and its run isn't active. `reap.json` holds each under the cloud's
`customRoles.left` with its owner. A role that is left, or a listing that
fails, fails the report, so the reaper's issue names it. A person then
deletes it with `az role definition delete --name "<name>" --scope <scope>`,
where the scope is the role's assignable scope.

#### What the reaper deletes on gcp

The gcp provider lists every resource of the test project, and of the
federation project the identifiers name, that the asset search returns
with the owner label `io_infraweave_lab_owner`, whatever its value,
and reads the expiry and the workflow run from the labels beside it. A Cloud
KMS key or key ring is never listed, deleted or counted as remaining: a key
ring cannot be deleted and a destroyed key keeps its record, so the
platform's destroy through its state schedules the key versions'
destruction. Google cannot label a network, a subnetwork, a router, a
workload identity pool, a service account, a custom role, a service
networking connection or a record set, so each is attributed by a name or a
mark derived from an owner a labelled resource names: the worker cluster's
name `iw-workers-<short ID>` and the hosting root's
`iw-platform-<first eight digits of the short ID>`, as the name itself or
followed by a dash; the credential federation pool `iwfed-<short ID>`; the
owner as a word of a service account's display name or description, or that
pool's ID and a dash as the start of its e-mail; the role ID
`infraweavePlatform_<first eight digits>`; and the short ID as a label of a
record's name. A network, subnetwork or router named for a cluster or the
hosting root, and an `iwfed-` pool, that no known owner derives is listed
without an owner, which `reap` reports as remaining and never deletes. A
pool Google keeps for 30 days after its delete is not listed. The
federation project holds only the credential federation relying parties,
so there the provider lists only buckets, pools and service accounts, and
Delete takes a pool or a service account of that project only when its ID
names it; any other kind there is refused. Every delete
runs with `--project <project_id> --quiet` and the kinds go in this order;
`NOT_FOUND` and `was not found` are success, and a kind outside the order,
including every Cloud KMS kind, is refused.

| Kind | Command |
|---|---|
| `container:cluster` | `gcloud container clusters describe --location <location>` and the drain `DrainNodePools` describes, which scales each node pool instance group to 0 until it is stable; then `gcloud container clusters delete --location <location> --async`, then `describe`, without `--async`, until it is not found |
| `cloud-run-service` | `gcloud run services delete --region <region> --async` |
| `forwarding-rule`, `target-https-proxy`, `url-map`, `backend-service`, `ssl-certificate`, `global-address` | `gcloud compute <collection> delete --global` |
| `network-endpoint-group` | `gcloud compute network-endpoint-groups delete --region <region>` |
| `sql-instance` | `gcloud sql instances delete --async`, then `describe` until it is not found |
| `service-networking-connection` | `gcloud services vpc-peerings delete --network <network> --service servicenetworking.googleapis.com` |
| `secret` | `gcloud secrets delete` |
| `artifact-registry-repository` | `gcloud artifacts repositories delete --location <region>` |
| `bucket` | `gcloud storage rm --recursive gs://<name>` |
| `dns-record` | `gcloud dns record-sets delete <name> --type <type> --zone <zone>`, an A, CNAME or TXT record of the zone the identifier `lab_dns_managed_zone` names |
| `compute:router`, `compute:subnetwork`, `compute:network` | `gcloud compute routers delete --region`, `gcloud compute networks subnets delete --region`, `gcloud compute networks delete` |
| `workload-identity-pool` | `gcloud iam workload-identity-pools delete --location global`, only the pool `iwfed-<short ID>` of the owner; its providers go with it |
| `service-account` | `gcloud iam service-accounts delete`, after the project's `list` shows the owner in its display name or description, whatever its e-mail |
| `custom-role` | `gcloud iam roles delete`, only the role whose ID carries the owner's short ID |

A cluster, an instance and a Cloud Run service are deleted without waiting,
since one command is bounded, and the cluster and the instance are polled; a
service networking connection that fails while the instance's deletion
settles is retried by the next reap and reported as remaining until then.
A delete refuses a resource without a valid owner, an ID outside the
project and an ID that is not its kind's. Every command needs only a
permission the reaper's custom role grants. The one-time resources of the
project carry no owner label and no derived name, so no command reaches
them.

#### The integration principals the reaper deletes

The runs' servers create principals for integrations, an Entra
application for each Azure integration and a service account for each
stack's Google Cloud integration. The run's teardown deletes them through
the platform's API, but a run that dies first leaves them, and they carry
no owner label: their names name the account and the integration, never
the run. So the reaper sweeps them apart from the owners, once a reap,
and is the one job that deletes what a teardown left. A principal is
deleted only when its cloud's filter admits it and it is older than
the longest run, `ttlMinutes`' largest value: no run lives longer, so an
older principal outlived the run that created it. `reap.json` records
each sweep under its cloud's `principals`, with the `cutoff`, each
deleted principal with what its delete leaves, such as azure's soft
delete, each kept one with its reason, and each the filter
admits that remains, with why. A sweep that cannot list, or a delete that
fails, fails the report; a dry run lists what it would delete as
remaining. The aws hosting environment creates no principal for an
integration: an AWS integration names a role in the customer's account.

| Cloud | What the sweep deletes | Filter | Readback | Grant |
|---|---|---|---|---|
| azure | the tenant's Entra applications, listed through Microsoft Graph as the reaper's own sign-in | its owners include the operator application's service principal, whose object ID the identifier `operator_principal_id` names, its display name starts `infraweave-`, and Graph names a creation time before the cutoff; read again before the `DELETE`, a soft delete that leaves the application in the tenant's deleted items for 30 days | `GET` until Graph answers 404 | `reaper-identity/azure`'s custom directory role, assigned at the tenant scope: `microsoft.directory/applications/standard/read`, `owners/read` and `delete`, with Microsoft Graph's read-only `Application.Read.All` for the listing and no permanent delete; it reaches the whole tenant, so the filter is the limit |
| gcp | the service accounts of the test project and, when the identifiers name `integration_project_id`, of the integration project, where a run's server creates stacks' integration accounts | its ID is `iw-` and a ULID in lower case, and the ULID's time, the stack's creation, is before the cutoff; checked again before the delete | `gcloud iam service-accounts delete`, then the project's `list` until it no longer names the account | `reaper-identity/gcp`'s `infraweaveLabReaper` on the test project, which it holds for the runs' service accounts too, and `infraweaveLabReaperIntegration` on the integration project: `iam.serviceAccounts.list`, `get` and `delete` |

Every other application or account is kept. The worker and hosting
accounts `iw-workers-` and `iw-platform-` start `iw-` but carry no ULID,
so the integration sweep keeps them, and the owner sweep above takes them
by their owner's mark.

#### What the reaper deletes outside the clouds

A run's source repository lives in the test GitHub organization, which
carries no label, so its name, `infraweave-lab-<owner>-sources`, is its owner
marker. The reaper's GitHub sweeper pages the organization's repositories,
keeps those whose name is exactly that form, and before each delete checks
the name again, so a token with administration over every repository still
deletes nothing else; the repositories of the hosted version control
provider run, `infraweave-lab-<Unix time>-<run>`, never match. A delete
answered 404 is done, and a repository is read back with a `GET` until it
answers 404. A token that cannot see the organization's private repositories
lists none and looks like a clean organization, which only the reaper
workflow's by-hand run proves it does not.

Those hosted VCS provider repositories are the reaper's too: each reap
runs the sweep a `vcs-provider-integration` run makes when it starts, for
github, gitlab on gitlab.com, bitbucket-cloud and azure-devops. A name
`infraweave-lab-<Unix time>-<run>` more than a day old is deleted (gitlab's
run groups below the test group for good, azure-devops' purged from the
recycle bin too) and read back until it is absent; nothing outside the
test organization, group, workspace or project is listed. github's sweep
reads the organization and token the source repository sweeper reads; the
reaper workflow maps every provider's variables from the repository
secrets of the same names, the copy the cloud runs read; a provider whose
secrets are absent is skipped and fails nothing. A sweep finds only
what its credential's listing names, so a repository the credential cannot
see is not deleted, and stays until a person deletes it.

### Evidence of a failed run

`Diagnostics` keeps what a reviewer needs to see why a run failed, in the
run directory's `evidence/`, and nothing that names an account,
subscription, project, secret, token or key. Each piece is tried whatever
failed before it, and the errors come back together.

| Evidence | Holds |
|---|---|
| `deployment.json`, `review.json`, `acceptance.json`, `cleanup.json` | the journal, the preflight review, the deployment manifest with each key file named by its base name and the Postgres credentials removed, and the cleanup record; each when the run wrote it |
| `<stage directory>/terraform.log`, `outputs.json` | the log of every stage the journal records past `pending`, with private key blocks removed, and, for an `applied` stage, its outputs, each output Terraform marks sensitive shown only as `[sensitive]`; the stage directories are `hosting/`, `<cloud>/cluster/`, `<cloud>/pool-deployment/` and `<cloud>/<role>/` |
| `<cloud>-kubernetes-<phase>.log`, `<cloud>/namespace-blockers.txt` | each worker pool cloud's namespace read through its kubeconfig, `provision` before a cleanup record exists and `cleanup` after, and for a namespace that is terminating what holds it |
| `services/terraform.log` | the runner services' Terraform log |

Everything goes through one redactor: the journal's account identifiers,
each cloud's required identifiers, the run's generated secrets and their
hashes, the credentials and role in the environment the stages start with,
the providers' token files, the run-state role and the test GitHub organization,
GitLab group and parked hook URL. Patterns catch what no value names:
e-mail addresses, bearer tokens, credentials in URLs, subscription and
tenant paths, account IDs in ARNs and project numbers. An identifier a tool
cut short, as Terraform prints a long resource ID, is replaced as a whole
one is, and before a job uploads anything
[`infraweave-lab identifiers check`](infraweave-lab.md#infraweave-lab-identifiers-check)
searches it for the clouds' identifiers and fails when one is left. The run's private files are never
published, under any name or below any directory of the same name:
`secrets.json`, `dex.json`, `onboarding/`, every `kubeconfig.json`, each
stage's variables, saved plan, state and backend file, the run-state
store's journal and `no-state` objects and the providers' token files.

### What every cloud run needs outside the clouds

- **The test GitHub App of its hosting environment.** Every cloud run
  clones its source repository through that App, so the App must be set
  up (`infraweave-lab app check` passes), installed on the test
  organization with access to all its repositories, since a run creates
  its own, and parked: its webhook at its parked URL, leased by no run.
  Each platform hosting environment has its own App, and so its own
  webhook and lease: the three cloud hosting environments run at the
  same time, and only two runs of the same one must never overlap, which
  the workflow's one concurrency group per hosting environment ensures.
  The run reads the App from `LAB_GITHUB_APP_ID`,
  `LAB_GITHUB_APP_PRIVATE_KEY`, `LAB_GITHUB_HOOK_READY` and
  `LAB_GITHUB_HOOK_PARKED_URL`, which its job sets from the hosting
  environment's `…_<CLOUD>` secrets; [bootstrap](bootstrap.md#runbook)
  says how each App is created. Preflight proves the lease free when the
  run starts; it cannot reserve it.
- **The test organization's login and admin token**,
  `LAB_GITHUB_ORGANIZATION` and `LAB_GITHUB_ADMIN_TOKEN`, secrets of
  `managed-cloud-platform`, one pair for every cloud hosting environment:
  the `run-sources` stage creates and
  destroys the run's repository with the token, the gherkin feature scenarios push to it
  with it, and teardown reads the repository back with it, since GitHub
  answers 404 for a private repository a caller cannot see. No App's
  credential is the token.
- **The gitlab.com token**, `LAB_GITLAB_TOKEN` for the group
  `LAB_GITLAB_GROUP`, secrets of `managed-cloud-platform` too, where a selected capability
  profile uses it; its
  `environment.yaml` names `gitlab-token` among the prerequisites of the
  profiles that do.

A prerequisite the environment names with no check is a problem, never
a pass.

### What a reviewer sees before approving

[`infraweave-lab preflight`](infraweave-lab.md#infraweave-lab-preflight)
runs before the approval of a billable run and writes `review.json`,
which the workflow uploads. It names the hosting environment, its
`environment.yaml` digest and bounds, what the run requests of the
bounds and every rule it breaks, the concurrent total of the cloud
hosting environments, the release pins (the module
revision, the worker artifacts' revision and the server image), and the
verdict of every check: each tool, each worker pool cloud's roots,
inputs, credentials, vCPU quota and cluster, the run state store, the test DNS
zone and each prerequisite, `ok` or the problem, and whether all passed.
It reports every problem at once and never skips a cloud; a cloud that
cannot answer is a problem, never a pass. The repository is public, so
the review carries no account, subscription or project identifier, no
organization login, no group path and no hook URL: each is replaced by
its name in brackets.

### Bounds

Each cloud hosting environment's `environment.yaml` sets the bounds of
its runs, within the ranges the capability profile file package allows.
Preflight refuses a run that asks for more before anything is applied,
and records what the run requests and every rule it breaks under
`bounds` in `review.json`, beside the seven values.

| Bound | What is checked | When | On a violation |
|---|---|---|---|
| `ttlMinutes` | `provisionSeconds + readinessSeconds + cleanupSeconds` is at most `ttlMinutes × 60`; `--job-timeout-minutes` is at least `ttlMinutes`, and is required where `GITHUB_ACTIONS` is `true`; the capability-profiles matrix gives the job `ttlMinutes` plus `cleanupSeconds`, rounded up to a minute | preflight | preflight fails; nothing is applied |
| `vcpus` | the vCPUs each cloud's cluster inputs declare are at most the bound, on every cloud that declares a count (aws declares none); the quota headroom is at least the bound, or on aws at least 4, since its nodes start only as Pods need them | preflight | preflight fails; nothing is applied |
| `poolCapacity` | the sum of each cloud's pools' capacities is at most the bound | preflight | preflight fails; nothing is applied |

#### Concurrent total

The three cloud hosting environments run at the same time, each behind
its own approval, its own test GitHub App and its own concurrency group,
so three deployments and nine worker clusters can exist together. With
the committed bounds the totals on each cloud are three times the
per-run bounds:

| Cloud | Worker clusters | vCPUs | Pool capacity |
|---|---|---|---|
| `aws` | 3 | 48 | 12 |
| `azure` | 3 | 48 | 12 |
| `gcp` | 3 | 48 | 12 |

Each cloud's quotas are requested for that total, because preflight's
quota check is per run: three runs that start together each see the
same headroom and none sees the others'. `review.json` states the total
as `concurrentTotal`, which never fails a review. The bounds a run is
refused on and the budget alerts are per run and unchanged.

### When a run's machine dies

A CI machine that dies takes the run directory with it, journals
included. The reaper takes the run's cloud resources and its source
repository once the workflow run has ended. Nothing parks the test
GitHub App's webhook without a person: the next run's preflight finds
it leased and prints how to park it. When no run of the same hosting
environment is in flight, `infraweave-lab app restore --parked`, given
that App's variables, parks it and reads it back; parking under a live
run sends that run's deliveries to the parked URL.

### What the tool asks aws

The `aws` provider issues these commands through the AWS CLI, each with
`--output json`; the ones that take a Region also take `--region`. A
command the cloud refuses for any reason but the one named below is read as
unavailable, never as absent.

| Method | Command | Reading |
|---|---|---|
| `VerifyIdentity` | `aws sts get-caller-identity` | `Account` equals `account_id` |
| `AvailableVCPUs` | `aws service-quotas get-service-quota --service-code ec2 --quota-code L-1216C47A`; `aws service-quotas get-service-quota --service-code eks --quota-code L-1194D53C`; `aws eks list-clusters` | the vCPU quota's `Value`; fails when the cluster quota minus the number of clusters is below 1 |
| `DeclaredVCPUs` | none | not declared: EKS Auto Mode's built-in node pool has no limit |
| `RunningVCPUs` | `aws ec2 describe-instances --filters Name=tag:io.infraweave.lab.owner,Values=<owner> Name=instance-state-name,Values=pending,running` | sum of `CpuOptions.CoreCount` times `CpuOptions.ThreadsPerCore` |
| `Cluster` | `aws eks describe-cluster --name <name>` | `ResourceNotFoundException` is absent; `cluster.status` `ACTIVE` is ready; any other status is not ready |
| `ClusterID` | none | `arn:aws:eks:<region>:<account_id>:cluster/<name>` |
| `ClusterCredential` | none | kubectl runs `aws eks get-token --cluster-name <name> --region <region> --output json` |
| `Owned` | `aws resourcegroupstaggingapi get-resources --tag-filters Key=io.infraweave.lab.owner,Values=<owner>`, a page at a time | each hit kept only if `Present` |
| `Present` | the describe call of the hit's service and resource type, below | gone when the answer says so; a type with no entry is present |

The tag search lags a delete, so `Present` reads a hit back from its own
service:

| Resource | Command | Missing marker | Gone when |
|---|---|---|---|
| ECS cluster | `aws ecs describe-clusters --clusters <arn>` | none | every cluster is `INACTIVE` |
| ECS service | `aws ecs describe-services --cluster <cluster> --services <arn>` | `ClusterNotFoundException` | every service is `INACTIVE` and every failure is `MISSING` |
| ECS task | `aws ecs describe-tasks --cluster <cluster> --tasks <arn>` | `ClusterNotFoundException` | every task's `lastStatus` is `STOPPED` or `DELETED` and every failure is `MISSING`; ECS describes a stopped task for at least an hour, even after its cluster is deleted |
| ECS task definition | `aws ecs describe-task-definition --task-definition <arn>` | `Unable to describe task definition` | `INACTIVE` or `DELETE_IN_PROGRESS` |
| KMS key | `aws kms describe-key --key-id <arn>` | `NotFoundException` | `PendingDeletion` or `PendingReplicaDeletion` |
| EC2 NAT gateway | `aws ec2 describe-nat-gateways --nat-gateway-ids <id>` | `NatGatewayNotFound` | every gateway is `deleted` |
| VPC endpoint | `aws ec2 describe-vpc-endpoints --vpc-endpoint-ids <id>` | `InvalidVpcEndpointId.NotFound` | every endpoint is `deleted` |
| Security group rule | `aws ec2 describe-security-group-rules --security-group-rule-ids <id>` | `InvalidSecurityGroupRuleId.NotFound` | no rule is listed |

In a job that may mint GitHub tokens and exports `AWS_ROLE_ARN`, the CLI,
Terraform's provider and the S3 backend assume the role themselves from a
web identity token file for audience `sts.amazonaws.com`, which `Refresh`
rewrites with a token that is still valid. Elsewhere the
caller's own AWS profile is used.

### What the tool asks azure

`internal/devtools/lab/managedcloudplatform/provider/azure` runs these
commands, every one with `--output json` and, where the command takes
one, `--subscription` set to the run's `subscription_id`; nothing selects
the CLI's default subscription.

| Question | Command | Reading |
|---|---|---|
| Who is signed in | `az account show` | `tenantId` and `id` equal the identifiers |
| Quota headroom | `az vm list-usage --location` | the `cores` entry's `limit` less `currentValue` |
| Family quota headroom | `az vm list-skus` for each pool's `vm_size`, then `az vm list-usage --location` | per size's `family`, the pools' declared vCPUs in it against that entry's `limit` less `currentValue`; preflight fails the quota naming a family that is short, since AKS refuses a cluster on it whatever the `cores` headroom |
| vCPUs a cluster declares | `az vm list-skus --resource-type virtualMachines --size` for each pool's `vm_size` | the system pool's `node_count` and the workers pool's `max_count`, each times the size's `vCPUs` capability |
| vCPUs an owner runs | `az vmss list --query` on the owner tag | each scale set's `sku.capacity` times its size's `vCPUs`; AKS copies the cluster's tags onto the scale sets of its node resource group |
| The cluster | `az aks show --resource-group --name` | `ResourceNotFound` or `ResourceGroupNotFound` is absent; `provisioningState` `Succeeded` with `powerState.code` `Running` is ready |
| What an owner left | `az resource list --tag` and `az group list --tag` | every entry, the groups as kind `resources:group` |
| One resource | `az resource show --ids`, or `az group exists --name` for a group | `ResourceNotFound` is absent |

kubectl reaches the cluster through `kubelogin get-token --server-id`
with the AKS Entra ID server application, `--login azurecli` on a
machine and `--login workloadidentity` in a job; the kubeconfig holds the
command and no token.

In a job, `Refresh` fetches a GitHub token for the audience
`api://AzureADTokenExchange` on every call, writes it to the file
`AZURE_FEDERATED_TOKEN_FILE` names (which `workloadidentity` reads), and
runs `az login --service-principal --federated-token` when the last
sign-in is 30 minutes old: the CLI fails with `AADSTS700024` once the
assertion and its access token have both expired, which a 300-minute run
outlives. The token appears only in that command's argument list, which
no error or log names. `ARM_USE_OIDC` and the other `ARM_` variables
pass through: Terraform's provider asks GitHub's endpoint itself.

### What the tool asks gcp

`internal/devtools/lab/managedcloudplatform/provider/gcp` issues these
commands through `gcloud`, each with `--format=json`; the ones that take a
project also take `--project`. A command the cloud refuses for any reason
but the one named below is read as unavailable, never as absent.

| Method | Command | Reading |
|---|---|---|
| `VerifyIdentity` | `gcloud projects describe <project_id>` | `projectNumber` equals `project_number` and `lifecycleState` is `ACTIVE` |
| `AvailableVCPUs` | `gcloud compute regions describe <region of location>` | the one quota whose `metric` is `CPUS`: `limit` less `usage` |
| `DeclaredVCPUs` | `gcloud compute machine-types describe <machine_type> --zone <first node location>` | `guestCpus` times the cluster inputs' `node_pool.total_max_nodes`; declared. A `node_pool.node_locations` of fewer than three distinct zones is refused before the describe: the worker cluster's node pool spans its region's three, so one zone that cannot supply machines leaves workers running in the others |
| `DrainNodePools` | `gcloud container clusters list --filter resourceLabels.io_infraweave_lab_owner=<owner>`, then for each node pool instance group `gcloud compute instance-groups managed describe <group> --zone <zone>`, and `resize <group> --size 0 --zone <zone>` while its `targetSize` is not 0, every 15 seconds | done once every group is `status.isStable` at `targetSize` 0 or not found; a group still unstable when the stage's bound ends is named in the error; a group URL outside the project is refused |
| `RunningVCPUs` | `gcloud compute instances list --filter 'labels.io_infraweave_lab_owner=<owner> AND status=RUNNING'`, then `machine-types describe` for each machine type | sum of `guestCpus` |
| `Cluster` | `gcloud container clusters describe <name> --location <location>` | `NOT_FOUND` or `Not found` is absent; `status` `RUNNING` is ready; any other status is not ready |
| `ClusterID` | none | `projects/<project_id>/locations/<location>/clusters/<name>` |
| `ClusterCredential` | none | kubectl runs `gke-gcloud-auth-plugin`, which reads the cluster's endpoint and CA from the kubeconfig and stores no token |
| `Owned` | `gcloud asset search-all-resources --scope=projects/<project_id> --query=labels.io_infraweave_lab_owner=<owner>` | every hit except Cloud KMS keys and key rings: a destroyed key keeps its record |
| `Present` | `describe` by kind, below | `was not found`, `NOT_FOUND` or `Not found` is absent; a kind with no entry is present |

Google cannot label networks, subnetworks, routers or node pools, so the
owner search never lists them and `UnlabelledKinds` names them for the
readback to check with `Present`:

| Kind | Command |
|---|---|
| `compute:network` | `gcloud compute networks describe <name>` |
| `compute:subnetwork` | `gcloud compute networks subnets describe <name> --region <region>` |
| `compute:router` | `gcloud compute routers describe <name> --region <region>` |
| `container:node-pool` | `gcloud container node-pools describe <name> --cluster <cluster> --location <location>` |

The ID must be in the run's project and have the layout of its kind, such
as `projects/<project>/regions/<region>/routers/<name>`.

`Refresh` does nothing and `Environment` returns its input: the credential
file `google-github-actions/auth` writes names GitHub's token endpoint as
its credential source, so `gcloud`, the plugin and Terraform's provider
renew their own tokens.

## bootstrapped-cloud-resources

**Stands up.** Nothing per run: the run uses the one-time roots
[bootstrap](bootstrap.md) applies in each cloud's dedicated account, and
takes its cloud identity from the GitHub environment's secrets those
roots feed. No cloud deployment, cluster or root is applied for a run.

**Runs.** `cloudresources` runs the capability profile itself. Its
preflight names every variable the file's `inputs` and `identities` read
that is unset or empty, and fails without GitHub's OIDC token endpoint.
For each identity in the file's order, `ciidentity` signs in through
that endpoint with the cloud's audience and writes the token, and on
`gcp` an external account credentials file, `0600` under the run
directory's `sign-in/<identity>`; then each package of the file runs
under `go test` with every ambient cloud credential removed. Each
identity is one phase, and the first that fails ends the run.

**Terraform roots.** `objectstore/<cloud>` (a bucket that deletes objects
after a day, and the writer and deleter identities) and `kek/<cloud>`
(the KEK and signing keys), under `test/terraform/cloud`.

**Removed by.** Nothing: the one-time roots outlive every run. An
`object-storage-drivers` run deletes its own prefix, and the bucket's
one-day lifecycle rule clears what a failed run leaves; a
`key-encryption-keys` run creates no key.
