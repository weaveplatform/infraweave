# 0016: Testing and acceptance against real dependencies

Status: Accepted

## Context

infraweave's claim is behavioural parity with Spacelift behind its own REST
API. Three kinds of evidence back that claim, and each needs a test that
can fail:

- **The served API matches the reference.** The specification reference
  is a parity oracle for operation coverage, shapes and client contracts
  ([01 section 12](../reference/01-spacelift-landscape.md#12-the-specification-reference-as-parity-oracle)).
  Two features already check the reference and the served bundle
  (`test/acceptance/features/api/reference_spec.feature`,
  `api/bundle.feature`).
- **The behaviour matches Spacelift.** Runs, policies, state, VCS
  feedback and event delivery are behaviours, not shapes. They only show
  against real PostgreSQL, real object storage, a real launcher and a real
  Terraform or OpenTofu binary.
- **The clients work.** infraweave's own Terraform provider and CLI
  replace Spacelift's (decision [0001](0001-rest-first-spacelift-surface.md)),
  and `terraform-schema.json` is the oracle for the provider
  ([05 section 7](../reference/05-terraform-provider.md#7-later-provider-parity-in-deployci)).

The template's gate applies: merged coverage of at least 95% in total and
90% per package across unit runs on three operating systems and the
acceptance runs, blocking lint, and acceptance against real dependencies in
Docker. GitHub's macOS runners have no Docker daemon, and its Windows
runners run Windows containers only, so neither can start the Linux
containers acceptance needs. Report 26
gives each capability an availability state
([26 section 1.2](../reference/26-scope-and-tiers.md#12-availability-states));
`implemented` needs a definition a test can decide.

## Decision

### The testing decisions

The maintainer's testing decisions, each restated as the rule it sets.
The sections below apply them; a section cites a decision by its label.

| Decision | Rule |
|---|---|
| D-A | A failed `Quality gate` blocks a merge by practice, with no exceptions. A red `main` is fixed before anything else merges. Pull requests merge by squash only. |
| D-L | There is no merge queue. `main` has no ruleset, and the maintainer keeps it off: GitHub requires no check, no up-to-date branch and no merge method, and merges follow the `Quality gate` check by practice. A pull request's run is the only gating run. A push to `main` publishes the landed run's read map, coverage baseline and Go caches, and checks the read map; when no passing pull-request run tested the pushed tree, it runs the whole gate on the pushed commit, on GitHub's runners, and publishes that run's record, so `main` always has a record of its own tree. |
| D-P | Nothing reruns unchanged code on a schedule. A confirmed selection miss is fixed in the selector's code; it adds no rerun. The nightly keeps only what pull requests never run (the version control providers, the newest tool releases and postgres-next), each only when something it covers changed. What a scheduled run of a capability profile covers is derived from its capability profile file, never listed by hand: its files, its Terraform roots and their local modules, the feature files it runs, what its test binaries, its provisioned test infrastructure and the binaries it runs link, and what `main` recorded its test binaries reading. Its last pass is a run on `main`; a run from another branch never is. |
| D-K | Every CI job that runs a test restores Go's build and test cache from `main`, and a job that only builds a tool restores the smaller tools cache `main` publishes; `go test` skips any package whose code, files read and environment are unchanged. `infraweave-lab plan` covers what the cache cannot see: gherkin feature scenarios, platform capability profiles, images and FIPS. It also decides whether each Go job runs at all. A Go job none of whose inputs changed is skipped, and `main`'s baseline, maps and cache stand in for it. A run that runs only the packages reading a changed file publishes no Go cache. |
| D-M | The coverage gate (95% in total, 90% per package) runs on every pull request whose run records coverage. It merges the coverage of what the run ran with `main`'s baseline for everything it skipped. A run that records no coverage leaves `main`'s baseline unchanged: the commit it lands as takes its first parent's. |
| D-N | The FIPS shards run only when a change touches `go.mod` or `go.sum`, a package that imports a cryptographic package, or the build flags. |
| D-O | The Windows and macOS unit jobs run the same packages as Linux, each on its own system's cache from `main`. A change that only matches recorded reads runs the reading packages on Linux alone. |
| D-R | The server and worker images are built with `-cover`. Each provisioned test infrastructure copies `GOCOVERDIR` out of its containers and pods before Down. `deployed-server-journeys` on `local-machine` feeds a pull request's gate; the cloud hosting environments' runs and `vcs-provider-integration`'s nightly run feed `main`'s baseline when they run. |
| D-E | One harness path per target. `TestAccFeatures` serves provisioned test infrastructure `local-testcontainers` only and refuses `INFRAWEAVE_LAB_MANIFEST`; every run against a deployment manifest goes through `TestE2EFeatures`. `infraweave-lab` is the only acceptance entry point, and `make accept` calls `infraweave-lab run`. |
| D-G | Dex is used only by onboarding: it signs the test user in to create the organization and the account, as a customer would. Gherkin feature scenarios on a deployed target authenticate with tenant key files only. Dex is a container in the `test/terraform/local-docker-services` root. |
| D-Y | Dex runs beside the server it signs in to: on the runner for a local deployment, and in the hosting cloud, from the hosting root, for a cloud deployment. Its issuer is an address the root knows before Dex starts, on the platform's own certificate or the cloud's. A public tunnel to a Dex on the runner is not used: a new tunnel's name can take over twenty minutes to appear in public DNS. |
| D-H | Gherkin feature scenarios create everything in the run space, `{space}`: the run space the manifest names on a deployed target, the top space on a process target. |
| D-J | "Lab" names only the `infraweave-lab` tool and its data under `test/lab`. A run proves one platform capability profile on one platform hosting environment (`local-machine`, `aws`, `azure` or `gcp`); "platform" names only the infraweave under test. What `infraweave-lab` stands up before tests is the provisioned test infrastructure: `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers`, `hosted-chat-services`, `managed-cloud-platform` or `bootstrapped-cloud-resources`. Capability profile files live in `test/lab/hosting-environments/<hosting-environment>/<capability-profile>.yaml`. The cloud roots live in `test/terraform/cloud`, the Docker services root in `test/terraform/local-docker-services`, the version control providers' roots in `test/terraform/hosted-vcs-providers`, and the version control providers' workflow is `vcs-provider-integration.yml`. `hosted-chat-services` has no Terraform root of its own: the chat service's app and channel are made once by a maintainer, and the chat services' workflow is `chat-service-integration.yml`. The cloud ID is `gcp` everywhere; `google` appears only where Terraform's provider name requires it. | <!-- vocabulary:allow -->
| D-X | `test/deps` only starts dependencies. The deployment manifest's type and validation, the Kubernetes namespace rule, owner-label verification and the worker-hosting schema are in the public package `test/lab/deployment`. `test/deps` does not import `test/lab/capabilityprofile`. |
| D-U | Imports point one way: `internal/devtools/lab` may import `test/...`, and no package under `test/` imports `internal/devtools`. The GitHub App client is `test/lab/githubapp`. Lint enforces both. |
| D-T | A migration ticket closes only when CI runs the new path and the same pull request deletes the old path and any parity job; every acceptance criterion is ticked with a link to the CI job that proves it; the `Quality gate` check is green on the merged commit; and the documentation, diagrams and ticket text match the code. |
| D-Z | The cloud hosting environments' platform capability profiles (`object-storage-drivers`, `key-encryption-keys`, `deployed-server-journeys`, `cross-cloud-workers`, `cloud-credential-federation`, `vcs-provider-integration` on `aws`, `azure` and `gcp`) run weekly, approved once per run, and are skipped when nothing they cover changed since their last pass. Before each release and on dispatch they always run. A maintainer dispatches them on `main` before a release; each run posts the commit status `cloud/<hosting-environment>/<capability-profile>` on the commit it tested, only for a whole, un-narrowed capability profile whose deployment was cleaned up (a narrowed run posts none), and a scheduled run takes a capability profile's last pass from that status, and release-please's pull request merges only when its base carries `success` for every one of them. |
| D-AA | `-shuffle` and `-count=1` run only in local full runs (`make test ALL=1`, `make gate`). CI never shuffles, so Go's test cache stays on. |
| D-AB | The stress run stays: weekly and on dispatch, with no approval, skipped when nothing it covers changed since its last pass. |
| D-C | The version control provider and cloud cut-overs start only after the local cut-over has landed and `main` is green. |
| D1 | Anything the plan cannot attribute selects everything. |
| D4 | One selector, `infraweave-lab plan`, prints one plan with a reason for each entry. CI and developers use the same command. |
| D5 | After a merge, `main` runs release-please and publishing, and no test. |
| D6 | There is no documentation rule: a non-Go file selects what reads it. The repository-wide documentation and naming assertions run once, in the docs check, on every pull request, and record no reads. A release pull request changes only `CHANGELOG.md` and `.release-please-manifest.json`, neither a test input, so it runs the plan, the docs check and the gate: publishing stamps the release's version into the worker chart when it packages it, so release-please leaves the chart alone. |
| D7 | `deployed-server-journeys` on `local-machine` runs on the pull requests the plan selects it for. The cloud hosting environments' platform capability profiles run on D-Z's cadence. |
| D8 | A missing prerequisite fails a platform capability profile, with two exceptions: a version control provider that its capability profile file declares optional, of which `bitbucket-data-center` is the only one, and a chat service whose licence is missing or has ended. Such a run is reported as skipped, never as passed, and posts no commit status. |
| D9 | Tests read repository files only through `internal/platform/testkit/repofiles`, which records each read for the read map. |
| D10 | Selection has no report-only period. Every confirmed miss is a selector bug. |
| D11 | The unit tests run on Linux, macOS and Windows. |
| D13 | Product gherkin feature scenarios are selected by parallel job partition: a changed feature file selects the parallel job partitions that place it; a change the features' test binary or a shipped binary under `cmd/` links or the features' test binary read selects every one. A selected parallel job partition runs whole, and one with nothing selected does not start. |
| D14 | Platform capability profiles, with their parallel job partitions, are strict YAML files in `test/lab/hosting-environments/<hosting-environment>/`, beside the Gherkin placement file `test/lab/hosting-environments/gherkin-placement.yaml`, read by `infraweave-lab` and the harness through the public package `test/lab/capabilityprofile`. |
| D15 | The one-time cloud roots keep remote, versioned, locked state in the AWS management account, and `infraweave-lab bootstrap <root>` applies them. They stand: no run creates or deletes an account, zone, bucket or key. Each cloud hosting environment's run keeps its roots' state and its cleanup journal in the same bucket under `runs/`, reached only through a run-state role confined to that prefix, and deletes them once owner readback finds nothing left. |
| D16 | The deployed-target gherkin feature scenarios on each cloud (`deployed-server-journeys`) come first; the product proofs (the worker grant, federation) build on them. Every cloud platform hosting environment proves its own deployment with worker pools on all three worker pool clouds, whichever cloud hosts it: `cross-cloud-workers` proves execution on every pool, and `cloud-credential-federation` proves every credential issuing path from every worker pool cloud into every run deploys into cloud. |
| D17 | The plan diffs a pull request's head against its merge-base with `main`, using the read map of the merge-base's record: the maps and baseline a run on `main` published for it, or, before that publish finishes, those of the landed pull request's run that tested its tree. A merge-base no run recorded moves the diff's start to the nearest recorded first parent, and the plan names the merge-base. The run-everything list is closed. Build-tagged and OS-suffixed files count as their package. |
| D19 | The real-cloud object store and KEK tests are the platform capability profiles `object-storage-drivers` and `key-encryption-keys` of each cloud platform hosting environment. |
| D20 | This record is amended in place. |
| D21 | Locally, `make test` and `make accept` run the plan for the working tree against `origin/main`; `ALL=1` runs everything, and `make gate` always does. |
| D22 | All test tooling is Go; Python baked into images stays. |
| D23 | Every job's summary records its queue and run times. Larger runners are a separate decision. |
| D26 | `docs/testing/` is the source of truth for each platform capability profile's trigger, prerequisites, entry point and pass, skip and fail rules. |
| D27 | A go test function's test dependency kind is its name's prefix, set by what it needs (below). |

### Test taxonomy

One term has one meaning, and the [glossary](../../../GLOSSARY.md#testing)
defines each. The terms are long on purpose: a single word on its own is
not used where a row of this table applies.

| Term | Meaning | Values |
|---|---|---|
| **test dependency kind** | What a go test function needs, read from its name prefix | `TestUnit` needs nothing. `TestAcc` needs Docker on the machine. `TestE2E` needs provisioned or live infrastructure, and fails when a prerequisite is missing; it never skips. |
| **platform hosting environment** | Where the infraweave under test is hosted | `local-machine`, `aws`, `azure`, `gcp` |
| **platform capability profile** | One capability proven on a platform hosting environment: one YAML file, one page under `docs/testing/`, one result | the catalogue below |
| **worker pool cloud** | The cloud a worker pool's cluster runs in | `aws`, `azure`, `gcp` |
| **version control provider** | The provider under test | `github`, `gitlab`, `bitbucket-cloud`, `bitbucket-data-center`, `azure-devops` |
| **chat service** | The chat service a run posts to and reads back | `slack`, `teams` |
| **credential issuing path** | Whose identity the cloud trusts | `infraweave-issued-oidc-token`, `server-assumed-cloud-role`, `worker-assumed-cloud-role` |
| **run deploys into cloud** | The cloud whose role a run ends up holding | `aws`, `azure`, `gcp` |
| **provisioned test infrastructure** | What `infraweave-lab` stands up before the tests start | `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers`, `hosted-chat-services`, `managed-cloud-platform`, `bootstrapped-cloud-resources` |
| **run trigger cadence** | What started a run | `developer-machine`, `pull-request`, `main-publish`, `nightly-if-changed`, `weekly-if-changed`, `pre-release`, `manual-dispatch` |
| **parallel job partition** | A split of one platform capability profile across CI jobs; it has no meaning outside CI | the eight parallel job partitions of `product-feature-acceptance` |
| **lab** | The tool `infraweave-lab` and its data under `test/lab`; nothing else | | <!-- vocabulary:allow -->

"Platform" means only the infraweave under test. One `Scenario:` or
`Example:` block of a feature file, or one row of a `Scenario Outline`, is
a gherkin feature scenario; one top-level `Test…` function of a
`_test.go` file is a go test function.

These phrases are retired:

| Retired | Write instead |
|---|---|
| capability scenario, platform capability scenario, platform scenario | platform capability profile (first use in a section), capability profile (later uses) | <!-- vocabulary:allow -->
| test scenario, gherkin test scenario, bare "scenario" | gherkin feature scenario | <!-- vocabulary:allow -->
| suite, lab suite, batch, cell, case (for what a run proves) | platform capability profile | <!-- vocabulary:allow -->
| case, test (for one Gherkin block) | gherkin feature scenario | <!-- vocabulary:allow -->
| test, case, suite (for one Go function) | go test function | <!-- vocabulary:allow -->

Gherkin's keywords `Scenario:`, `Scenario Outline:` and `Example:`, and
godog's identifiers (`ScenarioContext`, `godog.Scenario`), are other
people's words and are not retired. The `@case:` Gherkin tags keep their
spelling.

`make docs-check` holds to this taxonomy the documents that teach it
(`docs/testing`, this record, the definition of done, the FIPS CI budgets
and the glossary's Testing section) and the gherkin feature tags, and holds
the product surface to the cloud ID `gcp`. It does not read
`infraweave-lab`'s code, `test/lab`, `test/terraform`, the workflows, the
Makefile or the test diagrams: the retired words left there are other
systems' strings or `infraweave-lab`'s own behaviour, which a rename would
break.

The catalogue of platform capability profiles:

| Hosting environment | Platform capability profile | Provisioned test infrastructure | Run trigger cadence |
|---|---|---|---|
| (none) | Go unit tests through `make test` | none | pull-request |
| local-machine | `go-acceptance-packages` | local-testcontainers | pull-request |
| local-machine | `product-feature-acceptance` (parallel job partitions `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`, `runs`, `integrations`, `identity`, `core`) | local-testcontainers | pull-request |
| local-machine | `policy-workflows` | local-docker-services | pull-request |
| local-machine | `kubernetes-worker-execution` | local-k3s-cluster | pull-request |
| local-machine | `deployed-server-journeys` | local-docker-services and the pull request's `-cover` server image | pull-request |
| local-machine | `scim-protocol-compliance` | local-testcontainers | pull-request |
| local-machine | `vcs-provider-integration` (five version control providers; `bitbucket-data-center` optional) | hosted-vcs-providers | nightly-if-changed |
| local-machine | `chat-service-integration` (`slack`, `teams`) | hosted-chat-services | nightly-if-changed |
| aws, azure, gcp | `object-storage-drivers` | bootstrapped-cloud-resources | weekly-if-changed |
| aws, azure, gcp | `key-encryption-keys` | bootstrapped-cloud-resources | weekly-if-changed |
| aws, azure, gcp | `deployed-server-journeys` | managed-cloud-platform | weekly-if-changed |
| aws, azure, gcp | `cross-cloud-workers` (three worker pool clouds at once) | managed-cloud-platform | weekly-if-changed |
| aws, azure, gcp | `cloud-credential-federation` | managed-cloud-platform | weekly-if-changed |
| aws, azure, gcp | `vcs-provider-integration` (`github`, `gitlab`, `bitbucket-cloud`, `azure-devops`) | managed-cloud-platform | weekly-if-changed |

Three scheduled runs run part of a capability profile in a way no pull request does, and the profile's file declares each: `postgresNext` the next-PostgreSQL run and `stress` the stress run (jobs postgres-next and stress of nightly.yml), and `vendorsUpstream` the release index run (vendors-upstream.yml).

A run, its file and its CI job are named by the same two terms:

```text
command  infraweave-lab run --hosting-environment <hosting-environment> [--capability-profile <capability-profile>]
file     test/lab/hosting-environments/<hosting-environment>/<capability-profile>.yaml
job      <hosting-environment> · <capability-profile>[ · <dimension>=<value>]
```

### Test dependency kinds

A go test function's test dependency kind is what it needs to run (D27):

| Kind | Name | Needs | Runs on | On a pull request |
|---|---|---|---|---|
| Unit | `TestUnit<Name>` | nothing outside the test process | ubuntu, macOS and Windows | every package, on Go's test cache from `main`, which skips a package whose inputs are unchanged, when Go code changed; the packages that read a changed file, on ubuntu, when nothing else did (D-O); the repository-wide `TestUnitRepository<Name>` tests in the docs check (D6) |
| Acceptance | `TestAcc<Name>` | only Docker on the runner: containers through testcontainers-go, the binary built from the checkout, and emulators | ubuntu only | native packages as unit packages are, on the cache; `TestAccFeatures`, on `local-testcontainers`, per parallel job partition the plan selects |
| End-to-end | `TestE2E<Name>` | infrastructure `infraweave-lab` provisions, or a live service | ubuntu only | only a platform capability profile whose provisioned test infrastructure runs entirely on the runner, when the plan selects it |

The kind belongs to the go test function, not the package. A guard go
test function, `TestUnitRepositoryTestNames`, parses every `_test.go` file and fails
on a top-level `Test` function that is not `TestUnit…`, `TestAcc…` or
`TestE2E…`, so `make test` can select `-run '^TestUnit'`, `make accept`
`-run '^TestAcc'` and an end-to-end platform capability profile
`-run '^TestE2E'`.

- **Unit.** A unit test starts nothing: no Docker, no network, no
  subprocess it did not build in the test. It never skips for a missing
  dependency.
- **Native acceptance.** A `TestAcc` go test function beside the code,
  such as a contract test or `TestAccCaptures`.
  `infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages`
  runs every one as the one platform capability profile that runs Go
  packages, on the cache, so Go runs only the packages whose inputs
  changed.
- **Feature acceptance.** `TestAccFeatures` runs the godog features for
  platform capability profiles on `local-testcontainers` only, against
  the process target, and the plan selects it per
  parallel job partition. It
  refuses to start when `INFRAWEAVE_LAB_MANIFEST` is set (D-E). Each
  capability profile file declares its provisioned test infrastructure
  and Terraform roots.
- **End-to-end.** A `TestE2E` go test function runs against provisioned
  test infrastructure, or a live service. It fails, and never skips,
  when a prerequisite is missing; a version control provider its
  capability profile file declares optional is reported as skipped,
  never as passed (D8). Every platform capability profile on provisioned
  test infrastructure other than `local-testcontainers`
  (`local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers`,
  `hosted-chat-services` and `managed-cloud-platform`) runs the same feature files through
  `TestE2EFeatures`, whether its server is a process from the build or
  a deployed image; the capability profiles on
  `bootstrapped-cloud-resources` run the real-cloud tests named below.
  Where a capability profile runs depends on its
  provisioned test infrastructure:
  - one that runs entirely on the runner (`local-docker-services`, which
    `deployed-server-journeys` on `local-machine` also uses, or
    `local-k3s-cluster`) runs on a pull request when the plan selects
    it;
  - one that needs outside infrastructure (managed clouds, live version
    control providers or chat services, real buckets and keys) never runs
    on a pull request. `vcs-provider-integration` and
    `chat-service-integration` on `local-machine` run nightly when
    something they cover changed; the cloud hosting environments'
    capability profiles, `object-storage-drivers` and
    `key-encryption-keys` among them, run weekly, approved once per run,
    when something they cover changed, and always before each release
    and on dispatch (D-Z).

  The end-to-end go test functions are `TestE2E<Provider>SourceContract`,
  each version control provider's source contract; the real-cloud object
  store, KEK and signer tests (`TestE2ES3Cloud`, `TestE2EGCSCloud`,
  `TestE2EAzureBlobCloud` and the `TestE2E…Live` KEK and signer tests);
  and `TestE2EFeatures`, which runs the feature files for every platform
  capability profile not on `local-testcontainers`.

### Unit tests

- Standard library plus `go-cmp`; no assertion library. Table-driven, with
  hand-written fakes behind narrow interfaces.
- Always `-race`, and otherwise only the flags Go's test cache accepts
  (`-run`, `-coverprofile`, `-timeout`, `-v`): `-count=1` and `-shuffle`
  turn the cache off for the whole run (D-K). Only the local full runs,
  `make test ALL=1` and `make gate`, add `-count=1 -shuffle=on`, so a
  full run still shows a test that depends on order; CI never shuffles
  (D-AA).
- Time comes from an injected clock (`internal/clock`, indicative; decision
  0004 owns placement). Code that waits uses `testing/synctest`, so timers,
  backoff and lease expiry run in virtual time.
- HTTP fakes of external APIs are chi routers, per the repository rule:
  GitHub, GitLab, Bitbucket Cloud and Data Center, Azure DevOps, Slack,
  Teams, cloud STS endpoints and AI model providers each get a fake in a
  `…fake` package beside their client, with fault modes (5xx, timeout,
  malformed body, slow body, rate-limit response) selectable per request.
  The GitHub fake also serves GitHub's OAuth authorize and token routes and
  its user, e-mail, team and organization membership reads, for the GitHub
  OAuth sign-in (decision 0006).
- Security-key ceremonies use `github.com/descope/virtualwebauthn` as the
  authenticator, in unit tests and in acceptance steps that act as the
  browser; the console's journeys use Chrome's virtual authenticator
  through Playwright. Both sign with P-256 or RSA-2048 under SHA-256, so
  they run in the certified FIPS mode.
- A SCIM compliance run with `scim2-tester` against a subprocess server is
  the `scim-protocol-compliance` capability profile, a job of the quality
  gate the plan selects like any capability profile that runs
  gherkin feature scenarios; `scim2-cli` runs from a container image
  pinned by digest, and `auth/scim.feature` carries the request sequences
  of Entra ID and Okta that must pass.
- SQL is not mocked. Code that talks to PostgreSQL or object storage keeps
  its decision logic in plain functions with unit tests, and its queries
  are covered by the contract tests below.

### Contract tests

Each storage interface has a contract package that any implementation must
pass:

| Contract test package | Implementations it runs against | Kind |
|---|---|---|
| The `pg` store tests, on `internal/platform/sql/sqltest` | PostgreSQL at the version floor decision 0005 sets (blocking), and at the next major (reported, not blocking) | `TestAcc` |
| `internal/platform/objectstore/objectstoretest` | Every object store driver of decision 0005: `s3` on RustFS, `gcs` on fake-gcs-server, `azureblob` on Azurite, and `fs` on local disk; all blocking | `TestAcc` for the three emulators, `TestUnit` for local disk |
| `internal/queue/queuetest` | the work queue of decision 0011 on PostgreSQL | `TestAcc` |
| `internal/platform/crypt/kek/kektest` | Every KEK provider of decision 0013: `vault` on Vault, `awskms` on [moto](https://github.com/getmoto/moto)'s KMS (Apache-2.0), both blocking; `gcpkms` and `azurekv` on recorded HTTP fixtures, served by a chi server that matches each request; `local` in process | `TestAcc` for the two emulators, `TestUnit` for the rest |

Each go test function or subtest that uses PostgreSQL gets its own
database, created with `CREATE DATABASE … TEMPLATE iw_template` from a
template the contract tests migrate once per container, so they run in
parallel without sharing rows.

**The object store contract against emulators.** The contract tests cover
decision 0005's contract: put, get, head, delete, multipart, checksums, signed URLs
and lifecycle. The emulators cover most of it; what one cannot show runs
against the real service in the `object-storage-drivers` platform capability
profile of each cloud platform hosting environment (below). Capabilities are
as each project documents them at RustFS 1.0.4, fake-gcs-server 1.56.1 and
Azurite 3.37.0:

| Emulator (licence) | Driver | What it supports that the contract needs | Gaps |
|---|---|---|---|
| [RustFS](https://github.com/rustfs/rustfs) (Apache-2.0; 1.0.0 released 2026-09-16) | `s3` | Object put, get, head and delete; multipart create, upload, complete and abort; presigned `GET` and `PUT`; SHA-256 checksum validation on `PutObject` and on multipart uploads; each checked by its s3-tests lane ([S3 compatibility matrix](https://github.com/rustfs/rustfs/blob/main/docs/architecture/s3-compatibility-matrix.md)) | Checksums on POST-form uploads do not yet pass, which infraweave does not use. AWS KMS server-side encryption and EKS Pod Identity credentials exist only on AWS |
| [fake-gcs-server](https://github.com/fsouza/fake-gcs-server) (BSD-2-Clause) | `gcs` | Media, multipart and resumable uploads, compose, delete, and verification of a declared MD5 or CRC32C (`fakestorage/upload.go`) | It accepts signed URLs without validating their signature, expiry, method or signed `Content-Length` ([README](https://github.com/fsouza/fake-gcs-server#using-with-signed-urls)), so the expired, altered, other-method and oversized URL checks run only against GCS. It has no IAM `signBlob`, so in CI the driver signs with a test service-account key, and the keyless path runs only against GCS |
| [Azurite](https://github.com/Azure/Azurite) (MIT) | `azureblob` | Block blobs with Put Block and Put Block List, account and service SAS, CRC-64 transactional checksums, and OAuth bearer tokens over HTTPS (`--oauth basic`) ([support matrix](https://github.com/Azure/Azurite#support-matrix)) | User delegation SAS, which the driver signs, is implemented in Azurite's source (`ServiceHandler.getUserDelegationKey`, `BlobSASAuthenticator`) but absent from its support matrix, and issue [#2420](https://github.com/Azure/Azurite/issues/2420) reports the key call failing. At `basic`, Azurite checks a token's issuer, audience and expiry but not its signature. So in CI the driver signs service SAS with Azurite's account key, which Azurite verifies with the SAS's permissions and expiry, a unit test covers the delegation key's reuse, and user delegation SAS runs against Azure in `object-storage-drivers` on `azure` |
| local disk | `fs` | Everything; it is infraweave's own | none |

A check the emulator cannot decide is skipped on that emulator by name,
with the reason, and `TestUnitObjectstoreGaps` fails when a skipped check
has no counterpart in the `object-storage-drivers` capability profile. A
check the service itself cannot bind, such as a SHA-256 in a Cloud
Storage or Azure signed URL, is skipped everywhere, and the reason names
where the contract checks it instead.

### Acceptance harness

- **Runner.** `TestAccFeatures` runs godog over
  `test/acceptance/features/<area>/<topic>.feature` with `Strict: true`
  for platform capability profiles on provisioned test infrastructure
  `local-testcontainers`, against the process target. `TestE2EFeatures`
  runs the same feature files for capability profiles on every other
  provisioned test infrastructure, against a process from the build or a
  deployed image, and is the only go test function that reads a
  deployment manifest: `TestAccFeatures` refuses to start when
  `INFRAWEAVE_LAB_MANIFEST` is set (D-E).
  Steps that drive the API use the SDK, `pkg/sdk`
  ([0001](0001-rest-first-spacelift-surface.md)), so every
  gherkin feature scenario also exercises it.
- **One entry point.** `infraweave-lab` starts every acceptance run,
  locally and in CI: `make accept` calls `infraweave-lab run`, and no
  workflow or Make target runs `go test ./test/acceptance` or a cloud
  test directly (D-E).
- **Tenants and sign-in on a deployed target.** Onboarding creates the
  deployed platform's organization, account and tenants through the
  public API, as a customer would: Dex, the OIDC provider of
  `infraweave-lab`'s runs, signs the test user in for it. On the
  runner Dex is a container of the `test/terraform/local-docker-services`
  root; in a cloud the hosting root runs it beside the server, at a public
  HTTPS issuer (D-Y). Onboarding writes each
  tenant's API key to a private file that the manifest names.
  Gherkin feature scenarios on a deployed target authenticate with those key files
  only; none signs in through Dex, seeds data through SQL or holds the
  operator key (D-G).
- **The run space.** A gherkin feature scenario creates everything inside
  the run space, which feature files write as `{space}`: on a deployed
  target, the run space the manifest's `platform.runSpace` names; on the
  process target, the top space. Every name a gherkin feature scenario
  creates carries a prefix of its own, so concurrent
  gherkin feature scenarios on one deployment never share a space or a pool (D-H).
- **Layout.** An area's steps live in `test/acceptance/internal/steps/<area>`,
  beside its `features/<area>/` directory, and its `Register` adds them to
  every gherkin feature scenario. `test/acceptance/internal/harness` runs
  the gherkin feature scenarios and gives each one a `World`: its servers,
  database, tokens, answers and the settings sections its servers start
  with. The areas share a gherkin feature scenario only through the
  `World`. No area imports another, and the harness imports none;
  `internal/layout`'s import rules hold both. The containers come from
  `test/deps`, which the tests beside the code share and which imports
  nothing of the acceptance harness (`test-deps`).
- **Layering.** `test/deps` only starts dependencies and does not import
  `test/lab/capabilityprofile` (D-X). The deployment manifest's type and
  validation, the Kubernetes namespace rule, owner-label verification and
  the worker-hosting schema are in the public package
  `test/lab/deployment`, which `infraweave-lab` writes through and the
  harness reads through. `internal/devtools/lab` may import packages under
  `test/`; no package under `test/` imports `internal/devtools`, and the
  GitHub App client both use is `test/lab/githubapp` (D-U).
  `internal/layout`'s import rules hold both.
- **The binary under test.** The harness builds `cmd/infraweave` once with
  `-cover -covermode=atomic` and runs it as a subprocess with `GOCOVERDIR`
  set to `cover/accept`, so `infraweave serve`, `scheduler`, `launcher` and `runner` all
  contribute coverage to the merge. In-process servers are not used for
  acceptance: they would skip flag parsing, config decoding and signal
  handling. The server and worker images a deployed run uses are built
  with `-cover` too, and each provisioned test infrastructure copies
  `GOCOVERDIR` out of its containers and pods before Down, so a deployed
  run's coverage joins the merge (D-R).
- **Isolation.** Each gherkin feature scenario gets a fresh database
  (template copy), object storage of its own (an `fs` root, or with
  `@objectstore` a RustFS bucket its servers reach through the `s3`
  driver) and its own `infraweave all` process on a free port. Containers
  are shared across gherkin feature scenarios within one test binary.
  Gherkin feature scenarios run concurrently (godog `Concurrency` set to
  `GOMAXPROCS`), which this isolation permits.
- **Dependency tags.** A gherkin feature scenario names the real dependencies it needs; the
  harness starts each one lazily, once per test binary:

| Tag | What starts | Notes |
|---|---|---|
| (none) | nothing; the gherkin feature scenario reads committed files or runs the binary in a mode that needs no database, such as config validation | spec, config and CLI parsing gherkin feature scenarios |
| `@postgres` | `postgres` container, testcontainers-go `postgres` module | every gherkin feature scenario that stores anything |
| `@objectstore` | RustFS container, used through the `s3` driver | state, logs, uploads, module and provider archives |
| `@terraform` | a pinned Terraform release, fetched once and checked against its SHA-256 | a real run (below) |
| `@terraform-plans` | the same real dependencies as its `@terraform` plan-artifact gherkin feature scenarios | selects the plan-artifact workload into its own required parallel job partition; it never replaces the actual dependency tags |
| `@tofu` | a pinned OpenTofu release, checked the same way | a real run (below) |
| `@terragrunt` | a pinned Terragrunt release, checked against its signed `SHA256SUMS`, beside `@terraform` or `@tofu` | a Terragrunt stack's run and its units' workspaces |
| `@oidc` | an in-process chi OIDC issuer: discovery, JWKS, token minting with chosen claims, and an authorization code flow with PKCE whose faults a step chooses (`x5c` in the JWKS, a rotated or unknown key, a wrong nonce, issuer or algorithm, a missing `auth_time`); and the navikt mock-oauth2-server container at its committed digest, whose issuers are path segments and whose sign-in form takes the subject and claims | SSO sign-in, logout and linking through a third-party issuer, faults through the in-process one; OIDC API keys; verifying infraweave's own run tokens from its JWKS (decision 0006) |
| `@saml` | an in-process SAML identity provider on `github.com/crewjam/saml/x/samlidp`, signing with SHA-256 under an RSA-2048 key, whose subject, NameID format and attributes a step chooses | SAML sign-in, its refusals and IdP-initiated redirects (decision 0006) |
| `@vault` | Vault in dev mode, with the Transit engine mounted and a Transit key per gherkin feature scenario | the `vault` KEK provider: rewrapping the data keys to Vault, and servers that run on it ([0013](0013-secrets-at-rest.md)) |
| `@vcs` | Gitea container as the raw Git host, with a repository seeded per gherkin feature scenario; each version control provider's chi fake sends signed deliveries over HTTP and records received checks, statuses and comments | intake and feedback shaped by each version control provider, through the real server; raw Git stays under `sourcetest` (decision 0012) |
| `@vcs-provider-integration` | nothing: the gherkin feature scenario reads the repositories that the `vcs-provider-integration` platform capability profile's run created, from its environment | the same gherkin feature scenarios against the real version control providers; only `vcs-provider-integration` runs them: the tag is the capability profile's placement tag, which every parallel job partition excludes |
| `@chat-service-integration` | nothing: the gherkin feature scenario posts and reads through the relay that the `chat-service-integration` platform capability profile's run holds, which its deployment manifest names | a server's messages, edits and threads against the real chat service, with Slack's commands and buttons and with a Teams team that connects, changes and disconnects; only `chat-service-integration` runs them: the tag is the capability profile's placement tag, which every parallel job partition excludes |
| `@ai` | an in-process chi server replaying recorded model responses | AI integrations and Intent ([0019](0019-ai-provider-boundary.md)) |
| `@docker` | the host's Docker daemon; the harness pulls the committed public Terraform/OpenTofu and minimal test-support digest pins, retains the shared cache, and mounts the current relay forwarder into the shell-free test-support environment with UID 1983, builds infraweave statically for Linux as the launchers' `launcher.docker.runner_binary`, and starts `infraweave launcher` as a subprocess, waiting on its admin `/startupz`; the launcher and its run containers reach the server through a relay on the host's loopback that records each call and can hold the runners' reports | the worker protocol: a claim, a sealed specification, a container that reports, an offline worker, a lost run and a restarted launcher that keeps its run, with `worker.offline_after` and `run.lost_after` set to seconds (decision 0008); real runs with `@terraform` or `@tofu` |
| `@kubernetes` | a k3s container, testcontainers-go `k3s` module, privileged, with its bundled components disabled so that it pulls no image, joined to the run containers' Docker network; the gherkin feature scenario's kubeconfig names it by its network alias | Kubernetes stacks' runs, and Kubernetes workers (decision 0008) |
| `@pulumi` | with `@docker`, the published Pulumi runner environment at its committed digest, and a host directory per gherkin feature scenario that `launcher.docker.extra_mounts` mounts for a `file://` Pulumi backend | Pulumi stacks' runs: a Pulumi YAML program with no provider, whose configuration and outputs, one of them secret, need no plugin download; `PULUMI_CONFIG_PASSPHRASE` is a write-only stack variable |
| `@aws` | moto's server, serving S3 and CloudFormation, which run containers reach through `AWS_ENDPOINT_URL` with dummy credentials | CloudFormation stacks' runs: a template of an `AWS::SSM::Parameter` and an `AWS::S3::Bucket`, a template with a nested stack, and a `before_init` hook that writes the entry template, as `sam package` would |
| `@ansible` | with `@docker`, the published Ansible runner environment at its committed digest | Ansible stacks' runs: a playbook against `localhost` with a local connection |
| `@flows-agent` | a test app built on `pkg/flows/appsdk` as a local OCI image, and an `infraweave flows-agent` subprocess that runs it in Docker | Flows engine, app and agent gherkin feature scenarios ([0018](0018-flows-runtime.md)) |

- **A real run.** `@terraform` and `@tofu` gherkin feature scenarios exercise the full
  path: the server, a private worker pool, `infraweave launcher` as a host
  subprocess talking to the Docker daemon, and the published runner image
  at its committed digest
  ([0020](0020-reference-deployments-and-packaging.md)). Most gherkin feature scenarios
  configure their vendor's pinned environment as the
  launcher's default; vendor-default gherkin feature scenarios leave all image settings
  absent and read the actual run container's image through Docker while the
  relay holds its report, then release it and assert the run finishes. The launcher downloads and verifies the stack's tool release
  itself, as in production, into a `launcher.cache_dir` the run's
  launchers share, so each release is fetched once per run. The
  workspace arrives as a local-preview upload, or from Gitea when the
  gherkin feature scenario is also `@vcs`. Configurations
  use `terraform_data` and other built-ins, so no provider is downloaded;
  a gherkin feature scenario that needs a provider uses a filesystem mirror of pinned
  provider archives checked by SHA-256. State goes through infraweave's
  HTTP state backend (decision 0010) into RustFS. The gherkin feature scenario asserts the
  run's state transitions against report 08's state machine, the stored
  state version, the masked log, and the events emitted
  ([0015](0015-events-notifications-webhooks-audit.md)).
- **The state backend before the runner.** `state/backend.feature`
  (`@postgres`, `@objectstore`, `@vcs` and `@docker`, with `@terraform` or
  `@tofu`) proves the backend before the runner executes phases: the
  harness acts as the worker over `/worker/v1`, claims the run, opens its
  sealed specification with the pool key, checks out the run's commit from
  Gitea and reports each phase, and runs the pinned `terraform` or `tofu`
  binary in its vendor's published runner image at its committed digest,
  with the backend file and
  credentials the agent writes ([0010](0010-state-backend.md)). The relay
  can hold the backend's `UNLOCK` calls, so a lock stays held while a
  second process asks for it.
- **A public runner image.** `runs/runner_image.feature` (`@docker`,
  `@terraform`) names Spacelift's public `runner-terraform` image, pinned
  by digest in `test/deps/images.go`, as a stack's runner image, and runs a
  tracked run on it unchanged (decision 0008's image contract).
- **Images and tools.** Every container image the acceptance tests pull is pinned by
  digest in `test/deps/images.go`, and the Terraform, OpenTofu, Terragrunt
  and kubectl releases by the SHA-256 of each Linux archive or binary in
  `test/deps/tools.go`; `deps-refresh.yml` moves the pins to the newest
  release. k3s is pinned at its newest release tag, which
  `deps-refresh.yml` reads from k3s's releases, since the image's `latest`
  tag trails them by more than a year
  ([33 section 1](../reference/33-vendor-tool-documents.md#1-versions)).
  The runner environments use the same committed immutable GHCR digest pins
  as product launchers. Their build inputs live in `deploy/images/versions.json`;
  `runner-images-upstream.yml` discovers stable tool releases daily and refreshes
  the base/packages weekly, through required-CI input PRs. A successful signed
  publication opens a separate consumer-pin PR. Candidate image jobs build once
  per operating system and architecture and run real tool contracts; other
  acceptance runs reuse released
  images and remove only owned containers. An archive is downloaded once into
  the user's cache directory and checked against its pin each time a test
  binary uses it.
- **The newest releases everywhere.** A gherkin feature scenario's stack sets no version,
  so its runs take the newest release the recorded release indexes list,
  and `TestUnitToolPins` holds each pin to its index's newest;
  `deps-refresh.yml` records the indexes whenever it moves a pin. A real
  launcher downloads its runs' tool from the harness's tool mirror, which
  serves the pinned archive with the release's `SHA256SUMS` and its
  signature, so the launcher verifies it against the vendor's key as it
  would a download from the vendor, and no gherkin feature scenario downloads a release.
- **Stress.** `INFRAWEAVE_ACCEPT_STRESS` puts an acceptance run under
  what a busy or badly synchronised host does to a run: a comma-separated
  list of `refuse=<share>`, `latency=<duration>` and `cpus=<CPUs>`. Docker
  Desktop runs every container in one virtual machine, whose clock no one
  container can skew, and the Go binaries ignore `libfaketime`, so the
  harness makes the stress itself:
  - an `@objectstore` gherkin feature scenario's servers reach the object store through a
    store relay on the host's loopback, which the URLs they sign name. It
    holds each request for the latency, refuses the share of signed
    uploads, and apart from them of the launcher's signed reads of a saved
    workspace or a local preview's archive, with the
    `403 RequestTimeTooSkewed` a store whose clock differs from the
    signer's answers, spread evenly: uploads from the fifth, and reads,
    one or two a gherkin feature scenario, from the first, while a gherkin feature scenario's first
    upload may be a step's own, which nothing signs afresh. It records
    each call into a failed gherkin feature scenario's evidence, `store-calls.json`. A
    log or a profile a step reads through a URL the API signed for it
    passes, since only its client could ask for that URL again. A run
    that passes leaves no other trace of its refusals, so every stressed
    run writes
    `store-refusals.json` beside the evidence: each gherkin feature scenario's count of
    the uploads and reads the relay could refuse and refused, and their
    total, which the run prints and the `stress` job's summary reports;
  - each run container, any container labelled `io.infraweave.run`, is
    capped at the CPUs with `docker update` as the daemon creates it, and
    each process mode runs with `GOMAXPROCS` at the CPUs rounded up.

  No step's assertion or `Eventually` budget changes under stress, so a
  budget too short for a busy host fails as a finding. Each failure is
  triaged as a product defect or a harness assumption, with its evidence.
  `make accept-stress PARALLEL_JOB_PARTITION=runs` runs a
  parallel job partition under the stress, by default `refuse=0.2,latency=500ms,cpus=0.5`.
  Stress is a further run of a parallel job partition, not a
  parallel job partition of its own. The `stress` job runs it
  weekly and on dispatch, with no approval, and the weekly run is skipped
  when nothing it covers changed since its last pass (D-AB).

### Docker: skip locally, never in CI

- Without a reachable Docker daemon, the harness skips every gherkin feature scenario that
  carries a dependency tag other than `@ai` and the in-process VCS fakes'
  (`@github`, `@gitlab`, `@bitbucket-cloud`, `@bitbucket-data-center`,
  `@azure-devops`), and prints the tags it skipped. `@oidc` needs Docker for
  the navikt container. Untagged and `@ai` gherkin feature scenarios still run.
- CI sets `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`. With it set, an unreachable
  daemon fails `TestAccFeatures` before the first gherkin feature scenario, and any skipped
  gherkin feature scenario fails the run, so a CI pass always means every gherkin feature scenario ran.

### Parity checks against the specification reference

`specref` gains a `parity` subcommand, run by `make verify-parity` and by
a gherkin feature scenario in `api/reference_spec.feature`. For every operation in
`api/reference/spacelift/spacelift.openapi.yaml`, and in the Flows reference
`api/reference/spacelift-flows/flows.openapi.yaml`
([0018](0018-flows-runtime.md)), it decides one outcome:

| Outcome | Condition |
|---|---|
| served | `api/api.openapi.yaml` has the same `operationId` with the same method and path |
| served with divergence | the same `operationId`, with each difference listed in `x-infraweave-divergence` |
| superseded | listed in report 26 section 7, under the rule of [0021](0021-capability-scope-and-supersession.md): the `operations` member of its record in [supersessions.json](../../data/supersessions.json) names it |
| missing | none of the above, or served with no handler, so that it answers `501` |

It fails when a served operation differs from the reference without a
recorded divergence, when a superseded operation is served, or when an
operation is both. A missing operation, and any other gap below, fails
unless the product's baseline accepts it.

A reference operation's served match has its `operationId`, or the name
decision [0001](0001-rest-first-spacelift-surface.md)'s rename table
([renames.json](../../data/renames.json)) gives it. The comparison covers the
method, the route (path parameter names aside) and the query, header and
cookie parameters, with whether each is required. A difference is recorded
by its name in `x-infraweave-divergence`: `method`, `path` or
`parameter:<name>`. The rename table records a rename's `operationId` and
path itself. Decision [0003](0003-api-conventions.md)'s conventions
(`cursor-pagination`, `idempotency-key`, `rate-limit`) record the parameters
they add, so an operation that differs only by them is served. Any other
recorded name, such as a response-shape change, makes the operation served
with divergence. A recorded `method`, `path` or `parameter:` name that the
operation does not differ in fails as stale. Operations with
`x-upstream: none` or the `Organization` tag are infraweave-only, outside
the parity surface.

For each operation served with a handler, parity then compares what the
bodies hold, following references, arrays, `allOf`, unions and maps, and
the rename table's fields and enum values. A served list is a page of the
reference's array, and a field infraweave adds is no gap. It reports:

| Gap | Condition |
|---|---|
| request field | the reference's request body has a field the served one lacks |
| response field | the same for the 2xx answer |
| enum value | a served enum lacks a value, or a served union a member |
| unset response field | the served answer has the field, and no product code gives it a value, or only ever one literal |

- The Deploy reference leaves out each GraphQL field that takes arguments.
  Parity reads those from `introspection.json`, and takes one as served
  when the schema's `x-graphql-omitted` names the operation or the field
  that answers it. It does not compare the arguments of a field.
- `internal/devtools/apiusage` finds the handlers and the unset fields: it
  type-checks the server's packages from source and follows every value
  written to a generated type. A field some code computes, copies or
  decodes counts as set, so parity does not prove the value right. A type no
  code builds is not reported.
- A superseded record's `fields` and `enumValues` are not gaps.

`api/parity-baseline.<product>.json` accepts gaps in groups, each with a
`reason`:

| Reason | Accepted when |
|---|---|
| a phase, `P18b` | the plan's build status has the phase, and it is not done |
| a deviation, `DV-041` | [deviations.json](../../data/deviations.json) has the record |
| a supersession, `SUP-11` | [supersessions.json](../../data/supersessions.json) has the record as superseded |
| `deprecated` | the reference's snapshot marks the member deprecated or disabled |

Its `constant` member says, for each response field that rightly holds one
value or none, why. A gap no entry accepts, an entry that is no gap any
more, and an entry whose reason does not hold each fail. So finishing a
phase fails until everything the baseline left to it is served.
`make parity-baseline` removes the closed entries and lists the new ones
under an empty reason, which fails until it is given one.

### Behavioural coverage of operations

A gherkin feature scenario names the operations it exercises with tags
`@op:<operationId>`, by the reference's `operationId` or the one
infraweave serves, and its kind with `@case:success`, `@case:denial` or
`@case:failure`. A Terraform provider gherkin feature scenario also names its record with
`@provider:<record id>`, such as `@provider:resource:spacelift_stack`.
`specref parity --states` combines the parity outcome
with the last acceptance result (godog's JSON report in
`cover/accept/cucumber.json`) and computes the state of each tag and
Terraform record of [capabilities.json](../../data/capabilities.json):

The evidence rule of three gherkin feature scenarios decides `implemented`:

| State | Computed when |
|---|---|
| `implemented` | every operation is served, answers something other than 501, and is named by at least three passing gherkin feature scenarios: one success path, one denial (403 under decision 0007) and one failure path |
| `partial` | some operations meet the `implemented` condition |
| `stub` | every operation is routed but answers 501 |
| `missing` | at least one operation has no route |
| `superseded` | as in the parity table |

A Terraform resource or data source is `implemented` only when the
operations it calls are and its provider gherkin feature scenario (below) passes. The
operations it calls are the reference's `terraform-operations.json`, or the
record's `calls` where the provider calls a query another file declares. The
register's states stay hand-maintained (report 30, PD-12);
`specref parity --states --check` fails when a recorded state claims more
or less than the computed one, so the register can neither claim more than
the tests show nor leave a delivered capability recorded below its
evidence. A recorded `superseded` is a scope decision, not a claim the
tests could show, so it never claims more or less. A Terraform row never
claims less either: the operations it calls are shared with other rows, so
their evidence shows what the API offers it, not that the provider serves
it. The scope behind the states is
[0021](0021-capability-scope-and-supersession.md)'s.

### The Terraform provider parity oracle

Two checks, both against infraweave's own provider, whose source lives in
its own repository (decision [0001](0001-rest-first-spacelift-surface.md)):

1. **Schema parity.** `specref provider-parity` compares infraweave's
   `terraform providers schema -json` output with
   `api/reference/spacelift/terraform-schema.json`. Every Spacelift
   resource, data source and attribute must map to an infraweave one, by
   name or through `api/reference/provider-parity.yaml`, which records each
   rename, each type change and each omission with its reason (superseded
   per report 26, or a REST divergence). An unmapped name fails.
2. **Behaviour.** For each resource, `test/terraform/<resource>/` holds a
   configuration translated from the Spacelift provider's own acceptance
   configurations (MIT, attributed in `NOTICE`). A `TestAccProvider`
   gherkin feature scenario, tagged `@op:` with the operations the resource calls, builds
   the provider from source into a filesystem mirror and runs, against a
   live `infraweave all`: `apply`; `plan` with `-detailed-exitcode`,
   which must report no changes; `import` of each resource by the import ID
   report 05 records; another empty `plan`; `destroy`. The behaviours
   worth copying in
   [05 section 6](../reference/05-terraform-provider.md#6-behaviour-worth-copying)
   each get a gherkin feature scenario.

The CLI is checked the same way against the capability list in
[06 section 8](../reference/06-spacectl-and-clients.md#8-what-an-infraweave-cli-must-cover):
one `cli/<area>.feature` per row, driving the built CLI binary.

### Capture fixtures

Report 30 resolves a capture by checking it in as a fixture
([30, how to use this list](../reference/30-open-questions.md#how-to-use-this-list)).
The fixture layout is:

| Path | Content |
|---|---|
| `test/fixtures/captures/<behavior>/meta.yaml` | capture date, account tier, introspection hash, the report 30 entry, who captured it, what was redacted |
| `…/<behavior>/request.graphql`, `…/<behavior>/response.json` | the GraphQL exchange as sent and received, redacted |
| `…/<behavior>/expect.yaml` | the infraweave REST call that stands for it and the assertions on status, problem type and body fields that follow from the capture |

- `TestUnitCaptureRedaction` fails on anything in a fixture that looks like
  a credential (JWT, API key secret, AWS key, private key block) or an
  e-mail address outside `example.com`.
- `expect.yaml` may also assert recorded `response.json` fields through an
  `observed` JSON-Pointer map. These checks run offline and cannot claim an
  infraweave endpoint is implemented. While that endpoint is pending,
  `replayAfter` links its implementation issue; deferred captures require
  nonempty observations and cannot supply REST calls. Remove the deferral and
  add the real REST calls when the linked implementation lands.
- `TestAccCaptures` verifies the recorded policy facts before starting Docker,
  then replays enabled REST expectations against a live server. Deferred REST
  expectations are explicit skips naming the implementation issue, counted separately
  from successful replays. A failed enabled expectation is a parity bug.
- A behaviour no capture has settled is tested against what infraweave
  decided, and the gherkin feature scenario names the decision record, so nothing presents
  a guess as Spacelift's behaviour.

The policy example library
([09 section 10](../reference/09-policies.md#10-the-example-library-at-6ff5edb08bc8))
is a corpus of the same kind: its tests run against the embedded engine of
decision 0009 as `TestUnitPolicyLibrary`.

### Determinism

| Rule | Enforcement |
|---|---|
| No `time.Sleep` in tests | forbidigo pattern on `_test.go` files in `.golangci.yml` |
| Waiting on asynchronous work polls a condition with a deadline, through one helper (`deps.Eventually`), never a fixed delay | review; the helper reports what it waited for |
| Unit tests use virtual time | `internal/clock` and `testing/synctest` |
| A gherkin feature scenario reaches a server's timer without waiting for it: time passes for one run, worker, stack's state versions or upload by moving its timestamps back, and for a signed URL by signing its token again with an earlier expiry, and the periodic task that reads them falls due | review; the runs and state steps age a run's, worker's, stack's versions' or upload's rows, and sign a URL's token again under the gherkin feature scenario's keyring, since a real server's clock cannot be moved |
| A stopped server's state locks are seeded directly | `state/force_unlock.feature` seeds lock rows: a live run releases its locks when its terminal event is read, so no live path leaves one for a task to break; the former holder's writable phase is arranged to reach the broken-lock checks |
| No test depends on order | `-shuffle=on` in every local full run (`make test ALL=1`, `make gate`), which bypasses the cache, and never in CI (D-AA); godog runs gherkin feature scenarios in random order with a printed seed on every run |
| No shared mutable state across gherkin feature scenarios | a database, bucket prefix and server per gherkin feature scenario |
| No network beyond the containers | Terraform, OpenTofu and providers come from checksummed caches; Gitea serves raw Git; provider fakes send signed HTTP deliveries and record feedback |
| A failing gherkin feature scenario leaves evidence | the harness writes the server's and launcher's logs and the database dump of that gherkin feature scenario to `test/acceptance/out/<name>/`, `<name>` being its name, uploaded as a CI artefact on failure |

A test that fails intermittently is quarantined only by a tracking issue
and a `@quarantine` tag, which the gate still runs and reports; the
coverage it would contribute is not waived.

### Coverage

- **What feeds it.** Unit coverage comes from each system's job, and
  acceptance coverage from every parallel job partition of
  `product-feature-acceptance`, from `go-acceptance-packages`, and from
  the platform capability profiles on `local-machine` whose provisioned
  test infrastructure runs on the runner, `deployed-server-journeys`
  among them. Unit packages and `go-acceptance-packages` write
  `-coverprofile`, which Go's test cache replays for a package it skips;
  parallel job partitions and the other capability profiles write
  `GOCOVERDIR`.
- **On every pull request that records coverage (D-M).** A run records
  coverage when every package's tests run or a parallel job partition or
  capability profile is selected; one that records none, as a
  documentation change's, skips `coverage`, and the commit it lands as
  takes its first parent's baseline. `coverage` merges what the run
  produced with `main`'s baseline for everything the run skipped: each
  parallel job partition and capability profile the plan left out keeps
  the coverage it recorded when it last ran. `make cover` merges them with
  `go tool covdata` and enforces `.testcoverage.yml`: 95% in total, 90%
  per package. A pull request whose plan selects everything takes from
  the baseline only the capability profiles no pull request runs.
- **The baseline.** The baseline holds one entry per unit system, per
  parallel job partition and per capability profile. A run replaces the
  entries of what it ran; a deleted parallel job partition or capability
  profile drops out. A
  push to `main` publishes the landed pull request's merged coverage as
  `main`'s new baseline, beside the read map, keyed by the commit.
  A plan that finds no record, and so no baseline, at its merge-base or
  within its 50 first parents selects everything, so a run without a
  baseline is a complete run of what pull requests run. When the merge-base has no record, as after
  a pull request merged behind `main` or with a red run, or a direct
  push, the plan diffs from the nearest recorded ancestor, whose maps and
  baseline describe the tree the diff starts from.
  The version control provider workflow and the cloud hosting environments'
  leave their coverage as a baseline of the commit they tested, whether or
  not `main` has one for it, and every reader and the next push join it into
  `main`'s, the newest commit's first.
- **Deployed and cloud runs (D-R).** The server and worker images are
  built with `-cover`. Each provisioned test infrastructure copies
  `GOCOVERDIR` out of its containers and pods before Down, and the run's
  coverage joins the merge like a process run's.
  `deployed-server-journeys` on `local-machine`, on
  `local-docker-services`, runs on the pull requests that select it and
  feeds their gate. The cloud platform hosting environments' capability
  profiles and the nightly runs of `vcs-provider-integration` and
  `chat-service-integration` on `local-machine` feed `main`'s baseline when they run.
  A cloud run from `main` with `--coverage` deploys the `-cover` images,
  which carry `infraweave-coverflush`, and collects each capability
  profile's coverage before the next starts: every server instance is
  restarted so it writes its counters, which its `upload` sidecar puts in
  the deployment's bucket under `coverage/` for `infraweave-lab` to
  fetch, and each worker controller Pod's `coverage` sidecar runs
  `archive`, which stops the controller and streams the counters it
  wrote through `kubectl exec`.
  Each capability profile's coverage is one baseline entry,
  `capability-profile/<hosting environment>/<capability profile>`, so a
  run of one capability profile replaces only its own.
- **FIPS.** The FIPS shards run the same tests under a stricter runtime,
  so their coverage adds nothing and is not merged.
- **Exclusions** cover `cmd/`, `tools/` and generated code only: the
  strict servers under `internal/platform/gen/`, the worker protocol
  client in `internal/agent/wire/`, `pkg/client/` and the `App` stubs in
  `pkg/flows/app/`. Adding one needs an amendment to this record.
- Unreachable defensive branches are removed, not excluded.

### Selection

The [test strategy](../../testing/README.md#selection) records the
selection model for each platform capability profile; these are its
rules. A test whose inputs did not change is not run again.

- **Go's cache first (D-K).** Every CI job restores Go's build and test
  cache from `main` for its own system. `go test` skips a package whose
  test binary, the files its tests opened and the environment variables
  they read are unchanged, and replays its result and coverage. That
  decides every unit package and every `TestAcc` package of
  `go-acceptance-packages`, on every
  system (D-O). Go keys an opened file by its size and modification
  time, not its content, so CI sets each checked-out file's modification
  time to a time derived from its content; with the checkout's own times,
  every test that opens a file would run again, and with the time of the
  last commit that changed it, a squash merge would give every file it
  changed a time the cache published from the pull request's run does not
  hold.
- **Jobs that only build a tool restore a tool cache (D-K).** A job that
  builds a tool under `tools/` and runs no test binary of the module
  restores the tools cache `main` publishes, built from `./tools/...` on
  Linux, in place of the whole Go cache, which only a replayed test needs.
- **Go jobs the change cannot reach are skipped (D-K).** The plan gives
  each Go job a verdict with its reasons:
  - `tests` (unit and `go-acceptance-packages`): mode `all`, every
    package on three systems, for a path in a package's directory or a
    run-everything rule; mode `packages`, the packages whose recorded
    reads match a changed path, on Linux (D-O), when no path lies in a
    package's directory; mode `none` otherwise;
  - `build` (the cross-compile and govulncheck): a package's source;
  - `lint` (golangci-lint, its fixtures, the signatures and the Terraform
    roots' validation): a Go file, `test/bannedcalls/`, `test/terraform/` or
    the pinned linter version.

  The images are selected one by one, each by its own inputs: the
  `server` and `worker` images by their Dockerfiles and a package
  `cmd/infraweave` links, the worker also by `deploy/helm/` and the
  runner image lock; each runner image by its directory under
  `deploy/images/`, the contract, its tests, `versions.json` beyond or
  without advancing its revision and any other file the runner recipe
  hashes; every image by the bake file and the image tool.

  A job with nothing selected is skipped. In mode `all`, unit and
  `go-acceptance-packages` run together, every package, Go's cache
  deciding which run again, and both pack their cache entries, so a
  system's published cache is never packed from only some of its jobs.
  In mode `packages`, no Go code changed, so every other package would
  replay from the cache: the unit job runs the listed packages on Linux,
  `go-acceptance-packages` runs when one of them has `TestAcc` tests, and
  neither vets, packs the cache or uploads coverage, since a profile of
  the listed packages alone must not replace the baseline's (D-K, D-M).
  When they are skipped, `main`'s coverage baseline and read map stand in
  for them. A docs change that no test reads runs no Go job: its run is
  the plan, the docs check and the gate (D6).
- **One selector for the rest (D4).** `infraweave-lab plan` covers what
  the cache cannot see: the parallel job partitions `TestAccFeatures`
  runs, the platform capability profiles, the images and FIPS. It diffs
  the pull request's head against its merge-base with `main`, reads the
  read map of the merge-base's record, published or landed, or of the
  nearest recorded ancestor, from which it then diffs (D17), and
  prints one plan with a reason for each entry. CI fans out from the plan,
  and `make test` and `make accept` run it for a working tree against
  `origin/main`; `ALL=1` runs
  everything, and `make gate` always does (D21).
- **Parallel job partitions (D13).** Product gherkin feature scenarios
  are selected by parallel job partition; nothing is recorded per
  feature. A changed feature file selects each parallel job partition
  that places one of its gherkin feature scenarios. Every
  parallel job partition is selected by a change to
  another file of the features' test binary's directory, to a package the
  features' test binary links with its tests, to a package a shipped
  binary under `cmd/` links, since the harness builds those binaries and
  runs them as subprocesses, or to a file the features' test binary read,
  as the read map records. A package neither binary links selects none.
  A selected parallel job partition runs whole, and one with nothing
  selected does not start. The grain is the parallel job partition
  because, on `main`'s last 30 product commits, the median commit
  selected every feature at feature grain too
  ([the selection measurement](../../implementation/selection-measurement.md)).
- **Other files (D6, D9).** Tests read repository files only through
  `internal/platform/testkit/repofiles`, which records each read; forbidigo rejects
  `os.ReadFile`, `os.Open` and `os.DirFS` in test code. A package whose
  tests read a changed file runs again through the cache. A file the
  acceptance test binary read, step code's reads included, selects every
  parallel job partition, as the read map records. The read map keeps
  each recording job's reads apart, by source: each unit system,
  `go-acceptance-packages`, each parallel job partition and each other
  capability profile job that runs the features' test binary. A source
  that recorded nothing for a package, because Go's cache replayed its
  tests or its job did not run, keeps `main`'s entry; one that recorded
  replaces its own entry alone, and the plan reads their union. The
  repository-wide tests, docscheck's `TestUnitRepository*`, read the
  whole tree, so they run once, in the docs check on every pull request,
  outside the unit jobs, and record no reads: a diagram-only change
  selects nothing else. A path nothing reads selects nothing.
- **Platform capability profiles.** A platform capability profile whose
  provisioned test infrastructure runs on the runner is selected when it
  runs a changed feature file, or when its capability profile file, a
  listed root, or its provisioned test infrastructure's package or a
  package that one links changes. One that runs gherkin feature scenarios
  is also selected by the rule that selects every
  parallel job partition: a change the features' test binary or a shipped binary
  under `cmd/` links, or the features' test binary read. One whose
  target is `deployed` is also selected by the server image. A
  capability profile that needs outside infrastructure is never
  selected.
- **FIPS (D-N).** The FIPS shards run only when a change touches `go.mod`
  or `go.sum`, a package that imports a `crypto/...` or
  `golang.org/x/crypto/...` package directly, or the build flags (the
  `Makefile`, the gate workflow and the actions it uses). They then run
  the same selection as their non-FIPS jobs.
- **Everything (D1, D17).** The closed list is `go.mod` and `go.sum`; the
  `Makefile`, which holds every job's flags; `.testcoverage.yml`, which
  decides the verdict of a job that reads every package; the selector,
  `internal/devtools/lab/plan`, whose defect would under-select without a
  sign; and the gate workflow, the workflow with a job named
  `Quality gate` (or one that does not parse), with every local action and
  reusable workflow its `uses: ./…` values reach. They and the read map
  select everything when they change or are missing, and so does anything
  the plan cannot attribute, a workflow or used action it cannot follow
  included. Every other path selects what reads, links, places or
  applies it: another workflow or local action selects the workflow lint
  (`make actionlint`) and the tests that read it, a reference, a spec it
  compares, an inventory, the action catalogue or a package `tools/specref`
  links the reference check (`make verify-reference`), a file
  `make generate` reads or writes or a package one of its generators links
  the generated check (`make verify-generate`), `.golangci.yml` the Go
  lint, `tools/infraweave-lab` what any Go package selects, a capability
  profile file its own capability profile, a hosting environment's
  `environment.yaml` each of its capability profiles, and
  `gherkin-placement.yaml` every parallel job partition and every
  capability profile that runs gherkin feature scenarios.
  Everything is every parallel job partition, every platform capability
  profile whose provisioned test infrastructure runs on the runner, every
  image and every FIPS shard; Go's cache still decides the packages.
- **Misses (D10, D-P).** Selection has no report-only period. When a job
  of a pull request fails, `infraweave-lab misses` runs each failed
  feature and platform capability profile again on the pull request's
  base. One that fails on
  the base too is a confirmed miss of an earlier change: `main` is red and
  is fixed before anything else merges (D-A). One that a merged pull
  request's own run failed was selected, so it is no miss. The miss opens or comments
  on a `selector-miss` issue, and is fixed in the selector's code so that
  the change that broke it selects it; no path joins a map. Nothing reruns
  on a schedule to look for misses.

### CI

What runs where and when, for each platform capability profile, is in
[the test strategy](../../testing/README.md#what-runs-where).

- **The gate (D-A, D-L).** `main` has no ruleset, and the maintainer
  keeps it off, so GitHub blocks no merge. By practice a pull request
  merges only when `Quality gate` and `✅ Validate PR Title` have passed
  on its run, which is the only gating run. There is no merge queue. A
  red `Quality gate` blocks the merge, with no exceptions, and a red
  `main` is fixed before anything else merges. A maintainer merges each pull
  request by squash, dependency updates included; nothing merges on its
  own. Every gate job but `plan` and `docs` runs only when the plan
  selects it, and the gate accepts its skip then: `coverage` and `maps`
  when the run records nothing, `fips-only` when nothing of FIPS is
  selected. A documentation change's run is `plan`, `docs` and the gate.
- **A push to `main`** runs release-please and the publishing it calls,
  and `publish`, which takes the landed pull
  request's last passing run on a tree equal to the pushed commit's and
  publishes, keyed by that commit: the read map, the coverage
  baseline and the Go build and test caches of each system (D5, D-L). A
  run whose plan recorded no read map or no coverage leaves the commit
  its first parent's, which `publish` republishes, and a run in mode
  `packages` packed no cache, so `main`'s caches stay as they are. A
  push no passing pull-request run tested, as a pull request merged behind
  `main` or with a red run, or a direct push, runs the gate on the pushed
  commit, its plan diffing from the record of the commit `main` moved
  from, and that run's read map, coverage baseline and Go cache packs are
  published under the pushed commit; a red gate there fails `publish`.
  It then runs `infraweave-lab maps check` on the read map it published.

A job that runs a platform capability profile is named
`<hosting-environment> · <capability-profile>[ · <dimension>=<value>]`;
the table gives each job's ID, or that name where the job has no ID of
its own here.

| Job | Runner | Runs | Pull request | Gates a merge |
|---|---|---|---|---|
| `plan` | `ubuntu-latest` | `infraweave-lab plan --head <merge commit>`: the parallel job partitions, platform capability profiles, images, FIPS and Go jobs the change selects | always | yes |
| `docs` | `ubuntu-latest` | `make docs-check`, as `Docs check`: the repository-wide tests, docscheck's `TestUnitRepository*` (the documentation tree, the test names, the vocabulary and the Python allowlist), from the run's start | always | yes |
| `unit` | `ubuntu-latest`, `macos-latest`, `windows-latest` | `make test` on the system's cache from `main`, as `go-unit-tests · os=<os>`, every `TestUnit` test but the repository-wide ones | in mode `all`, every package on the three systems, the cache skipping the unchanged; in mode `packages`, the packages that read a changed file, on `ubuntu-latest` | yes |
| `product-feature-acceptance` | `ubuntu-latest` | `infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition <parallel-job-partition>` for the parallel job partitions `core`, `identity`, `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`, `runs` and `integrations`, each as `local-machine · product-feature-acceptance · parallel-job-partition=<parallel-job-partition>` | selected parallel job partitions, each run whole | yes |
| `go-acceptance-packages` | `ubuntu-latest` | `infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages`, the platform capability profile of kind `packages`: every `TestAcc` but `TestAccFeatures`, captures and contract tests included, on the cache | in mode `all`, or in mode `packages` when a listed package has `TestAcc` tests; the cache skips the unchanged | yes |
| `local-machine-capability-profile` | `ubuntu-latest` | `infraweave-lab run --hosting-environment local-machine` with `--capability-profile policy-workflows` on `local-docker-services` and `--capability-profile kubernetes-worker-execution` on `local-k3s-cluster`: `TestE2EFeatures` against servers from the build | when selected | yes |
| `deployed-server-journeys` | `ubuntu-latest` | `infraweave-lab run --hosting-environment local-machine --capability-profile deployed-server-journeys`: `TestE2EFeatures` runs the `@target:deployed` features against the server image on `local-docker-services` | when selected | yes |
| `provider-parity` | `ubuntu-latest` | `specref provider-parity` and `TestAccProvider`; the job joins the gate when the provider exists in `weaveplatform/terraform-provider-infraweave` ([0001](0001-rest-first-spacelift-surface.md)) | when selected | yes |
| `parity` | `ubuntu-latest` | `make verify-parity` and the state check | when the plan selects everything | yes |
| `fips-unit` and `fips-tests` | `ubuntu-latest` | the same tests with the binary under test built with `GOFIPS140=certified` and every process run with `GODEBUG=fips140=only` ([0013](0013-secrets-at-rest.md#fips-140-3)), as `go-unit-tests · fips=true` and `local-machine · <capability-profile> · fips=true[ · parallel-job-partition=<parallel-job-partition>]`, the latter for `go-acceptance-packages` and for each parallel job partition | when the plan selects FIPS, as the non-FIPS selection | yes, through `fips-only` |
| `fips-only` | `ubuntu-latest` | stable gating aggregate: every FIPS shard the plan names must pass on the exact tested source | when the plan selects FIPS | yes |
| `console` | `ubuntu-latest` | `npm ci`, `tsc --strict`, ESLint, Vitest with its coverage thresholds and the production build in `web/console/`; the job joins the gate when `web/console/` exists ([0023](0023-console.md)) | when selected | yes |
| `console-e2e` | `ubuntu-latest` | the Playwright journeys against a real `infraweave all` built with `-cover`; the job joins the gate when `web/console/` exists ([0023](0023-console.md)) | when selected | yes |
| `coverage` | `ubuntu-latest` | `make cover` over every job above except `fips-only` and `console`, whose TypeScript coverage has its own thresholds, merged with `main`'s baseline for what the run skipped | when the run records coverage | yes |
| `release-check` | `ubuntu-latest` | on release-please's pull request: passes when the diff touches only release-please's files and the base commit carries `success` in `cloud/<hosting-environment>/<capability-profile>` for every platform capability profile of the cloud platform hosting environments, and otherwise fails, naming what is missing | on release-please's pull request | yes |
| miss report | `ubuntu-latest`, in a pull request run with a failed job | `infraweave-lab misses`: each failed feature or platform capability profile run again on the base; a confirmed miss in the job summary and as a `selector-miss` issue | when a job fails | no |
| `timings` | `ubuntu-latest`, last in `quality-gate.yml` and `nightly.yml` | each job's queue and run time, in the run's summary | when the run records reads | no |
| `publish` | `ubuntu-latest`, on a push to `main` | the landed run's read map, coverage baseline and Go caches, keyed by the commit, or, when no passing pull-request run tested the pushed tree, those of the gate it runs on the pushed commit; then `infraweave-lab maps check` on what it published | no | no |
| `postgres-next` | `ubuntu-latest`, nightly when the store packages or the next major's image changed | the `sqltest` contract tests, `queuetest`, and the `core` and `identity` parallel job partitions on the next PostgreSQL major, its beta or release candidate until it is generally available ([0005](0005-persistence-postgresql.md#engine-and-versions)), selected by `INFRAWEAVE_POSTGRES=next` | no | no |
| `vendors=upstream` | `ubuntu-latest`, nightly when a release index changed | `indextest` against HashiCorp's, OpenTofu's, Terragrunt's and kubectl's real release indexes, which every pull request runs against fixtures recorded from them | no | no |
| `vcs-provider-integration` | `ubuntu-latest`, nightly when something `vcs-provider-integration` on `local-machine` covers changed | `infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration` per version control provider, as `local-machine · vcs-provider-integration · version-control-provider=<version-control-provider>`: `TestE2E<Provider>SourceContract` through `sourcetest`, and the `@vcs-provider-integration` gherkin feature scenarios through `TestE2EFeatures` against GitHub, GitLab, Bitbucket Cloud, Bitbucket Data Center and Azure DevOps repositories created for the run and destroyed after it | no | no |
| `chat-service-integration` | `ubuntu-latest`, nightly for each chat service whose inputs changed since its last commit status `local-machine/chat-service-integration/<service>`, which only a passed run posts | `infraweave-lab run --hosting-environment local-machine --capability-profile chat-service-integration` per chat service, as `local-machine · chat-service-integration · chat-service=<service>`: the `@chat-service-integration` gherkin feature scenarios through `TestE2EFeatures` against a channel of the service, where what runs left is deleted before and after it | no | no |
| `stress` | `ubuntu-latest`, weekly when something it covers changed since its last pass, and on dispatch; no approval | `infraweave-lab run --stress` on the parallel job partitions `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials` and `runs`, reporting the relay's refusals and uploading a failed gherkin feature scenario's evidence | no | no |
| `<cloud> · object-storage-drivers` | `ubuntu-latest`, weekly when something it covers changed since its last pass, approved once per run; always before each release and on dispatch | `infraweave-lab run --hosting-environment <cloud> --capability-profile object-storage-drivers`: the `TestE2E` object store tests, `objectstoretest` against real Amazon S3, Google Cloud Storage and Azure Blob Storage | no | no |
| `<cloud> · key-encryption-keys` | `ubuntu-latest`, as `object-storage-drivers` | `infraweave-lab run --hosting-environment <cloud> --capability-profile key-encryption-keys`: the `TestE2E` KEK and signer tests against AWS KMS, Cloud KMS and Key Vault | no | no |
| `<cloud> · <capability-profile>` | `ubuntu-latest`, as `object-storage-drivers` | `infraweave-lab run --hosting-environment <cloud>` for the other platform capability profiles of the cloud platform hosting environments (D-Z): `deployed-server-journeys`, `cross-cloud-workers`, `cloud-credential-federation` and `vcs-provider-integration` | no | no |

Each `product-feature-acceptance` job takes the gherkin feature scenarios
its parallel job partition's tags select:

| Parallel job partition | Takes |
|---|---|
| `terraform-plans` | `@terraform-plans` plan artifact/sanitization gherkin feature scenarios, also carrying `@terraform` and their actual dependency tags |
| `terraform-vcs` | `@terraform-vcs` native version control provider workflow gherkin feature scenarios, also carrying their actual dependency tags |
| `terraform` | remaining `@terraform` |
| `run-credentials` | `@run-credentials` gherkin feature scenarios, which hand runs OIDC federation tokens or assumed cloud credentials, also carrying their actual dependency tags |
| `runs` | remaining `@docker`, `@tofu`, `@terragrunt`, `@flows-agent`; `@kubernetes` until `vendors` is implemented |
| `integrations` | `@vcs`, `@github`, `@gitlab`, `@bitbucket-cloud`, `@bitbucket-data-center`, `@azure-devops`, `@ai` |
| `identity` | `@identity` |
| `core` | untagged, `@postgres`, `@objectstore`, `@oidc`, `@saml`, `@vault` |
| `vendors` (planned) | `@pulumi`, `@aws`, `@kubernetes`, `@ansible` |

- **`fips-only` and coverage.** Its children run the same tests as the jobs above
  under a stricter runtime, so their coverage adds nothing and is not merged.
  The FIPS shard of `go-acceptance-packages` runs
  `infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages --fips`
  and the FIPS shard of each parallel job partition runs `infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition <parallel-job-partition> --fips`
  with the plan's features.
  The matrix comes from the capability profile files through
  `infraweave-lab`, plus one `go-acceptance-packages` job, narrowed to the
  plan's selection. The aggregate is an `infraweave-lab` command.
  The unit prerequisite seeds the incremental certified compiler cache; each
  FIPS shard retains independent cache saves, bounded progress and evidence
  of a failed gherkin feature scenario. The always-run aggregate rejects failed, cancelled, skipped or
  missing jobs, missing/duplicate receipts and mismatched source/run identity.
  A partial rerun may reuse an earlier successful receipt only from the same
  source head/base, actual checkout/tree and run. The greatest attempt for
  each FIPS shard wins, so a newer failure cannot hide behind an older success.
- **Prerequisites.** An end-to-end platform capability profile whose
  prerequisite is missing, such as a cloud's or a version control
  provider's secret, a quota or a tunnel, fails and never skips, unless
  its capability profile file declares that version control provider
  optional. An optional version control provider's skip is reported as
  skipped, never as passed. Bitbucket Data Center
  (`bitbucket-data-center`) is the one optional version control provider
  (D8).
- **`object-storage-drivers` on the cloud platform hosting environments**
  ([test strategy](../../testing/object-storage-drivers.md)).
  - **Credentials.** GitHub's OIDC token is federated to an AWS IAM role, a
    Google Cloud workload identity pool and a Microsoft Entra federated
    credential, each scoped to this repository's scheduled workflow on
    `main`. No access key, service-account key or storage key is stored.
  - **Buckets.** One test bucket per cloud, used only by this platform
    capability profile, with a lifecycle rule that deletes every object one
    day after it is written. Each run writes under its own prefix and
    deletes it at the end; the rule clears what a failed run leaves.
  - **What it covers.** The whole contract, including the checks the
    emulators cannot decide: signed URL expiry and tampering on GCS, keyless
    signing through IAM `signBlob`, and user delegation SAS under Entra.
  - **Two identities per cloud.** A writer identity with the permissions
    [0020](0020-reference-deployments-and-packaging.md)'s least-privilege
    table gives `serve` runs the `objectstore.Writer` checks, and a deleter
    with `scheduler`'s runs the delete checks. A check that asserts the
    writer's delete is refused by the cloud proves that `serve` needs no
    delete permission ([0005](0005-persistence-postgresql.md#object-storage)),
    including after a checksum mismatch.
  - **Failures.** A failing run opens an issue for that cloud, or comments on
    the open one, with the failing checks and the run's link. A passing run
    leaves an open issue for a person to close.
- **`key-encryption-keys`.** On each cloud platform hosting environment
  it runs the `TestE2E` KEK and signer tests (the `gcpkms` and `azurekv`
  KEK providers, RSA included, and the `awskms`, `gcpkms` and `azurekv`
  signers) against the keys the `kek/<cloud>` roots hold, on the cadence
  of the cloud platform hosting environments (D-Z), each run approved once
  by a maintainer, with failures reported as `object-storage-drivers`
  reports them.
- **`managed-cloud-platform`**
  ([test strategy](../../testing/cross-cloud-workers.md)). Each cloud
  platform hosting environment's run deploys infraweave on
  `managed-cloud-platform` in its host cloud's dedicated account, and an
  EKS, an AKS and a GKE worker pool in the three clouds' dedicated
  accounts, whichever cloud hosts it. `deployed-server-journeys` and
  `cross-cloud-workers` run the `@target:deployed` features against it on
  every worker pool cloud concurrently, and the run destroys everything
  with owner readback (D16). `cloud-credential-federation` adds relying
  parties in all three clouds and proves every credential issuing path
  (`infraweave-issued-oidc-token`, `server-assumed-cloud-role` and
  `worker-assumed-cloud-role`) from runs on every worker pool cloud into
  every run deploys into cloud
  ([test strategy](../../testing/cloud-credential-federation.md)). Onboarding signs in
  through the Dex the hosting root runs (D-Y). These platform
  capability profiles need the one-time roots under
  `test/terraform/cloud`, whose state is remote and which
  `infraweave-lab bootstrap` applies (D15;
  [bootstrap](../../testing/bootstrap.md)). Each run keeps its roots'
  state and its cleanup journal in the state bucket under
  `runs/<run>/<cloud>/<root>`, locked by S3 lockfiles, so a fresh runner
  finishes the cleanup of a cancelled or lost run. Terraform runs outside
  `fips140=only` whatever the Go test processes use, because its S3
  backend computes MD5 when it writes state.
- **Before a release.** A maintainer dispatches the cloud platform
  hosting environments' runs on `main`. Each platform capability
  profile's run posts the commit status
  `cloud/<hosting-environment>/<capability-profile>` on the commit it
  tested. `release-check` holds release-please's pull request until that
  pull request changes only release-please's files and its base carries
  `success` for every capability profile of the cloud platform hosting
  environments; another merge moves the base, and they run again (D-Z).

- **`vcs-provider-integration` on `local-machine`.**
  - **Repositories.** A Terraform root per version control provider under
    `test/terraform/hosted-vcs-providers/` creates, for each run, two
    private repositories named `infraweave-lab-<Unix time>-<run>`. The
    `hosted-vcs-providers` provisioned test infrastructure pushes one fixed
    history to each: a base commit no ref points at, an annotated tag,
    `main`'s head and a second branch. Every date in it is fixed, so its
    commit hashes are constants the tests compare against. The
    integration reaches both repositories; a run's token must reach only
    the first. GitHub, Bitbucket Cloud and Azure DevOps are the hosted
    services. Two version control providers run as containers the job
    starts:
    - **Bitbucket Data Center** has no hosted service, so the job starts
      Atlassian's image only when a licence is configured; otherwise it is
      the one optional version control provider, reported as skipped with
      the reason.
    - **GitLab.com** offers group and project access tokens only on paid
      tiers, so the job starts GitLab Community Edition, which offers
      them on every tier.

    The job destroys everything when the run ends, pass or fail. Before
    applying, it deletes any hosted test repository more than a day old,
    reading the age from the name, since Azure DevOps records none.
  - **Credentials.** None of these version control providers federates an
    OIDC token that can create repositories. The job's credentials are
    therefore environment secrets of a `hosted-vcs-providers` environment
    that only `main` may use, each reaching only its own test
    organization, workspace or project, which holds nothing else:
    - an owner's token on a test GitHub organization, and a GitHub App
      the organization owns, installed on all its repositories and registered
      as the test account's GitHub App integration;
    - an Atlassian account's API token on a Bitbucket Cloud test workspace;
    - a personal access token on an Azure DevOps test project;
    - the Bitbucket Data Center licence. The job makes the containers'
      administrator credentials and certificates for each run.
  - **Delivery paths.** GitLab CE and optional Bitbucket Data Center
    deliver directly from their job containers. GitHub, Bitbucket Cloud
    and Azure DevOps use a short-lived, account-free `cloudflared` quick
    tunnel, opened before the server starts and closed when the job ends.
    Its URL is the server's public URL for that run. The latest release
    is pinned by checksum or digest and refreshed with the other tools.
    A tunnel that cannot open fails the affected version control provider,
    and the summary names why. Repository hooks on the first repository
    use the integration's URL, secret and consumed event list. For GitHub,
    the job sets the test App's hook through `PATCH /app/hook/config` with
    its JWT and restores it afterward.
  - **Version control provider reach.** The test App asks for checks, pull
    requests, issues and deployments write and organization members read.
    It subscribes to `push`, `pull_request`, `pull_request_review`,
    `issue_comment`, `check_run`, `repository` and `organization`;
    installation events arrive without subscription. Bitbucket Cloud's
    token also has pull request and repository write scopes. The setup of
    the `hosted-vcs-providers` provisioned test infrastructure documents
    these one-time requirements without publishing account, organization
    or cloud account IDs.
  - **What it covers.** That the fakes still match the real services:
    - each version control provider's `Source`, through `sourcetest`;
    - a private stack through its integration, in the
      `@vcs-provider-integration` gherkin feature scenarios;
    - the reach of each run's source credential, which a minted token
      gives to its own repository alone and a lent token gives to both;
    - from P12b, real signed pushes to the tracked and another branch,
      tracked commit movement, no extra run from opening a pull request,
      an individual check updated in place, and a stored pull request
      comment that starts nothing;
    - plan comments only under `feature:add_plan_pr_comment`, once per
      run, with the earlier GitHub comment minimized. Buttons remain a
      capture and deployments are proved by fakes.

    A required version control provider whose secrets are unset fails, and
    the run's summary names the secrets it lacks.
  - **Failures.** As `object-storage-drivers`: an issue per version control
    provider. See the [test strategy](../../testing/vcs-provider-integration.md).

- **`chat-service-integration` on `local-machine`.**
  - **The service.** One Slack app and one channel in a test workspace, and
    one Teams bot and one team, made once by a maintainer, whose settings the `hosted-chat-services` environment
    holds for `main` alone. An account in a gherkin feature scenario
    connects an app of its own, as every account may
    ([0015](0015-events-notifications-webhooks-audit.md)).
  - **The relay.** A relay on the runner's loopback address stands in for
    the service's address, holds the app's credentials, and gives the server
    under test ones made for the run. The test process and the server never
    hold the real ones. For Teams the relay stands in for Microsoft's login
    alone, and gives the server the bot's token, which ends within a day:
    infraweave calls the bot's API at the address that Microsoft's signed
    requests name.
  - **What reaches the runner.** Nothing for Slack. Microsoft tells
    infraweave of the team through a quick tunnel that answers the bot's
    messaging endpoint alone.
  - **What a person would do.** In Slack a command, a button press and the
    admin's return are sent by the gherkin feature scenario, signed as the
    account's app. In Teams only Microsoft can sign them, so they are not
    run; the bot's app adds itself to the team. Signing in to the service as a person to click is
    rejected: it needs a person's credentials.
  - **Cleanup.** The app's messages in Slack, and the runs' channels, the
    app and the bot's endpoint in Teams, are removed before and after each
    run, so one run at a time uses a service.
  - **Prerequisites.** A setting that is missing or that the service
    refuses fails the run, which names it. A missing or ended Teams licence
    skips it (D8).
  - **Failures.** As `object-storage-drivers`: an issue per chat service.
    See the [test strategy](../../testing/chat-service-integration.md).

- Platform capability profiles are strict YAML files in
  `test/lab/hosting-environments/<hosting-environment>/`, beside the
  Gherkin placement file `test/lab/hosting-environments/gherkin-placement.yaml`,
  which both `infraweave-lab` and the harness read through the public
  package `test/lab/capabilityprofile` (D14).
  A gherkin feature scenario's parallel job partition is the first of
  `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`,
  `runs`, `integrations`, `identity` and `core` that lists one of its
  tags, so a `@postgres` `@terraform` gherkin feature scenario runs once,
  in `terraform`.
  The planned `vendors` precedes them when its vendors are
  implemented: a `@docker` `@pulumi` gherkin feature scenario belongs there.
  `TestUnitEveryGherkinTagIsPlaced` fails when a gherkin feature scenario
  carries an unlisted tag. `TestUnitPartitionSelections` uses Godog's
  actual parser on every expanded gherkin feature scenario to prove
  exactly one owning job, no missing gherkin feature scenarios, and
  conjunction with focus tags. Comma alternatives distribute their
  exclusions and focus conditions into every arm.
  `INFRAWEAVE_ACCEPT_TAGS` names the focus as a Cucumber tag expression
  (`@op:a or (@op:b and not @quarantine)`), in which godog's `,`, `&&` and
  `~` also stand for or, and and not. Godog's filter reads only that
  older syntax and takes any other text as part of a tag name, so the
  harness translates the expression into it, and a focus that selects no
  gherkin feature scenario of the parallel job partition fails the run,
  naming the expression, rather than passing having tested nothing.
  `TestUnitTerraformSplitCoverage` proves the disjoint union of the three
  Terraform jobs equals the complete original `@terraform` selection, using
  actual expanded gherkin feature scenarios rather than a fixed count. The
  plan-artifact workload's tag belongs only on existing Terraform-owned
  sanitization gherkin feature scenarios; protocol-only fence
  gherkin feature scenarios keep their `integrations` parallel job partition.
  `@terraform-vcs` selects existing Terraform-owned native version control
  provider workflow gherkin feature scenarios; it retains their actual
  dependency tags and does not move OpenTofu-only
  gherkin feature scenarios out of their existing `runs` parallel job partition.
  `TestUnitRunCredentialsSplitCoverage` likewise proves that
  `run-credentials` and `runs` together hold exactly the previous run
  selection, and that `run-credentials` holds exactly its run
  gherkin feature scenarios that carry `@oidc` or live under `features/cloud/`.
  `ci.TestUnitWorkflowsRunTheCatalogue` checks the capability profile files against the
  `product-feature-acceptance` and the stress matrices and the aggregate
  artifact gates, so adding a selector without a gating job cannot
  silently lose work.
- Every job that gates a merge in the job table is in the `needs` of the
  `Quality gate` job and, when it produces coverage, of `coverage`. Merges
  follow the `Quality gate` check by practice. A job the plan leaves out
  does not start, and
  `Quality gate` passes it as skipped only when the plan selected nothing
  for it.
- When a parallel job partition approaches its timeout, it splits by tag
  into two required jobs; gherkin feature scenarios are never dropped to
  fit. The Terraform plan-artifact workload, native version control
  provider workflows, other Terraform gherkin feature scenarios, run
  credential gherkin feature scenarios and remaining worker run
  gherkin feature scenarios each have a sixty-minute Go test deadline and a
  seventy-five-minute Actions job budget. The deadline sits well above the
  longest parallel job partition, so a slow shared runner never fails a
  passing run; a parallel job partition that grows toward it still
  splits. The Go deadline includes test cleanup: each
  parallel job partition needs margin for container teardown and coverage/report
  flushing after its gherkin feature scenario assertions finish. Their
  profiles and Cucumber results all join the same gates. A run that
  selects everything, and every stress run, includes all five workloads.
  Certified FIPS runs the same complete parallel job partitions and
  `go-acceptance-packages` in separate jobs with independent sixty-minute
  package deadlines; unrelated jobs cannot consume one another's alarm
  budget. The unit job has twenty minutes, and every
  `go-acceptance-packages` and parallel job partition job seventy-five
  minutes for setup, compilation and cleanup. The local convenience
  command that runs every parallel job partition in one process has 120
  minutes; required FIPS CI does not use it. See the
  [budget diagnosis and verification](../../implementation/fips-ci-budgets.md).
  Required acceptance also writes an incremental `out/progress.jsonl` when
  `INFRAWEAVE_ACCEPT_PROGRESS=1`. Gherkin feature scenario and step
  identities, elapsed times, run IDs and states survive a process timeout
  independently of the final Cucumber report. Request bodies, step text,
  policy source and raw errors are excluded; a run-end record follows
  normal test and dependency cleanup.
- Every job's summary records its queue time and run time. Larger runners
  are a separate decision, a month after selection is on (D23).

### Migration to infraweave-lab and the done rule

The open testing work is four tickets, one pull request each, in this
order: the local cut-over, speed and gate (`infraweave-lab` runs every
platform capability profile whose provisioned test infrastructure runs
on the runner, the Python coordinator and the older helper binary go,
the renames, the Go cache, the coverage baseline, FIPS and system
selection, the import rules and the ruleset); then, in parallel,
`deployed-server-journeys` on `local-docker-services` with Dex and the
version control provider cut-over; then the cloud cut-over. The version
control provider and cloud cut-overs start only once the local cut-over
has landed and `main` is green (D-C). The image tooling is
tracked apart.

A ticket closes only when (D-T):

- CI runs the new path, and the same pull request deletes the old path
  and any parity job;
- every acceptance criterion is ticked with a link to the CI job that
  proves it;
- the `Quality gate` check is green on the merged commit;
- the documentation, diagrams and ticket text match the code.

### Policy phase evidence

Capture prerequisites block only the behaviors they settle; research may start
ahead of a phase's product gate. plan P13's table includes the policy portion of
C9, C46, C48, C50, C51, C52, C56 and C291. Recorded C49/C54/C57/C192 verify offline
now and name their REST implementation handoffs. A synthetic response cannot
resolve an observed behavior gate. P13 requires the existing walkthrough of
`vcs-provider-integration` against the real GitHub, GitLab, Bitbucket Cloud and
Azure DevOps; Bitbucket Data Center is optional only without a licence. Real
tools/PostgreSQL/storage and every version control provider fake also remain
required. P13b follows P13 and RBAC #235; its shared-runtime changes rerun the
affected `@vcs-provider-integration` gherkin feature scenarios. Each ticket
keeps fixes in one open PR through acceptance.

## Rationale

- **Subprocess binaries, not in-process servers.** The deployable artefact
  is what users run; config strictness, process mode selection, migrations at
  start and signal handling are part of the contract. Go's `-cover` build
  makes subprocess coverage count toward the gate.
- **A real run in the acceptance tests.** Runs are infraweave's core behaviour. A fake
  launcher would prove the protocol to itself; a real launcher, runner
  image and Terraform binary prove what a user sees, including masking and
  state upload.
- **Template databases.** A fresh database per gherkin feature scenario costs one
  `CREATE DATABASE … TEMPLATE`, far less than migrating each time, and
  removes interference between gherkin feature scenarios without serializing the run.
- **`@op:` tags for states.** The recorded states would otherwise be a
  claim; tying them to passing gherkin feature scenarios makes each recorded state a test
  result, and the rule of three gherkin feature scenarios stops a happy-path test from
  certifying an operation whose denials and failures are untested.
- **Rejected: sqlmock or an in-memory store for acceptance.** They accept
  SQL PostgreSQL rejects and miss locking behaviour the queue and state
  locks depend on.
- **Every driver in the blocking gate.** The maintainer's rule is that
  infraweave is not locked to Amazon S3, so the `gcs` and `azureblob`
  drivers carry the same weight as `s3`. Emulators keep every pull request
  hermetic and fast; `object-storage-drivers` on the cloud platform
  hosting environments checks what an emulator cannot,
  and stays out of the gate because real-cloud flakiness and credentials
  should not block merges.
- **Unchanged inputs are not run again, and there is no merge queue.**
  Go's test cache keys a package on its test binary, the files its tests
  opened and the environment they read, so a package it skips is one
  whose result cannot differ; the plan covers only what that key cannot
  see. By practice a pull request whose branch is behind `main` takes
  `main` and reruns before it merges, so its run tests the tree that
  lands, and a merge queue would only run the same tree again.
  Merging `main`'s baseline for what a run skipped keeps the 95/90 gate
  exact without running everything. A scheduled rerun of unchanged code
  can only find flakiness, so the schedules keep only the platform
  capability profiles whose inputs are outside the repository.
- **FIPS by what it can change.** The certified mode changes which
  algorithms a process may use. A change that touches no package
  importing a cryptographic package, no module version and no build flag
  cannot change what that mode refuses, so it does not pay for every FIPS
  shard.
- **One harness path per target.** Two entry points into one target
  drift apart; one, and one tool that starts every run, means a platform
  capability profile passes in CI exactly as it passes locally.
- **Dex only for onboarding.** Onboarding is the one place a deployed
  platform meets a person signing in. Gherkin feature scenarios that sign in through an
  identity provider would test the provider; tenant key files test the
  API.
- **Kinds by what a test needs.** The name tells a reader, the guard and
  the selector what a test needs before it runs: nothing, Docker on the
  runner, or infrastructure beyond it. A pull request can then run every
  unit and acceptance test it affects, and an end-to-end test only when
  the runner can hold its whole provisioned test infrastructure. A missing
  prerequisite fails an
  end-to-end test rather than skipping it, so a pass always means the
  test ran.
- **RustFS for S3.** It is Apache-2.0, released 1.0.0 on 2026-09-16, and
  runs the S3 compatibility tests for the features the contract needs.
  - **Rejected: MinIO.** Its community edition stopped publishing images in
    October 2025, entered maintenance mode in December 2025, and its
    repository now states that it is no longer maintained
    ([minio/minio](https://github.com/minio/minio)), so a pin could never
    move to a fixed release.
  - **Rejected: LocalStack.** It emulates many AWS services, which the
    acceptance tests do not need, at a larger image size, and its image needs a licence
    token to start, which no public pull request has. The KEK
    contract tests' KMS, and CloudFormation runs' S3 and CloudFormation,
    run on moto.
- **fake-gcs-server and Azurite** are the maintained open-source emulators
  for their services, and both speak the APIs the native SDKs call, so the
  drivers run unchanged against them.
- **OIDC federation for the cloud job.** Stored cloud keys in repository
  secrets would be long-lived credentials with write access to real
  buckets; federated tokens last minutes and only the scheduled workflow can
  obtain them.
- **Rejected: running acceptance against Spacelift itself.** It needs an
  authorized account for every CI run and would test Spacelift, not
  infraweave. Captures, taken once with permission and replayed, carry the
  same evidence (report 30).
- **Hosted version control providers nightly, not per pull request.** They need
  credentials, which pull requests from forks do not receive, and their
  availability and rate limits would make the blocking gate flaky. Gitea
  serves raw Git, while each version control provider's chi fake sends
  signed deliveries over HTTP and records received feedback in the
  `integrations` parallel job partition; the nightly run of
  `vcs-provider-integration` proves the fakes against repositories
  Terraform creates on the night after a change to what they cover, so a
  change that breaks a version control provider opens an issue
  within a day.
- **Rejected: acceptance on macOS and Windows.** The macOS runners have no
  Docker daemon and the Windows runners cannot run Linux containers; the
  server's behaviour does not depend on the OS, and unit tests
  cover OS-specific code on all three.
- **Borrowed:** Temporal's in-process test server and River's job
  assertion helpers show the value of testing against the real engine
  ([27 section 10](../reference/27-reference-materials.md#10-work-queue-and-workflow-engines));
  Spacelift's `local-worker-pool` shows a launcher beside a Docker daemon
  as a local test worker
  ([27 section 11](../reference/27-reference-materials.md#11-spacelifts-own-open-source-pieces)).
- **Departure from Spacelift:** none in behaviour. This record governs how
  infraweave proves its behaviour, not what it serves.

## Constraints

- Acceptance needs Docker on Linux. Local runs on macOS and Windows need
  Docker Desktop or an equivalent for the tagged gherkin feature scenarios.
- Terraform's release licence permits running it in CI; the runner image's
  bundled tools are decision 0020's choice, and the acceptance tests cover
  both Terraform and OpenTofu regardless.
- Captures exist only where an authorized account was available (report 30,
  "Capture safety"). Until then, gherkin feature scenarios test infraweave's recorded
  choices.
- The Spacelift provider's acceptance configurations are translated, not
  copied verbatim, where they reference Spacelift-only resources; the
  translation is recorded in `provider-parity.yaml`.
- The `stress`, `postgres-next`, `vendors=upstream`,
  `vcs-provider-integration` and `chat-service-integration` jobs and the jobs of the cloud platform
  hosting environments are informational: a newer PostgreSQL release, a
  real cloud or version control provider, or a release index that changes
  its format, that breaks a go test function or a gherkin feature scenario
  opens an issue rather than blocking merges.
- The cloud platform hosting environments need one dedicated account or
  project per cloud, its OIDC trust and its bucket, keys or identity,
  which the maintainer applies once through `infraweave-lab bootstrap`;
  until they exist the run fails for that cloud, so a missing
  prerequisite never reads as a pass. The `vcs-provider-integration` job
  likewise needs each hosted version control provider's test organization
  or workspace, the GitHub App, which the maintainer provides once, and
  `chat-service-integration` the test chat apps, the channel and the team.
  Bitbucket Data Center is optional and runs only when a licence is
  configured; without one it is reported as skipped.
- Under `GODEBUG=fips140=only`, a test helper or library that reaches for a
  refused algorithm fails the `fips-only` job like product code does; the
  fix is an approved algorithm, not an exemption.

## Verification

- `test/acceptance/features/vcs/webhooks.feature` and
  `test/acceptance/features/vcs/feedback.feature` verify durable intake,
  push-created runs, checks and plan comments with each version control
  provider's fake. Their `@vcs-provider-integration` examples verify
  signed deliveries and native feedback against the configured real
  version control providers in the `vcs-provider-integration.yml`
  workflow. That tag is the capability profile's placement tag, so those
  examples run only in `vcs-provider-integration`; Bitbucket Data Center is
  skipped, with a named reason, when no licence is configured.
- `TestUnitRepositoryTestNames`, `TestUnitEveryGherkinTagIsPlaced` and
  `TestUnitCaptureRedaction` guard the rules above.
- `test/acceptance/features/selftest/harness.feature` proves the harness
  itself: a gherkin feature scenario skipped without Docker, a failure with
  `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, a database per gherkin feature scenario,
  and evidence written on failure.
- `test/acceptance/features/runs/terraform.feature` and
  `runs/tofu.feature` carry the first real-run gherkin feature scenarios, and
  `runs/runner_image.feature` a public runner image's.
  `runs/lifecycle.feature` takes every run type and action through its
  history and its `run_updated` events, and reaches the timers, the
  reap and the preparing timeout by moving time on for one run or
  worker; `TestAccCaptures` skips the six captures it stands in for as
  awaited.
- `test/acceptance/features/state/` holds the state management features:
  `backend.feature`, `import.feature`, `rollback.feature` and
  `external_access.feature`, each with real Terraform and OpenTofu;
  `urls.feature`, with no tool, which moves time on for a signed URL by
  signing its token again with an earlier expiry and for an upload by
  moving its row back; `retention.feature`, with real Terraform, which
  moves time on for a stack's state versions as the runs steps do for a
  run; and `terragrunt_units.feature`, with real Terragrunt and pinned
  Terraform and OpenTofu: all units with a workspace per unit, or the
  project root's unit alone in the default workspace. It checks runtime
  mode overrides, the omitted-key default, malformed runtime refusals and
  a missing root unit; single-unit plans use a saved-plan fallback when
  the pinned Terragrunt writes no JSON directory outside run-all.
  Its dependent-unit outlines use `network` and `app`, with `app` reading
  `network`'s output. Mocks allow `init`, `plan` and `validate`: explicit
  initialization needs mocks before the dependency has outputs. Planning
  reaches two additions without a cross-unit `show`, and confirmation
  applies both units with real dependency outputs, two state versions and
  no recorded stack outputs until P20. A commit whose mocks allow `init`
  and `validate`, but not `plan`, fails planning with Terragrunt's
  missing-outputs diagnostic and writes no state version. Both outlines
  run on Terraform and OpenTofu.
  `vendors/terragrunt.feature` holds a Terragrunt stack's
  settings and runs. `TestAccCaptures` skips C106, C107, C108, C109, C110,
  C112, C113 and C114 as awaited against them.
- `test/acceptance/features/vendors/` holds each vendor's runs:
  `pulumi.feature`, `cloudformation.feature`, `kubernetes.feature` and
  `ansible.feature`, each a tracked run with its changes, plan policy input
  and outputs, a proposed run, a task and, but for Ansible, a destroy run;
  and `sanitization.feature`, each vendor's plan policy input compared
  through `sanitized`. `TestAccCaptures` skips C32, C185, C188, C189,
  C295, C296, C297, C299 and C300 as awaited against them and
  `vendors/terragrunt.feature`. C192 is recorded; its offline hash check runs
  now, and REST simulation replay awaits #663.
- `TestUnitStoreRelay`, `TestUnitStoreRelayLatency`,
  `TestUnitWriteRefusals` and `TestUnitParseStress`
  (`test/acceptance/internal/harness`) prove the stress: a refusal share
  of 1 refuses every signed upload, and every signed read of a saved
  workspace or an uploaded archive, with a skewed store's `403`, a share
  of 0 refuses none and 0.2 every fifth upload from the fifth and every
  fifth read from the first, each counted, unsigned requests and a signed read of a log pass with their
  `Host`, the latency holds each request, and the counts land in
  `store-refusals.json` with their total.
- `make verify-parity` and the state check run in the `parity` job; the
  existing `api/reference_spec.feature` and `api/bundle.feature` keep running
  in the `core` parallel job partition.
- The `Quality gate` job lists in its `needs` every job that gates a merge
  above, and none of the informational ones. `main` has no
  ruleset and no merge queue; by practice a pull request merges once
  `Quality gate` and `✅ Validate PR Title` pass on a run of a branch that
  is up to date with `main`.
- `make test` uses only the flags Go's test cache accepts, so a second
  run of an unchanged tree reports every package `(cached)`; the job
  summary of `unit` counts the packages that ran and those the cache
  skipped.
- `coverage` passes on a pull request that runs one feature, with every
  other feature's coverage taken from `main`'s baseline, and fails when
  the baseline is replaced by an empty one.
- `TestAccFeatures` fails before the first gherkin feature scenario when
  `INFRAWEAVE_LAB_MANIFEST` is set.
- `TestUnitImports` fails a package under `test/` that imports
  `internal/devtools`, and `test/deps` importing `test/lab/capabilityprofile`.
- `TestUnitObjectstoreGaps` ties each emulator skip to a check of
  `object-storage-drivers`.

## References

- [01 section 12](../reference/01-spacelift-landscape.md#12-the-specification-reference-as-parity-oracle): the parity oracle.
- [05 section 7](../reference/05-terraform-provider.md#7-later-provider-parity-in-deployci): provider parity.
- [06 section 8](../reference/06-spacectl-and-clients.md#8-what-an-infraweave-cli-must-cover): CLI capabilities.
- [26 section 1.2](../reference/26-scope-and-tiers.md#12-availability-states): availability states.
- [30](../reference/30-open-questions.md#captures-needed): captures.
- <https://github.com/cucumber/godog>
- <https://github.com/testcontainers/testcontainers-go>
- Emulators: [RustFS](https://github.com/rustfs/rustfs),
  [fake-gcs-server](https://github.com/fsouza/fake-gcs-server),
  [Azurite](https://github.com/Azure/Azurite).
- GitHub OIDC: <https://docs.github.com/en/actions/security-for-github-actions/security-hardening-your-deployments/about-security-hardening-with-openid-connect>
- <https://pkg.go.dev/testing/synctest>
