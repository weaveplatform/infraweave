# infraweave acceptance deployments

The lab deploys what an acceptance suite runs against. Terraform provisions
real PostgreSQL, RustFS object storage and TLS Gitea, plus a private network
and three owned data volumes, and for the `kubernetes` suite a k3s cluster
beside them. The same covered application, server replicas, launchers,
workers, OPA/Rego programs and Gherkin assertions exercise them. Nothing
substitutes an API fake for these services.

The application under test is built from the current checkout. Runner images
supply the infrastructure tools; application/worker executables remain separate
current-source artifacts. The [target architecture](../../docs/diagrams/test/architecture-matrix.drawio.svg)
shows every entry point, trigger, platform and target.

`infraweave-lab` (`tools/infraweave-lab`) provisions and runs the suites that
run on the runner; [its design](../../docs/testing/infraweave-lab.md)
documents every command and flag.

## Run a suite

Use the official Terraform release pinned by `test/deps/tools.go` and a
reachable Docker daemon. The [`local-docker-services`](local-docker-services/main.tf)
root holds the services; its provider is pinned to `kreuzwerker/docker` 4.7.0
with checksums for local ARM64 and both Linux architectures. Service images
come from the same immutable pins as ordinary acceptance. These suites use the
runner's Docker and create no cloud resources.

```sh
GOWORK=off go run ./tools/infraweave-lab run --hosting-environment local-machine --capability-profile policy-workflows \
  --fips --directory /private/tmp/new-policies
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
| `policies` | `dockerservices` | `@policy-workflows` across partitions: real Rego V0/V1, approvals, warnings, flags, isolation and limits |
| `kubernetes` | `kubecluster` | the `kubernetes-worker-execution` placement tag group: real owned k3s API/node/namespace, the worker CRDs, replicated `infraweave worker-controller` processes reconciling pools against two servers, and runs executed in Pods |
| `vcs` | `vcs` | the `vcs-provider-integration` placement tag group against repositories on one VCS provider, which `--provider` names: its sources, webhooks and feedback features, each on a Docker services deployment of its own |
| `workers-aws`, `workers-azure`, `workers-google` | `aws`, `azure`, `google` | the `cross-cloud-workers` placement tag group with the platform in the cloud the suite names and every cloud's committed `test/terraform/cloud/workers/<cloud>` root attached concurrently under one owner and one control plane |

`infraweave-lab` refuses the managed cloud platforms, which have no runnable
entry point. `--platform dockerservices` runs a `containers` suite, such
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
| `vcs` | `publicUrl`, `webhookListen`, `hookJournals`, `terraformRoot`, `terraformData`, `terraformVariables`, and for GitHub `github.ready` and `github.parkedUrl` | `vcs` suites, which the `vcs` platform prepares for each feature's deployment |
| `workers` | per cloud: provider, owner, suite, cluster ID, namespace and its UID, pool names | managed cloud suites |
| `platform` | provider, public URL, `caFile`, the certificate authority the URL is verified against beside the system roots, organization, account, and `keyFiles`, each tenant's private API key file | managed cloud suites |

Decoding is strict: an unknown key in any section, another schema, an owner
outside `iw-lab-*`, a suite ID no capability profile in `test/lab/hosting-environments` defines,
or a section missing from or added to what the suite's platform deploys fails
the first scenario with a message naming the section. Secrets appear only as
paths to owner-only files. The shared fixtures in `test/lab/deployment/testdata/` are
the shape these writers' tests produce for a services, Kubernetes, VCS and
managed cloud run, and the Go tests decode them, so neither side changes alone.

`.github/workflows/vcs-provider-integration.yml` runs `infraweave-lab run --hosting-environment local-machine --capability-profile
vcs-provider-integration --version-control-provider <provider>` once for each provider: the `vcs` platform applies the
provider's repository and hook root and runs each source, webhook and
feedback feature on a new deployment. The protected `hosted-vcs-providers` environment,
its main-only rule and a stable concurrency key keep two runs from sharing
a GitHub App.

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
GOWORK=off go run ./tools/infraweave-lab run --hosting-environment local-machine --capability-profile kubernetes-worker-execution \
  --fips --directory /private/tmp/new-kubernetes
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
`@kubernetes-worker-execution` cases require this explicitly provisioned cluster. The three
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
