# infraweave acceptance deployments

The lab deploys what an acceptance suite runs against. Terraform provisions
real PostgreSQL, RustFS object storage and TLS Gitea, plus a private network
and three owned data volumes, and for the `kubernetes` suite a k3s cluster
beside them. The same covered application, server replicas, launchers,
workers, OPA/Rego programs and Gherkin assertions exercise them. Nothing
substitutes an API fake for these services.

The application under test is built from the current checkout. Runner images
supply the infrastructure tools; application/worker executables remain separate
current-source artifacts. The [target architecture](../../../docs/diagrams/test/architecture-matrix.drawio.svg)
shows every entry point, trigger, platform and target.

`infraweave-lab` (`tools/infraweave-lab`) provisions and runs the suites that
run on the runner; [its design](../../../docs/testing/infraweave-lab.md)
documents every command and flag. `cloudlab.py` in this directory runs the
managed cloud worker batches below.

## Run a suite

Use the official Terraform release pinned by `test/deps/tools.go` and a
reachable Docker daemon. The [`dockerservices`](../dockerservices/main.tf)
root holds the services; its provider is pinned to `kreuzwerker/docker` 4.7.0
with checksums for local ARM64 and both Linux architectures. Service images
come from the same immutable pins as ordinary acceptance. These suites use the
runner's Docker and create no cloud resources.

```sh
GOWORK=off go run ./tools/infraweave-lab run policies --fips --directory /private/tmp/new-policies
```

The directory must be new or empty. Each deployment gets a unique owner,
Terraform backend, provider-data directory, TLS fixture and service ports, and
a new invocation never adopts or destroys another's directory. Tests validate
the manifest's schema, running containers, Terraform ownership labels and exact
loopback port bindings before connecting. They never silently start
replacement dependencies. Each test process gets its own database template and
fixture namespace, including nested capture replays.

| Suite | Platform | Gherkin selection |
|---|---|---|
| `policies` | `dockerservices` | `@policies` across partitions: real Rego V0/V1, approvals, warnings, flags, isolation and limits |
| `kubernetes` | `kubecluster` | the `kubernetes-lab` partition: real owned k3s API/node/namespace, the worker CRDs, replicated `infraweave worker-controller` processes reconciling pools against two servers, and runs executed in Pods |
| `vcs` | `vcs` | the `vcs-lab` partition against repositories on a hosted VCS provider: `--vcs` names the provider's VCS lab file, and `--tags '@lab:github'` and `--features features/vcs/feedback.feature` narrow it to one provider and feature |
| `workers-aws`, `workers-azure`, `workers-google` | `aws`, `azure`, `google` | the `managed-cloud-workers` partition against one cloud's committed `test/terraform/cloud/workers/<cloud>` root and the platform in its platform cloud |
| `workers-multicloud` | `multicloud` | the same partition with all three clouds attached concurrently under one owner and one control plane |

`infraweave-lab` refuses the managed cloud platforms; `cloudlab.py` runs those
suites, as below. `--platform dockerservices` runs a `containers` suite, such
as `core` or `terraform`, against the same Terraform-owned services.

The `kubernetes` suite runs at most one scenario per CPU of its k3s node (two
by default), whatever the host's `GOMAXPROCS`: every scenario's run and helper
Pods share that node, and more at once spend the time scenarios give the
product's own deadlines. Before a scenario's worker controllers start, the
suite pulls the scenario's runner image into the node, so no helper or run Pod
waits on the kubelet's one-at-a-time pulls.

`--fips` builds and runs infraweave's covered application and acceptance
harness with `GOFIPS140=certified` and `GODEBUG=fips140=only`. These settings
are scoped to those processes: official Terraform's provider installer uses
OpenPGP key IDs that require SHA-1 and cannot inherit the application's
FIPS-only runtime switch. Provider signature and locked package-checksum
verification remain enabled.

`--terraform` and `--docker` choose the executables, and `--root` another
services root. `up` provisions a deployment without running a scenario,
`verify` checks one, and `down` destroys it; a second successful `down`
verifies absence again without the private files the first one deleted.

## Evidence and cleanup

A run streams test progress and keeps its complete log. It passes only if at
least one scenario and step executed, every step passed, and cleanup
succeeded. Failed commands and cancellation still enter the cleanup path.
Terraform destroy is followed by empty-state and label-filtered Docker
container, volume and network readback. Images stay cached for other owners.
Private server keys, the saved deployment plan and the state backup are deleted
only after absence is verified. A failed cleanup keeps its private journal and
fails the run, and `down` retries cleanup from that journal.

The private deployment directory contains `acceptance.json`, `readiness.json`,
`result.json`, `cleanup.json`, covered profiles under `coverage`, and executed
reports and diagnostics under `evidence`. CI uploads reports, redacted
Terraform failure diagnostics and coverage; it excludes Terraform state, plans,
private variables and TLS keys.

## Deployment manifest

`acceptance.json` is the run's one deployment manifest, written owner-only
(0600) and named to the acceptance suite by `INFRAWEAVE_LAB_MANIFEST`, the only
lab variable the suite reads. `test/lab/deployment` reads it with `Read` and
writes it with `Write`; its schema is 2:

| Key | Content | Written for |
|---|---|---|
| `schema`, `owner`, `suite`, `deployedOn` | the schema, the run's owner, its suite and the platform that deployed it | every run |
| `services` | `postgres`, `objectStore` and `gitea`: container, loopback endpoint, Gitea's CA file | every run |
| `kubernetes` | the k3s container, endpoint, owned namespace and private kubeconfig file | `kubecluster` suites |
| `vcs` | `publicUrl`, `webhookListen`, `hookJournals`, `terraformRoot`, and for GitHub `github.ready` and `github.parkedUrl` | `vcs` suites, from the private file `--vcs` names |
| `workers` | per cloud: provider, owner, suite, cluster ID, namespace and its UID, pool names | managed cloud suites |
| `platform` | provider, public URL, `caFile`, the certificate authority the URL is verified against beside the system roots, organization, account, and `keyFiles`, each tenant's private API key file | managed cloud suites |

Decoding is strict: an unknown key in any section, another schema, an owner
outside `iw-lab-*`, a suite the catalog in `test/lab/suites` does not define,
or a section missing from or added to what the suite's platform deploys fails
the first scenario with a message naming the section. Secrets appear only as
paths to owner-only files. The shared fixtures in `test/lab/deployment/testdata/` are
the shape these writers' tests produce for a services, Kubernetes, VCS and
multicloud run, and the Go tests decode them, so neither side changes alone.

`.github/workflows/vcs-lab.yml` applies each real provider's Terraform
repository and hook root, then runs `infraweave-lab run vcs` with the
provider's VCS lab file once for each source, webhook and feedback feature,
each on a new deployment. The protected `vcs-lab` environment, its main-only
rule and a stable concurrency key keep two runs from sharing a GitHub App.

## The Kubernetes suite

The `kubernetes` suite's `kubecluster` platform adds a Terraform-owned
privileged **control-plane fixture** using the committed multi-architecture
`ImageK3s` digest. This infrastructure privilege is separate from the
unprivileged run/controller contract; no DinD worker or controller-host mount
is introduced. It uses the pinned Docker provider and committed lock, an owned
network/volume, loopback-only dynamic API port, 2 CPUs and 4096 MiB limit
(configurable within 1–4 CPUs/2048–8192 MiB). Bundled image-pulling add-ons
are disabled. K3s applies the Terraform-supplied owner namespace. The
[official server flags](https://docs.k3s.io/cli/server) describe the disabled
components and kubeconfig behavior; the digest is the executed pin, not a
floating latest tag.

```sh
GOWORK=off go run ./tools/infraweave-lab run kubernetes --fips --directory /private/tmp/new-kubernetes
```

The private manifest includes the cluster container ID, exact HTTPS loopback
endpoint, owner namespace and private kubeconfig path. The platform exports
the embedded CA and client certificate and key without printing them, waits
at most 180 seconds for actual API/node/namespace readiness, and the Go
harness independently validates Docker labels, exact published port, TLS
identity and namespace owner. An absent, stopped, foreign or unreachable
cluster fails before application scenarios, and nothing provisions a
replacement. `infraweave-lab verify --directory <dir>` performs the same live
checks on a deployment `up` provisioned. TLS material, Terraform state/plans
and kubeconfig stay private. Verified destroy removes private keys, saved plans
and kubeconfig; the empty state and public certificates remain as readback
evidence. Repeated cleanup needs no removed files.

Ordinary and native acceptance partitions keep their scenarios; only the
`@kubernetes-lab` cases require this explicitly provisioned cluster. The three
cases run actual current-source `infraweave` servers through normal API/SDK paths
and prove existing worker-pool create/delete, authorization denial and malformed
CSR refusal. The worker CRD schemas are installed and exercised through real
admission, and `kubernetes_controller.feature` runs replicated
`infraweave worker-controller` processes in per-scenario namespaces against two
servers behind an HTTPS front: managed and existing pools, leader replacement,
ownership refusals, the private-workers limit and finalizer cleanup.
`kubernetes_execution.feature` executes OpenTofu and Terraform runs in Pods:
the suite builds a bootstrap image of the current Linux `infraweave` and
imports it into the node with `ctr`, and the node pulls the pinned runner
images from GHCR. Pods reach the front at the lab network's gateway on Linux,
or at `host.docker.internal` under Docker Desktop, where host processes reach
the same address through a loopback proxy; coredns is disabled, so every
address is an IP. `kubernetes_initialization.feature` has each slot's
launcher admit a run's server-signed token against the run token keys before
its initialization policy verifies it again and runs its helper Pods.
`kubernetes_chart.feature` installs two releases of the
`deploy/helm/infraweave-workers` chart through Helm's SDK, the imported
bootstrap image as each controller's image, and runs a local preview in a
release's Pods; it checks RBAC denial, readiness through an outage of the
front, upgrade, controller restart, the draining uninstall and refused values.
They do not claim managed cloud deployment, which this suite does not deploy.
Empty, skipped and undefined scenario reports still fail the run's census.

Before the suite runs in CI, its failure controls run:

```sh
GOWORK=off go run ./tools/infraweave-lab controls kubernetes --directory /private/tmp/new-kubernetes-controls
```

They provision two independent owners, reject a foreign manifest and a mismatched
Terraform cleanup journal before destroy, pause the real first cluster and require
verification to fail, resume the same container and recheck readiness, then destroy
and repeatedly clean the first owner while the second stays live. A final cleanup
verifies both owners absent even after an earlier failure. `controls.json` keeps
only outcome, ownership and readback metadata, never a kubeconfig.
Terraform/Docker commands have bounded timeouts; shared cached images remain
for other invocations.

## Managed cloud worker batches

The `workers-*` batches attach Terraform-managed EKS Auto Mode, AKS and GKE
Standard worker hosting to the same lab, each in its cloud's dedicated
account, subscription or project, which [`landing-zone`](../cloud/README.md)
creates. Each selects the `@managed-cloud-workers` scenarios in
`features/workers/managed_cloud_workers.feature`, which ordinary and other
lab partitions exclude. The pools register with one infraweave platform the
batch applies in its platform cloud, `test/terraform/cloud/<cloud>`, and
onboards through that platform's public origin alone. The committed
definition fixes the clouds, the platform cloud (`platform`, which a
single-cloud batch may leave out, and `workers-multicloud` sets to `aws`) and
the bounds a reviewer approves before any billable apply: parallel clouds, owner
TTL, the vCPU quota headroom each cloud must have, configured pool capacity per
cloud, and provisioning, readiness and cleanup time. `cloudlab.py` refuses a
definition outside the controller's limits and records its SHA-256 in the
journal and review.

```sh
GOWORK=off go build -o /private/tmp/infraweave-lab ./tools/infraweave-lab
python3 test/terraform/lab/cloudlab.py preflight --batch workers-multicloud \
  --artifacts /private/tmp/worker-artifacts.json --server-image "$server_image" \
  --inputs aws=/private/tmp/aws.json --inputs azure=/private/tmp/azure.json \
  --inputs google=/private/tmp/google.json
python3 test/terraform/lab/cloudlab.py run --batch workers-multicloud --fips \
  --lab /private/tmp/infraweave-lab --directory /private/tmp/new-cloud-batch \
  --artifacts /private/tmp/worker-artifacts.json --server-image "$server_image" \
  --inputs aws=/private/tmp/aws.json --inputs azure=/private/tmp/azure.json \
  --inputs google=/private/tmp/google.json
python3 test/terraform/lab/cloudlab.py down --directory /private/tmp/new-cloud-batch
```

`cloudlab.py run` provisions the batch, runs its scenarios through
`TestE2EFeatures` against the deployment manifest it writes, and cleans up on
every exit; it refuses a batch without clouds. `--lab` names the built Go lab,
which issues the Docker services' TLS fixture (`infraweave-lab tls issue`) and
hashes the platform's passwords. `--tags` narrows the definition's tags and
`--features` replaces its feature path. `down` retries cleanup from the run's journal after a
cancelled or failed cleanup.

`--artifacts` names the `worker-artifacts.json` that `worker-artifacts.yml`
publishes, and `--server-image` the `image` of the `server-image.json` that
`server-image.yml` publishes: a release's assets
(`gh release download v<version> --pattern '*.json'`), or the
`worker-artifacts` and `server-image` artifacts of a run on `main`
(`gh run download <run> --name worker-artifacts`). The batch pins them with
the checkout's `HEAD` commit, so the inputs files never change with a commit
or a publish.

`preflight` mutates nothing and prints the review. `run` repeats it in
the new deployment directory and stop before the platform or any cloud is
provisioned unless every selected cloud passes:

| Check | Fails when |
|---|---|
| Root | `test/terraform/cloud/workers/<cloud>/{cluster,deployment}`, or the platform cloud's `test/terraform/cloud/<cloud>`, lacks `versions.tf` or a committed `.terraform.lock.hcl` |
| Release | No `--artifacts` file, one that is not a schema 1 `worker-artifacts.json` with a 40-hex revision, `@sha256` images and a chart with its `oci://` source and digests, no `--server-image` pinned by `@sha256`, or a checkout whose `HEAD` cannot be read |
| Inputs | No `--inputs` file, a file readable by group or others, over 64 KiB, carrying private key text, naming another cloud, missing or malformed explicit identifiers, setting a coordinator variable, or requesting pool capacity above the bound |
| Credentials | The provider CLI's current identity is absent or resolves to another AWS account, Azure tenant/subscription or Google project number |
| Quota | Regional vCPU headroom (`ec2` quota `L-1216C47A`, `az vm list-usage` cores, the region's `CPUS` quota) is below the bound, or the EKS cluster quota is full in create mode |
| Cluster | An existing-mode cluster is unreadable or not `ACTIVE`, `Succeeded`/`Running` or `RUNNING` |

A missing cloud is a failure, never a skip; the review names every problem of
every cloud at once without account IDs.

### Inputs and stage interface

Each `--inputs CLOUD=/absolute/path` file is operator configuration that names
accounts but holds no credential:

```json
{"cloud": {"provider": "aws", "identifiers": {"account_id": "...", "region": "..."}},
 "platform": {"domain_name": "aws.infraweave-lab.weaveplatform.run", "route53_zone_id": "Z...",
              "...": "platform/<cloud> variables"},
 "cluster": {"...": "cluster/ stage variables"},
 "deployment": {"cluster": {"mode": "create", "name": "..."}, "pools": [{"capacity": 2}], "...": "deployment/ stage variables"}}
```

The platform cloud's file must have `platform`. Another cloud's file may
have one too, which the coordinator drops unread, so one file per cloud
serves both its single-cloud batch, where it hosts the platform, and
`workers-multicloud`, where it does not.

The identifiers name the landing zone's account, subscription or project.
They follow the [hosting contract's three-cloud mapping](../../../docs/implementation/worker-hosting-contracts.md#three-cloud-mapping-and-compatibility):
AWS `account_id`/`region`; Azure `tenant_id`/`subscription_id`/`location`/`resource_group_name`;
Google `project_id`/`project_number`/`location`. The controller adds three
variables to every stage and refuses inputs that set them: `ownership`
(`owner`, `batch`, an RFC 3339 `expires_at` from the TTL bound, and the
`io.infraweave.lab.*` labels), `cloud`, and for `deployment/` the validated
`cluster_stage` output, `server`, the platform's origin, `module_revision`,
the checkout's `HEAD` commit, and `artifacts`, the `--artifacts` file's
`revision`, `controller_image`, `bootstrap_image`, `runner_images` and
`chart`. It sets each Managed pool's `account` and `space` to the ID of the
account onboarding creates and that account's top space, and refuses a
Managed pool that sets either; Existing and Public pools keep their own. It
sets the platform stage's `ownership`, `operator_keys`, `idp`, `idp_image`
and `image`, the `--server-image`, and refuses inputs that set them. An
inputs file thus holds only what stays fixed: account identifiers, sizes and
names. Each stage root declares `backend "local" {}`;
the controller supplies an owner-private state path.

The `cluster/` stage outputs `cluster = {schema: 1, kind: "worker-cluster",
owner, batch, provider, id, name, endpoint, ca_certificate, owned, inventory}`.
`id` must be the provider ID of the explicit cluster (EKS ARN, AKS ARM ID or
`projects/<project>/locations/<location>/clusters/<name>`), `endpoint` a bare
HTTPS origin and `ca_certificate` its PEM trust anchor. The controller
completes a verified TLS handshake with that endpoint within the readiness
bound before the deployment stage runs. The `deployment/` stage outputs the
contract's `hosting` object; the controller requires its exact field set,
ownership and TTL, the inputs' cloud identifiers, the cluster stage's ID,
DNS-label names, `@sha256` artifacts with the pinned revision and controller
image, ULIDs on Existing/Public pools only,
capacity within the bound, owner-matching inventory and no private key text.
It then writes the deployment manifest's `workers` section with each selected
cloud exactly once and validates it before any scenario; the Go harness
checks each entry's owner and suite against the manifest's. Owned cloud resources carry `io.infraweave.lab.owner`; Google labels,
which admit no dots, carry `io_infraweave_lab_owner`.

### Platform and onboarding

Before any cloud's cluster, the controller generates the batch's platform
credentials into the private `clouds/<cloud>/platform/secrets.json`: an
operator key (a ULID and secret), a break-glass password, and the lab
identity provider's client secret and test user's password.
`infraweave-lab password hash` hashes the passwords from standard input:
`--scheme pbkdf2` the break-glass password, `--scheme bcrypt` the test user's.
The platform stage takes the operator key's SHA-256, the break-glass hash is
sent to the server, and Dex takes the bcrypt hash; no value reaches an
argument, the journal or the evidence. The stage outputs `platform`, whose
owner, batch, cloud, `public_url` and `idp.issuer` the controller checks, and
`inventory`, which joins the cloud's readback.

Once both discovery documents answer through verified TLS within the
readiness bound, `onboard.py` does what a customer does, through
`server.public_url` and the provider alone. The operator key creates the
organization `iwlab-<owner digest>` with its account `lab` and the
break-glass credential. The break-glass session configures the provider as
the organization's OIDC provider and starts its enabling sign-in. Dex's
password form signs in the test user, whose session becomes the provider's
admin login and claims the account, and in the account mints a
`worker-pool-controller` key and a `space-admin` key, bound to the
account's top space, into the private `onboarding/controller.json` and
`onboarding/admin.json`. Before the keys, it reads the account's ID from
`GET /id`, the read the worker controller makes with its key and compares
with each Managed pool's `spec.account`, and the top space's slug from
`GET /spaces`, and records both in the journal's onboarding record. Each step is
journaled before it can leave something behind. Every deployment's `server`
is the platform's origin, and setup puts the controller key in the
`management_credentials_ref` Secret. The manifest's `platform` section names
the origin, the run's own certificate authority as `caFile`, which the
acceptance suite trusts beside the system roots that verify the cloud's
public certificate, the organization, the account and, under `keyFiles`,
the admin key file the runner signs in with.

### Setup between the stages

An inputs file's optional `setup` section makes the coordinator create what
the deployment stage only names, once the cluster API passes its TLS check:
the namespace `deployment.namespace` names, labelled with the owner, when
`setup_owned` is true, or a read of the delegated one otherwise; the
`management_credentials_ref` Secret from the worker-pool-controller key
onboarding minted; a freshly generated P-256 `privateKey` for each Managed
pool's `credentials_ref`; and each Existing or Public pool's `token` and
`privateKey` from its `setup.pool_credentials` file. Every setup file must
be a private (0600) JSON file of at most 16 KiB.

```json
{"setup": {"pool_credentials": {"public": "/private/tmp/public-pool.json"}}}
```

kubectl reaches the cluster through a private kubeconfig that trusts only
the cluster stage's CA and asks the cloud's token command for a token on
each call: `aws eks get-token`, `gke-gcloud-auth-plugin` from the caller's
gcloud credentials, or on Azure kubelogin, which mints an Entra ID token
from the Azure CLI's sign-in (AKS clusters have no local account). In the
workflow, `AAD_LOGIN_METHOD=workloadidentity` makes kubelogin mint each
token from a fresh GitHub OIDC token instead, since the CLI's sign-in
cannot reach a new audience minutes after it is made. Secret documents go to `kubectl apply` on standard input,
so no value reaches a command line, the journal or the evidence. Cleanup
removes them after the deployment stage and before the cluster stage: the
whole setup-owned namespace, or only the Secrets it created in a delegated
one, reading each back as absent. An unverified removal keeps the cluster
for a retry from the same journal.

### Parallel apply and cleanup

The runner's Docker services, `test/terraform/dockerservices` applied under
`platform/`, come first, then the cloud platform and its
onboarding, then up to `parallelism` clouds apply `cluster/` and
`deployment/` at once. Each stage has its own private
directory, `TF_DATA_DIR`, state, variables, plan and log under
`clouds/<cloud>/<stage>`, and Terraform runs without verbose logging. A
failing cloud lets the others finish their in-flight apply; interruption
terminates every owned Terraform process group first. The journal records
`applying` before each apply, so cleanup reads back a partially applied cloud.

Cleanup runs per cloud in parallel, independently of the platform and of every
other cloud's failure. It destroys `deployment/` before `cluster/` and never
destroys a cluster whose deployment failed to destroy. Once every cloud's
pools are gone, the operator key deletes the organization, and with it every
key and session, and reads its absence back; the platform stage is destroyed
even when that fails, since the organization lives in its database, but the
batch fails and keeps the secrets for a retry. The platform cloud is read
back last. Before destroy it
refuses a state whose managed resource tags or recorded variables name another
owner. Absence then needs both empty state and cloud readback: an owner tag or
label search (`resourcegroupstaggingapi get-resources`, `az resource list` and
`az group list`, `gcloud asset search-all-resources`) and the exact owned
cluster lookup, retried within the cleanup bound. Google networks,
subnetworks, routers and node pools take no labels, so each owned one is
described by its recorded resource ID until it is gone. A denied, timed-out or
missing CLI is `unknown`, never absent. `cleanup.json` names every recorded
inventory entry with its outcome; borrowed entries are listed as `borrowed`.
Only verified absence removes plans, state backups and variables, so a
repeated `down` reads the empty state and the cloud again without them. A failed
cleanup keeps the journal for a retry from the same directory.

`evidence/` receives `review.json`, `cleanup.json`, `result.json` and, after a
failure, each stage's Terraform log, with private keys removed and account,
tenant, subscription and project identifiers replaced by their names. The
journal, `acceptance.json`, state, plans and inputs stay private.

While a batch runs, the coordinator prints one timestamped line per step on
standard error:
- preflight;
- the platform apply and its readiness;
- each onboarding request, by step name;
- each cloud's cluster, setup and deployment, with durations;
- each cleanup stage, offboarding and the readback outcome.

During a long Terraform run, it prints a heartbeat every five minutes naming the
resource Terraform last reported. A failed Terraform command puts Terraform's
error in the batch's error and prints the redacted log around it in a
collapsible group.

After a failed provision, and again after a failed cleanup, the coordinator
reads each cluster whose setup ran. It publishes the result as
`evidence/<cloud>-kubernetes-provision.log` or `-cleanup.log`:
- nodes, workloads, WorkerPool and Worker resources, events and pod
  descriptions;
- each pod's current and previous logs;
- Helm release records and Secret names, listed but never read;
- the namespace's phase, finalizers and conditions, and everything it still
  holds.

The coordinator also prints a summary: the workloads, the pools'
conditions, the latest events and each controller Pod's last 40 log lines.
That way the job log explains a pool that never became ready, even if the run
is cancelled before its evidence uploads. While a namespace is being deleted,
the coordinator reports what still holds it once a minute. A namespace that
cannot be deleted within the cleanup bound names its blockers, from its status
conditions. No value, request body or account identifier reaches these lines.

### Credentials and CI

Locally the provider CLIs' own sign-in supplies credentials: `aws sso login`
or a short-lived profile, `az login`, `gcloud auth login` with
`gcloud auth application-default login` for Terraform. The identity must be
allowed to read quotas, the tagging/resource/asset search and the cluster
APIs, and to apply the roots. Azure batches also need kubelogin on `PATH`;
the workflow installs the release and checksum `.github/kubelogin-version`
pins.

`.github/workflows/managed-cloud-workers.yml` runs one batch on main when a
maintainer dispatches it, in the `workers-cloud` environment, whose required
reviewers approve the billable run and whose branch rule admits only main.
GitHub's OIDC token is federated to each cloud. The environment's secrets are
`WORKERS_AWS_ROLE`, `WORKERS_AWS_REGION`, `WORKERS_AZURE_CLIENT_ID`,
`WORKERS_AZURE_TENANT_ID`, `WORKERS_AZURE_SUBSCRIPTION_ID`,
`WORKERS_GOOGLE_WORKLOAD_IDENTITY_PROVIDER`, `WORKERS_GOOGLE_SERVICE_ACCOUNT`
and one `WORKERS_<CLOUD>_INPUTS` inputs file per cloud, each with its
`platform` section. No secret changes with a commit or a publish:
the workflow downloads the `worker-artifacts` and `server-image` artifacts
of the `worker-artifacts.yml` and `server-image.yml` runs of the dispatched
commit, or of their latest successful runs on `main` when it has none, and
passes them as `--artifacts` and `--server-image`. The AWS role must
allow four-hour sessions. The `workers-identity` roots of
[the cloud labs](../cloud/README.md) provision these identities and map
their outputs to the secrets. A selected cloud without its secrets fails
preflight. Only `evidence/` is uploaded.

### Scope

The required Linux lab job runs `test_cloudlab.py` with the real pinned
Terraform: fixture `cluster/` and `deployment/` roots built from
`terraform_data` go through actual init, plan, apply, output, destroy and
state readback, against a real TLS listener and recorded provider CLI answers.
A fixture platform root and a recorded onboarding stand in for the cloud
platform; `test_onboard.py` drives `onboard.py` against real HTTPS listeners
playing the server and Dex. They prove a passing three-cloud batch on one
platform with redacted evidence and repeated cleanup; deployments pointed at
the platform with the minted key, the onboarded account and space, and this
run's revision, worker artifacts and server image; a failed onboarding or offboarding still
destroying the platform; one cloud's failed apply still cleaning all three; a hosting
manifest mismatch and an untrusted cluster API failing before any scenario;
a foreign journal refused before destroy; unknown or remaining cloud resources,
unlabelled Google ones included, never reported absent; interruption stopping owned Terraform; and an existing
directory never adopted. They are controller evidence, not cloud evidence.
Each `test/terraform/cloud/workers/<cloud>` root ships with its cloud's
delivery: `aws`, `azure` and `google`.
