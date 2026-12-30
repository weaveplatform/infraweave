# Test strategy

This directory records, for each platform capability profile, what it
proves, when it runs, what selects it and what counts as a pass. It
describes the target. The one place that says what works today is the
[Today](#today) table below. Decision
[0016](../research/decisions/0016-testing-and-acceptance.md) holds the
rules every platform capability profile shares and the decisions behind
them: test dependency kinds, the harness, the evidence rule, selection,
the gate and the coverage gate. [infraweave-lab.md](infraweave-lab.md) is
the design of `infraweave-lab`, the tool every acceptance run goes
through: its model, every command and setting, when to use each, and the
rules decided for it.

## Today

Each row is a gap between the [catalogue](#platform-capability-profiles)
and `main`, with the tickets that close it. The pull request that closes
a gap deletes its row, under the done rule in
[0016](../research/decisions/0016-testing-and-acceptance.md#migration-to-infraweave-lab-and-the-done-rule).

| Component | Target | Today | Closed by |
|---|---|---|---|
| Cloud hosting environments | `infraweave-lab run --hosting-environment aws\|azure\|gcp` provisions one deployment and three worker clusters and runs every capability profile | `managed-cloud-platform` is registered and `up` provisions it; the Quality gate's `cloud-controls` job proves it for all three hosting environments on the fake provider; `run` runs a hosting environment's capability profiles on one deployment, provisioned and torn down once, which the same job proves with the hosting environment's capability profiles under a stand-in `go test`; the `run-sources` stage creates each run's private source repository and teardown destroys it, proven on the fake provider, and a cloud run's gherkin feature scenarios push to it and clone it through the hosting environment's test GitHub App; `cloud-hosting-environments.yml`'s `<cloud> · managed-cloud-platform` jobs run the selected capability profiles of each hosting environment on one deployment, the three at the same time, each on its own App; aws is proven live with every capability profile ([run 52019751263](https://github.com/weaveplatform/infraweave/actions/runs/52019751263), 2026-12-27); no live run of azure or gcp | CLOUD-23 (#1277), CLOUD-24 (#1278), CLOUD-25 (#1279) |
| Onboarding | each cloud run onboards its hosting deployment through the Dex its hosting root runs, and offboards it at teardown | `managedcloudplatform` onboards the hosting deployment and offboards it at teardown, proven by `controls managed-cloud-platform` on the fake provider; no cloud run has onboarded one | CLOUD-23 (#1277) |
| Worker pools | each cloud run attaches every worker pool cloud to its deployment, and removes the setup at teardown | `managedcloudplatform` attaches them and removes the setup at teardown, proven by `controls managed-cloud-platform` on the fake provider, a loopback cluster API and a recorded kubectl; no cloud run has attached one | CLOUD-23 (#1277) |
| `object-storage-drivers` | through `infraweave-lab`, weekly-if-changed, one approval per run | `cloud-hosting-environments.yml` runs `infraweave-lab run --hosting-environment <cloud> --capability-profile object-storage-drivers` each Monday for each hosting environment whose capability profile file's inputs changed, as `writer` then `deleter`; no run on `main` has passed yet | CLOUD-22b (#1276) |
| `key-encryption-keys` | through `infraweave-lab`, weekly-if-changed, one approval per run | `cloud-hosting-environments.yml` runs `infraweave-lab run --hosting-environment <cloud> --capability-profile key-encryption-keys` each Monday for each hosting environment whose capability profile file's inputs changed, as `ci`; no run on `main` has passed yet | SAFETY-10 (#1254), CLOUD-17b (#1260) |
| `cross-cloud-workers` | proven on three clouds, a disrupted cloud's work never rerouted | the worker grant, two pools in one EKS cluster, concurrent runs on all four pools, a run on each cloud's pool, and a stopped cloud's run kept unclaimed and never rerouted are gherkin feature scenarios on the deployed target, `--worker-pool-cloud` narrows them, and placement is read from the pools' Worker resources; `--fips` deploys every server and worker controller in mode `only` and holds each one's start line to the test binary's certified module in `evidence/fips.json`, proven on the fake provider; no cloud run has run them | CLOUD-23 (#1277), CLOUD-24 (#1278), CLOUD-25 (#1279) |
| `deployed-server-journeys`, `vcs-provider-integration` on the clouds | run against the cloud deployment; gitlab through a group on gitlab.com | `deployed-server-journeys` is listed on `aws`, `azure` and `gcp` and runs on the deployed target of the cloud deployment, its leftover spaces failing it, proven on the fake provider; `vcs-provider-integration` is listed on the three clouds for `github`, `gitlab` (the test group on gitlab.com), `bitbucket-cloud` and `azure-devops`, each provider a phase against the deployment's public URL, proven on the fakes; both are proven live on aws; no live run on azure or gcp | CLOUD-19a (#1266) to CLOUD-19c (#1268), CLOUD-23 (#1277) to CLOUD-25 (#1279) |
| `cloud-credential-federation` | all 27 combinations (three credential issuing paths × three worker pool clouds × three run deploys into clouds) proven; none excluded | each hosting environment's capability profile file declares the 27-combination grid; a run applies the `credential-federation` root of each run deploys into cloud after attach, writes the relying parties into the manifest, records `combinations.json` and `audit.json` from the steps' `admissions.json`, and fails naming each missing combination, proven by `controls managed-cloud-platform` on the fake provider, where all 27 are proven by the gherkin feature file's 54 rows, which run green on the local machine; proven live on aws with a cloud audit record for each combination into aws and gcp ([run 52141605615](https://github.com/weaveplatform/infraweave/actions/runs/52141605615), 2026-12-27); no live run on azure or gcp | FEDERATION-01 (#1281) to FEDERATION-13 (#1288), DEPLOY-06 (#1773) to DEPLOY-08 (#1775), DEPLOY-09 (#1292) to DEPLOY-12 (#1295) |
| Cloud coverage | cloud runs feed `main`'s baseline | `infraweave-lab run --coverage` deploys the `-cover` images `--cover-images` names, the `images.json` of a preview publication of `server-image.yml` and `worker-artifacts.yml`; after each capability profile it restarts the server's tasks, fetches their coverage from the deployment's bucket, archives each worker controller Pod's through `kubectl exec infraweave-coverflush archive`, and merges both into `cover-<hosting environment>-<capability profile>`, one baseline entry each; the `cloud-controls` job proves it on the fake provider; the aws adapter collects it from ECS Fargate, the azure adapter from Container Apps and the gcp adapter from Cloud Run | CLOUD-21a (#1270) to CLOUD-21e (#1274) |
| Cloud cleanup without a human | reaper every two hours; budget alerts (50 USD a month on each cloud, 15 USD a day on aws) | the `budget-alerts/<cloud>` roots; `infraweave-lab reap` decides, tears down and deletes directly on aws, azure and gcp, and `cloud-resource-reaper.yml` runs it at minute 17 of every second hour | SAFETY-04 (#1203) to SAFETY-08 (#1222) |
| Stress and upstream release index runs | catalogue rows not settled (owner decision 12) | job `stress` of `nightly.yml`, whose list of parallel job partitions is written by hand; `vendors-upstream.yml`; `postgres-next` takes its matrix from the `postgresNext` key of `product-feature-acceptance.yaml` and `go-acceptance-packages.yaml` (`infraweave-lab matrix postgres-next`), and its change check lists its packages and paths by hand | a later ticket |

## The vocabulary guard

`make docs-check` holds two places to the [glossary](../../GLOSSARY.md#testing)'s
test vocabulary (`internal/devtools/docscheck/vocabulary.go`):

- **The taxonomy's documents and tags.** The prose of `docs/testing`,
  of `docs/implementation`'s definition of done and FIPS CI budgets, of
  decision 0016 and of the glossary's Testing section, and the gherkin
  feature tags of `test/acceptance/features`.
- **The product surface.** `api/src`, `cmd`, `internal` outside
  `internal/devtools`, `pkg`, `deploy/helm`, `test/acceptance` and
  `test/fixtures/federation`, read line by line: there the cloud ID is
  `gcp`.

It does not read `infraweave-lab`'s Go code, `test/lab`, `test/terraform`,
the workflows and actions, the Makefile or the test diagrams. The words
the vocabulary retires that are left there are other systems' strings or
`infraweave-lab`'s own behaviour, such as an HCL address, a JSON field or a step
id, which a rename would break. A document quotes such a string through a
quoted-code form of `vocabulary.go`, and a markdown line that names a
retired word on purpose ends in `<!-- vocabulary:allow -->`; a form or a
marker that allows nothing is itself a finding.

## Test dependency kinds

A go test function's name states what it needs, and so where it can run.
`TestUnitRepositoryTestNames` (`internal/devtools/docscheck/testnames_test.go`) accepts exactly these three
prefixes.

| Kind | Needs | On a pull request | Runs |
|---|---|---|---|
| `TestUnit` | nothing outside the test process | every package, on Go's test cache from `main`, which skips the unchanged, when Go code changed; only the packages that read a changed file, on Linux, when nothing else did; the repository-wide `TestUnitRepository*` of docscheck in the docs check, always | on Linux, macOS and Windows |
| `TestAcc` | only Docker on the runner: testcontainers, the binary built from the checkout, and emulators | native packages as unit packages are; `TestAccFeatures` per feature file the test selection selects | native packages as `infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages`, the one platform capability profile that runs Go packages; `TestAccFeatures` against the process target, in its parallel job partitions, for platform capability profiles on `local-testcontainers` only |
| `TestE2E` | infrastructure `infraweave-lab` provisions, or a live service | only a platform capability profile whose provisioned test infrastructure runs entirely on the runner, when the test selection selects it | see below |

A `TestE2E` go test function fails, and never skips, when a prerequisite
is missing. A version control provider its capability profile file
declares optional reports as skipped, never as passed.

- **On the runner.** A platform capability profile whose provisioned test
  infrastructure runs entirely on the runner
  ([`local-docker-services`](provisioned-test-infrastructure.md#local-docker-services)
  or [`local-k3s-cluster`](provisioned-test-infrastructure.md#local-k3s-cluster):
  [`policy-workflows`](policy-workflows.md),
  [`kubernetes-worker-execution`](kubernetes-worker-execution.md) and
  [`deployed-server-journeys`](deployed-server-journeys.md) on `local-machine`)
  runs on a pull request when the test selection selects it.
- **Outside infrastructure.** A platform capability profile that needs
  managed clouds, live version control providers or chat services, or real
  buckets and keys never runs on a pull request.
  [`vcs-provider-integration`](vcs-provider-integration.md) on `local-machine` runs
  nightly when something it covers changed, and so does
  [`chat-service-integration`](chat-service-integration.md);
  [`object-storage-drivers`](object-storage-drivers.md),
  [`key-encryption-keys`](key-encryption-keys.md)
  and the other capability profiles of the cloud hosting environments run
  weekly, approved once per run, when something they cover changed, and
  always before each release and on dispatch.

Each capability profile file declares its provisioned test infrastructure
and Terraform roots. Platform capability profiles on
`local-testcontainers` run the feature files through `TestAccFeatures`,
which refuses a deployment manifest. Every capability profile on other
provisioned test infrastructure (`local-docker-services`,
`local-k3s-cluster`, `hosted-vcs-providers`, `hosted-chat-services` and
`managed-cloud-platform`) runs the same feature files through `TestE2EFeatures`, whether its server
is a process from the build or a deployed image, and a missing
prerequisite fails it.

The version control providers' source contracts are
`TestE2E<Provider>SourceContract`. The real-cloud object store, KEK and
signer tests are `TestE2E` go test functions, run on
`bootstrapped-cloud-resources`: `TestE2ES3Cloud`, `TestE2EGCSCloud`,
`TestE2EAzureBlobCloud` and the `TestE2E…Live` KEK and signer tests.

## Platform capability profiles

| Hosting environment | Platform capability profile | Provisioned test infrastructure | Run trigger cadence | Page | Entry point |
|---|---|---|---|---|---|
| (none) | `go-unit-tests` | none | pull-request | [go-unit-tests.md](go-unit-tests.md) | `make test` |
| local-machine | `go-acceptance-packages` | local-testcontainers | pull-request | [go-acceptance-packages.md](go-acceptance-packages.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages` |
| local-machine | `product-feature-acceptance` (parallel job partitions `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`, `runs`, `integrations`, `identity`, `core`) | local-testcontainers | pull-request | [product-feature-acceptance.md](product-feature-acceptance.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition <parallel-job-partition>` |
| local-machine | `policy-workflows` | local-docker-services | pull-request | [policy-workflows.md](policy-workflows.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile policy-workflows` |
| local-machine | `kubernetes-worker-execution` | local-k3s-cluster | pull-request | [kubernetes-worker-execution.md](kubernetes-worker-execution.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile kubernetes-worker-execution` |
| local-machine | `deployed-server-journeys` | local-docker-services and the pull request's `-cover` server image, the bake file's `server-cover` target | pull-request | [deployed-server-journeys.md](deployed-server-journeys.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile deployed-server-journeys` |
| local-machine | `scim-protocol-compliance` | local-testcontainers | pull-request | [scim-protocol-compliance.md](scim-protocol-compliance.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile scim-protocol-compliance` |
| local-machine | `vcs-provider-integration` (five version control providers; `bitbucket-data-center` optional) | hosted-vcs-providers | nightly-if-changed | [vcs-provider-integration.md](vcs-provider-integration.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration --version-control-provider <provider>` |
| local-machine | `chat-service-integration` (`slack`) | hosted-chat-services | nightly-if-changed | [chat-service-integration.md](chat-service-integration.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile chat-service-integration --chat-service <service>` |
| aws, azure, gcp | `object-storage-drivers` | bootstrapped-cloud-resources | weekly-if-changed | [object-storage-drivers.md](object-storage-drivers.md) | `infraweave-lab run --hosting-environment <cloud> --capability-profile object-storage-drivers` |
| aws, azure, gcp | `key-encryption-keys` | bootstrapped-cloud-resources | weekly-if-changed | [key-encryption-keys.md](key-encryption-keys.md) | `infraweave-lab run --hosting-environment <cloud> --capability-profile key-encryption-keys` |
| aws, azure, gcp | `deployed-server-journeys` | managed-cloud-platform | weekly-if-changed | [deployed-server-journeys.md](deployed-server-journeys.md) | `infraweave-lab run --hosting-environment <cloud> --capability-profile deployed-server-journeys` |
| aws, azure, gcp | `cross-cloud-workers` (three worker pool clouds at once) | managed-cloud-platform | weekly-if-changed | [cross-cloud-workers.md](cross-cloud-workers.md) | `infraweave-lab run --hosting-environment <cloud> --capability-profile cross-cloud-workers` |
| aws, azure, gcp | `cloud-credential-federation` | managed-cloud-platform | weekly-if-changed | [cloud-credential-federation.md](cloud-credential-federation.md) | `infraweave-lab run --hosting-environment <cloud> --capability-profile cloud-credential-federation` |
| aws, azure, gcp | `vcs-provider-integration` (`github`, `gitlab`, `bitbucket-cloud`, `azure-devops`, one phase each) | managed-cloud-platform | weekly-if-changed | [vcs-provider-integration.md](vcs-provider-integration.md) | `infraweave-lab run --hosting-environment <cloud> --capability-profile vcs-provider-integration`, narrowed by `--version-control-provider <provider>` |

The [provisioned test infrastructure](provisioned-test-infrastructure.md)
page says what each value stands up, from which Terraform root, and how it
is removed.

The next-PostgreSQL run (job postgres-next of nightly.yml, named
`postgres=next`) is declared by the `postgresNext` key of the files it
covers: `product-feature-acceptance.yaml` names the
parallel job partitions it runs, `core` and `identity`, and
`go-acceptance-packages.yaml` runs whole. The schema refuses an unknown or
repeated parallel job partition and a capability profile off
local-machine's `local-testcontainers`, and `infraweave-lab matrix postgres-next` prints
the job's matrix from them. The stress run (job stress of nightly.yml,
named `stress=true`) and the upstream release index run
(vendors-upstream.yml) have no row yet. The one-time cloud roots and the secrets they produce are
in [bootstrap.md](bootstrap.md), applied with
`infraweave-lab bootstrap <root>`.

Each capability profile's page has the same sections: what it proves,
hosting environments, run trigger cadence, selection, provisioned test
infrastructure and prerequisites, entry point, system under test,
evidence, cleanup and readback, pass, skip and fail rules, cost and
approval, and owning tickets. Every capability profile file under
`test/lab/hosting-environments/<hosting-environment>/` has its page,
named after it, which `make docs-check` holds.

## Selection

A test whose inputs did not change is not run again. Two mechanisms
decide what changed.

**Go's test cache decides packages.** Every CI job that runs a test restores Go's build
and test cache from `main`, for its own operating system. `go test` skips
a package whose test binary, the files its tests opened and the
environment variables they read are unchanged, and replays its result and
its `-coverprofile`. That decides every unit package and every native
`TestAcc` package on Linux, macOS and Windows alike: each system's job
runs `./...` on its own cache when the test selection's Go tests mode is `all`. Go keys an opened file by its size and
modification time, so CI sets each checked-out file's modification time to
a time derived from its content, the same in a pull request's run and in
its squash merge on `main`, and every directory's to one fixed time; with
the checkout's own times, every test that opens a file would run again. A test that builds a
program and runs it stats every main-module file the build reads, through
`test/buildinputs`, so a change to the program runs it again though its
test binary does not link the program. The test commands use only the
flags the cache accepts: `-count=1` or `-shuffle` would turn it off for
the whole run, so CI never shuffles. The cache `main` publishes holds the
entries the landed run used or wrote and every output those entries name,
so a package that reran there replays in the next pull request.

**`infraweave-lab select-tests` decides the rest.** One selector reads the diff
and prints one test selection for what the cache cannot see: the
parallel job partitions `TestAccFeatures` runs, the capability profiles, the images
and FIPS. It also decides whether each Go job runs at all. Each entry carries
the reason it was selected. CI fans out from the test selection, and a developer
runs the same command locally.

- **Base.** The test selection diffs the pull request's head against its merge-base
  with `main`, reading the read map of the merge-base's record. The record
  of a `main` commit `C` is, in this order: the `selection-maps-<C>` and
  `coverage-baseline-<C>` artifacts a run on `main` of this repository
  uploaded (published; a run of any other branch or a fork never counts);
  else the `selection-maps-<M>` and `coverage-baseline-<M>` artifacts of
  the successful pull-request run of the pull request that landed as `C`
  whose `test-selection` artifact names a merge commit `M` with `C`'s tree (landed);
  else none. A landed run whose test selection was not due to record the read map
  or the coverage, as a documentation change's, uploads neither: `C`'s
  tree then holds what its first parent's record describes, and the
  record takes that parent's artifact, at most 3 parents deep; an
  artifact that was due and is missing leaves `C` no record. The test selection
  takes the record of the nearest first parent of the merge-base that has
  one, the merge-base first, looking for a landed record on the first 3
  and a published one on up to 50. The maps and the coverage baseline
  describe the tree they were recorded on, so the diff starts there: at
  the merge-base, while the Publish workflow is still running too, since
  the landed run recorded the merge-base's tree. A merge-base no run
  tested, as a pull request merged behind `main` or with a red or
  unfinished run, or a direct push, has no record until the Publish run of
  its push records it, below; without one, the test selection diffs from the
  nearest recorded ancestor `A`, selects what `A..merge-base` changed as
  its own, and says `no pull request run recorded <merge-base>; selecting
  from <A>`. That never selects less than a diff from where the maps were
  recorded, and the widening ends with the next record of `main`.
  A merge-base no passing pull-request run tested is recorded by the
  Publish run of its push, which runs the gate on it, and a pull request
  merged before its own run passed is recorded when that run passes.
  Before it selects, `test-selection` runs
  [`infraweave-lab maps wait`](infraweave-lab.md#infraweave-lab-maps-wait),
  which waits for the landed run, at most 45 minutes after it started
  (`readmap.LandedBound`), and, when that run leaves no record of the
  merge-base, for the Publish run, at most 45 minutes after it started;
  then the test selection diffs from the merge-base with its record. It
  does not wait for a merge-base that has a record or whose push has no
  Publish run; a Publish run that ends without the record, as when the
  gate failed on the pushed commit, a bound that passes and a read of
  GitHub that fails leave the test selection as above, diffing from `A`.
  Its line in the job summary names the outcome, the runs and how long it
  waited: `Selection maps wait: not needed: ...`, `... landed run <run>
  of pull request #<n> passed; ...`, `...; publish run <run> recorded
  <merge-base> on the push, ...`, `... ran out: ...` or `...; publish run
  <run> ended without recording <merge-base>; ...`.
- **Change classes.** The test selection labels a change by its paths, as `class`:
  `release-only` when every changed path is one of release-please's files
  (`CHANGELOG.md`, `.release-please-manifest.json`), `documentation-only`
  when every one is a release-please file, a path under `docs/` or a
  `*.md` file at the root, and none otherwise. It also says whether the
  pull request is release-please's, by its head branch,
  `release-please--*`. Nothing selects by either: they are reported for
  the jobs that run on release-please's pull request alone. A release
  pull request changes only `CHANGELOG.md` and
  `.release-please-manifest.json`, neither a test input, so it runs
  `test-selection`, the docs check and the gate; the worker chart's `version` and
  `appVersion` stay `0.0.0` in the tree, and publishing stamps the
  release's version into both when it packages the chart. A documentation
  change that no test reads selects nothing, and its run is the same.
- **Parallel job partitions.** The test selection selects whole
  parallel job partitions; nothing is recorded per feature. A changed
  feature file selects each parallel job partition that places one of its
  gherkin feature scenarios. Every parallel job partition is selected by a change
  to another file of the features' test binary's directory, to a package
  the features' test binary links, to a package a shipped binary under
  `cmd/` links, since the harness builds and runs those binaries, or to a
  file the features' test binary read, as main's read map records. A
  package neither binary links selects none. Every parallel job partition
  is also selected by a change to
  `test/lab/hosting-environments/gherkin-placement.yaml`, which decides
  the job each gherkin feature scenario runs in, and to the capability
  profile file or `environment.yaml` of the capability profile placed in
  them. A selected
  parallel job partition runs whole; one with nothing selected does not start. The
  grain follows [the selection measurement](../implementation/selection-measurement.md):
  the median product commit selected every feature at feature grain too.
- **Capability profiles.** Each capability profile file declares its
  `provisionedTestInfrastructure` (`local-testcontainers`,
  `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers`,
  `hosted-chat-services`, `managed-cloud-platform` or `bootstrapped-cloud-resources`) and the
  Terraform roots it applies, `terraformRoots`; a `managed-cloud-platform`
  capability profile applies the roots of its hosting environment's
  `environment.yaml`. A capability profile whose
  infrastructure runs on the runner (`local-testcontainers`,
  `local-docker-services` or `local-k3s-cluster`) is selected when it
  runs a changed feature file, or when its capability profile file, its
  hosting environment's `environment.yaml`, a listed root, or its
  infrastructure's package or a package that one links changes; a changed
  capability profile file counts as no source of the packages that embed
  it. One that runs gherkin feature scenarios is also selected by a change
  to `gherkin-placement.yaml`, or one the features' test binary or a
  shipped binary under `cmd/` links, or the features' test binary read. A
  capability profile whose
  `target` is `deployed` runs the server image, so it is also selected
  when the test selection selects the `server` image or
  `internal/devtools/lab/deployedserver`, which deploys that image, or a
  package it links changes. A capability profile that needs outside
  infrastructure is never selected.
- **Images.** Each image a gate job builds is an entry named by its bake
  target, which `internal/devtools/image` lists from
  `deploy/docker-bake.hcl` without Docker: `server` (job `server-image`)
  is selected by its Dockerfile; `worker` (job `worker-artifacts`) by its
  Dockerfile, `deploy/helm/` and `deploy/images/images.lock.json`; both
  by a source of `cmd/infraweave`, which they copy, or of a package it
  links; each `runner-<kind>` (job `images`) by its directory under
  `deploy/images/`, `deploy/images/contract.sh`, `deploy/images/tests/`
  and a change to `deploy/images/versions.json` in any key but
  `revision` or that does not advance `revision`. Any other path the
  runner image recipe hashes that no runner image's inputs hold, such as
  a `tests/` directory elsewhere under `deploy/images/` or a
  `runner-<kind>/` directory without a bake target, selects every runner
  image, so the test selection job's revision check, which runs when a runner image
  is selected, runs on every recipe change it could refuse. Every image is also selected by the bake file and by a
  source of `tools/infraweave-image/` or a package it links. The
  `-cover` targets have no entry: the capability profiles that run them
  are selected as above. The runner image lock and the notes select no
  runner image, and a change that only advances `revision`, which every
  runner recipe change makes, none. The test selection's `runnerImages` is the matrix of
  every candidate of `versions.json` whose kind is selected, at its
  default and approved other versions, which the gate's `images` job
  builds; on `main`, `runner-images.yml` still publishes every runner
  image when the one recipe changes.
- **FIPS.** The FIPS shards are selected only when a change touches
  `go.mod` or `go.sum`, a package that imports a `crypto/...` or
  `golang.org/x/crypto/...` package directly, or the build flags (the
  `Makefile`, the gate workflow and the actions it uses). They then run
  the same selection as their non-FIPS jobs.
- **Go jobs.** A Go job runs only when one of its inputs changed:
  - `tests` (unit and native), in one of three modes: `all` when a path
    lies in a package's directory or a run-everything rule fired, every
    package on the three systems; `packages` when no path lies in a
    package's directory and some match a package's recorded reads, those
    packages alone, on Linux, with native when one of them has `TestAcc`
    tests; `none` otherwise;
  - `build` (cross-compile, govulncheck): a package's source;
  - `lint`: a Go file, `test/depguard/`, `test/terraform/`,
    `.github/golangci-lint-version` or `.golangci.yml`.

  In mode `all`, unit and native run together, every package on the
  cache, and both pack the cache they used, so a system's published cache
  is never packed from only some of its jobs. In mode `packages`, no Go
  code changed and every other package would replay: the run vets
  nothing, packs no cache and uploads no unit coverage, since a profile of
  the listed packages alone must not replace the baseline's. A docs change
  that no test reads runs no Go job.
- **Checks.** `check:workflows`, actionlint over the workflows in the
  `workflows` job, runs for a change under `.github/workflows/` or
  `.github/actions/`. A workflow other than the gate workflow, and an
  action the gate workflow does not use, select that check and, through
  the read map, the Go tests of the packages that read the file.
  `check:reference`, `make verify-reference` in the `reference` job, runs
  for a change under `api/`, `docs/data/`, `docs/research/reference/` or
  `internal/access/api/`, under `tools/specref/`, or to a package
  `tools/specref` links. `check:generated`, `make verify-generate` in the
  `generated` job, runs for a change to what `make generate` reads or
  writes: under `api/`, `docs/data/`, `internal/platform/gen/`,
  `internal/agent/wire/`, `pkg/client/` or
  `internal/platform/runnerimages/`; `docs/implementation/tiers.md`,
  `internal/features/catalogue.gen.go`, `internal/access/api/actions.yaml`
  and `actions.gen.go`; the worker chart's `crds/workerpools.yaml`,
  `values.yaml` and `values.schema.json`; and `deploy/images/versions.json`,
  `images.lock.json`, `runner-ansible/requirements.lock` and each runner
  image's `Dockerfile`; and for a change under, or to a package linked by,
  one of the generators `make generate` and `make bundle` run
  (`tools/openapi-bundle`, `tools/stubgen`, `tools/specref`,
  `tools/dataview`, `tools/workerchart`, `tools/infraweave-image`).
  `oapi-codegen`'s version is in the `Makefile`, which selects everything.
  Tests in `internal/devtools/lab/testselection` hold the lists to the `Makefile`'s
  recipes, to `specref`'s products and to the tree.
- **Non-Go files.** Tests read repository files only through
  `test/repofiles` (see [go-unit-tests.md](go-unit-tests.md#repository-reads)). A package
  whose tests read a changed file runs again through the cache. A file the
  acceptance test binary read, step code's reads included, selects every
  parallel job partition, as main's read map records. The read map keeps
  each recording job's reads apart, so a job whose tests Go's cache
  replayed, or that did not run, keeps what it last recorded. The
  repository-wide tests, docscheck's `TestUnitRepository*`, read the
  whole tree, so they run once, in the docs check, and record no reads;
  the unit jobs skip them. A diagram-only change therefore selects
  nothing. A path nothing reads selects nothing.
- **Everything.** The test selection selects everything when any of these change or
  are missing: `go.mod` or `go.sum`, the `Makefile`, which holds every
  job's flags, `.testcoverage.yml`, which decides the verdict of a job
  that reads every package, the selector itself
  (`internal/devtools/lab/testselection`), whose defect would under-select without
  a sign, the gate workflow and the local actions and reusable workflows
  it uses, or the read map. The gate workflow is a changed workflow with a
  job named `Quality gate`, read at the head, or at the base when the head
  deleted it, or one that does not parse; what it uses is every
  `uses: ./…` its jobs and steps reach, through the composite actions and
  reusable workflows they name. When a workflow or a used action cannot be
  followed, or no workflow is the gate, every changed workflow and local
  action counts as used. Anything the test selection
  cannot attribute also selects everything: a base or head that does not
  resolve, a `go list` failure, a feature it cannot parse or place.
  Everything is every parallel job partition, every runner-local capability profile, every image,
  FIPS, every Go job and every check, each with the rule as its reason; Go's cache
  still decides the packages. None of these is an error exit.

The test selection is JSON, `schema: 8`; `infraweave-lab` refuses a test selection of another
schema:

```json
{
  "schema": 8,
  "base": "<merge-base commit, or the recorded ancestor the diff starts at>",
  "head": "worktree",
  "maps": "<commit the read map was recorded at, or null>",
  "unrecorded": "<merge-base no run recorded, or null>",
  "everything": null,
  "features": {"parallelJobPartitions": [{"name": "core", "reasons": ["the shipped binary ./cmd/infraweave links ..."]}]},
  "capabilityProfiles": {"entries": [{"name": "local-machine/policy-workflows", "reasons": ["the shipped binary ./cmd/infraweave links ..."]}]},
  "images": {"entries": [{"name": "server", "reasons": ["the image's binary links ..."]}, {"name": "worker", "reasons": ["the image's binary links ..."]}]},
  "runnerImages": [],
  "fips": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go, whose package imports crypto/aes, crypto/cipher"]},
  "go": {
    "tests": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go in package .../kek"]},
    "build": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go, a source of package .../kek"]},
    "lint": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go"]}
  },
  "checks": {
    "workflows": {"selected": false, "reasons": [], "reason": "no changed path is under .github/workflows or .github/actions"},
    "reference": {"selected": false, "reasons": [], "reason": "no changed path is under api, docs/data, ..."},
    "generated": {"selected": false, "reasons": [], "reason": "no changed path is under api, docs/data, ..."}
  }
}
```

`everything` is `null` or `{"rule": "<base|head|path|go-list|features|maps>",
"detail": "..."}`. Without FIPS, `fips` is `{"selected": false,
"reasons": [], "reason": "..."}`, and so is each Go job it skips.
`--format text` prints the same, and
`--explain <parallel job partition|capability-profile|image|fips|tests|build|lint|check:workflows|check:reference|check:generated|path>`
prints the chain of reasons behind an entry.
The read map's format is in [go-unit-tests.md](go-unit-tests.md#repository-reads).

A selection miss is a test the test selection should have selected and did not.
When a job of a pull request fails, and no newer push has superseded the
run, the `miss report` job runs each failed feature again on the pull
request's base, in the capability profile, parallel job partition and
FIPS mode it failed in, and
`infraweave-lab misses` compares the results. One that fails on the base
the same way is a confirmed miss of an earlier change: `main` is red, and
is fixed before anything else merges. The same way means that a
gherkin feature scenario fails on both sides in the same step, by
keyword, text and line, and that step is one of the feature's own that
ran past setup. A failure in setup comes before the feature's own steps:
a Before hook, or a dependency a tag names, such as `@postgres`, that
the Docker daemon would not start, as when a registry refuses the
runner's login. A feature whose every failure on either side
is in setup is not confirmed, failed in setup; one that fails elsewhere
on the base is not confirmed, failed differently on the base. The report
lists both below the confirmed misses, and neither files an issue: a
runner's outage fails the pull request and its base alike and says
nothing of `main`. Every confirmed miss is a bug in the
selector, fixed in the selector's code so the change that broke it
selects it; no path joins a map. Each confirmed miss opens a
`selector-miss` issue, labelled `area:testing` and `bug`, or comments on
the open one. Nothing reruns on
a schedule to look for misses.

**A scheduled run decides from its capability profile file.** A
capability profile that never runs on a pull request runs on its
schedule only when one of its inputs changed since its last pass on
`main`; a run from another branch, such as a `cloud-run/` branch, is
never that pass. `infraweave-lab changed --hosting-environment <name>
--capability-profile <name>` derives the inputs, so no workflow lists
them: the capability profile's files (its YAML, its hosting
environment's `environment.yaml` and the gherkin placement), its
Terraform roots and the local modules they source, the feature files it
runs, what its test binaries, its provisioned test infrastructure's
packages and the binaries it runs link, `go.mod` and `go.sum`, and what
`main` recorded its test binaries reading. Each reason names the changed
path and the rule that derived it. The rules over-select: a change to
anything a shipped binary links runs the job, so "if changed" means that
nothing that ships and nothing that tests it changed. `ci.Check`'s
`scheduled-derived` rule holds every scheduled `changed` step to the
form; only postgres=next, whose `postgresNext` rows name what it runs but
not the packages and paths whose change reruns it, and stress=true and
`vendors-upstream`, which have no row, list their inputs by hand. The rules are in
[infraweave-lab.md](infraweave-lab.md#infraweave-lab-changed).

## The gate

A pull request's run is the only gating run. `main` has no ruleset, so
GitHub blocks no merge; a maintainer merges only when every job of the
`Quality gate` run is green, with no exceptions. There is no merge queue. A red `main` is fixed before anything else
merges. A maintainer merges each pull request by squash, dependency
updates included; nothing merges on its own.

`quality-gate.yml` runs on `pull_request`, and on the Publish workflow's
call for a pushed commit no passing pull-request run tested, below. The
`test-selection` job comes first and runs `infraweave-lab select-tests
--head <merge commit>`, whose base is the merge-base with `main`, or on a
pushed commit `--base <the commit main moved from>`, uploads the test selection as the `test-selection` artifact and hands
each job its part:

Each test job is named for its platform hosting environment and platform
capability profile, `<hosting environment> · <capability profile>`, then
` · <dimension>=<value>` for each dimension it varies;
the `job-names` rule of `ci.TestUnitWorkflowsRunTheCatalogue` holds
every test job to that grammar. The Go unit tests are named `go-unit-tests · <dimension>=<value>`.

- `docs` (`Docs check`) runs `make docs-check`, the repository-wide
  `TestUnitRepository*` tests of `internal/devtools/docscheck`, on every
  pull request, beside `test-selection` and needing nothing;
- `unit` (`go-unit-tests · os=<system>`) runs the test selection's `go-tests-packages`
  on its `unit-systems`: every package on three systems in mode `all`, the
  packages that read a changed file on `ubuntu-latest` in mode `packages`,
  each on the cache restored from `main`; `go-acceptance-packages`
  (`local-machine · go-acceptance-packages`) runs when the test selection's
  `go-acceptance` is true;
- `lint`, `build` and `vuln` run when the test selection selects `lint` and
  `build`;
- `workflows` (`Workflow lint`) runs `make actionlint` when the test selection
  selects `check:workflows`, for a change under `.github/workflows/` or
  `.github/actions/`;
- `reference` (`Spacelift reference up to date`) runs
  `make verify-reference` when the test selection selects `check:reference`, and
  `generated` (`Generated code up to date`) runs `make verify-generate`
  when it selects `check:generated`;
- `cloud-controls` (`managed-cloud-platform controls (fake provider)`)
  runs `infraweave-lab controls managed-cloud-platform` when the test selection
  selects `check:cloud-controls`: for a change to a cloud hosting
  environment's files, the fake provider's fixture roots, the runner
  services root, or a source of the managed cloud platform's packages, of
  `internal/devtools/lab` or of a package they link. It reads no other
  output, so a Go change elsewhere leaves it skipped, and it uses no
  cloud or secret;
- the jobs that only build a tool and run no test (`test-selection`, `workflows`,
  `reference`, `generated`, `fips-only`, the coverage gate, `selection maps`
  and the publish workflow's `Find the landed run` and
  `Publish the selection maps and coverage baseline`) restore the tools
  cache, `go-cache-v1-tools-<system>-<arch>-<main commit>`, in place of the
  whole Go cache. `Publish Go's tools cache` builds `./tools/...` on Linux
  into a clean build cache on every push to `main` and saves it; a pull
  request cannot write `main`'s cache scope. A pull request that changes a
  tool's sources still builds correctly from it, since Go's build cache is
  content-addressed and a miss costs compile time alone. The `go-cache`
  rule of `ci.TestUnitWorkflowsRunTheCatalogue` allows `kind: tools` only
  to a Linux job with no `go test`, `make test` or `infraweave-lab`
  `run`/`unit` step. The run summary's `Cache transfer` table lists the
  seconds each such job spends restoring, downloading modules, running its
  longest other step and packing. The `docs` job restores the module
  downloads alone;
- `product-feature-acceptance`
  (`local-machine · product-feature-acceptance · parallel-job-partition=<parallel job partition>`)
  and `fips-tests`
  (`local-machine · <capability profile> · fips=true[ · parallel-job-partition=<parallel job partition>]`)
  take the matrices the test selection's `parallel-job-partitions` and
  `fips-parallel-job-partitions` outputs hold;
- `local-machine-capability-profile` (`local-machine · <capability profile>`)
  runs the `local-machine/policy-workflows`,
  `local-machine/kubernetes-worker-execution` and
  `local-machine/scim-protocol-compliance` capability profiles the test selection's
  `capabilityProfiles` lists, as `local-machine · policy-workflows`,
  `local-machine · kubernetes-worker-execution` and
  `local-machine · scim-protocol-compliance`, and
  `local-machine · deployed-server-journeys` runs
  `local-machine/deployed-server-journeys`, each through
  `infraweave-lab run`;
- `go-unit-tests · fips=true` and the `fips=true` jobs run when the test selection
  selects FIPS, and `fips-only` then checks each one's receipt;
- `Runner image (<candidate>, <platform>)` builds each candidate of the
  plan's `runner-images` matrix when `runner-images-any` is true, and
  holds it to its kind's contract with `infraweave-image runner contract`;
  `Worker artifacts` and `Server image` run when the test selection selects the
  `worker` and `server` images (`worker-image`, `server-image`);
- `parity`, which needs every parallel job partition's results, runs only
  when the test selection selects everything;
- `Coverage gate (≥95% total, ≥90% per package)`, when the run records
  coverage, merges the run's coverage with `main`'s baseline for what the
  run skipped or cannot run ([below](#main-only-coverage)), keyed
  `unit/<system>`, `go-acceptance-packages`,
  `capability-profile/<capability profile ID>`, one per capability profile
  and one per parallel job partition, and enforces 95% in total and 90%
  per package, as `.testcoverage.yml` sets;
- `selection maps` records the run's reads when the run records reads,
  `miss report` runs when a job failed, and `timings` writes each job's
  queue and run time when the run records reads.

The test selection's `records` says what the run is due to record: coverage when
the Go tests' mode is `all` or a parallel job partition or capability
profile is selected, reads when the Go tests run at all or one of those
is. A run that records nothing, as a documentation change's, is `test-selection`,
`Docs check` and `Quality gate`.

A job with nothing selected is skipped. The `test-selection` job writes its outputs
and its summary with `infraweave-lab select-tests --read test-selection.json --format
github-output` and `--format github-summary`: one `name=value` line per
output, among them the matrices, the booleans each job's `if` reads and
`skippable`, a JSON object that is true for each gate job the test selection lets be
skipped. `Quality gate` has one step that fails, under an expression
`test selection.GateExpression` builds from `test selection.GateJobs`, the one list where a gate
job is registered: it fails when any job it needs failed or was cancelled,
and passes a skipped job only when `skippable` says the test selection selected
nothing for it; a job with no `skippable` entry, `test-selection` and `docs`, must
succeed. When `test-selection` itself fails, no job is skippable and the gate fails.

Every run records what the next test selection reads: its `go-unit-tests · os=<system>`
and `local-machine · go-acceptance-packages` jobs set
`INFRAWEAVE_TEST_READS`, and every run of the features' test binary records
into its run directory's `reads`. Each job uploads its recording as
`reads-<name>`, the name of its `cover-` artifact with `reads-` for
`cover-`, and the `selection maps` job joins them, each kept apart as the
source it records, into `selection-maps-<merge commit>`: a source that
recorded nothing for a package, as one Go's cache replayed or a job the
plan skipped, keeps `main`'s read map entry for it. The `Coverage gate (≥95% total, ≥90% per package)` job leaves
the merged coverage as `coverage-baseline-<merge commit>`. A pull
request's Actions cache is its own, so `go-unit-tests · os=<system>`,
`local-machine · go-acceptance-packages`, `go-unit-tests · fips=true` and
the `fips=true` jobs age the cache entries restored from `main` before their
builds and pack the entries they used or wrote, with the outputs those
entries name, into `go-cache-<kind>-<system>-<arch>-<job>` at their end
([`infraweave-lab gocache`](infraweave-lab.md#infraweave-lab-gocache));
the go jobs pack only in mode `all`.

Every job that restores `main`'s Go cache restores the cache of the
commit its checkout merges into. The `test-selection` job's `merge-base` step names
it, the first parent of the merge commit, as the job's `merge-base`
output, and each job passes it to the `go-cache` action as `commit`: the
key `go-cache-v1-<kind>-<system>-<arch>-<commit>` falls back to the
newest entry of its prefix only when that commit's is missing. The pull
request's recorded base can lag behind the commit the checkout merges
into, so no job keys on it; the `go-cache` rule of
`ci.TestUnitWorkflowsRunTheCatalogue` refuses any other key, and a
workflow no pull request runs keys on the commit it runs on. When the
unit jobs run, `test-selection` then runs
[`infraweave-lab gocache wait`](infraweave-lab.md#infraweave-lab-gocache-wait),
which waits for the Publish workflow's run of the merge base to end its
`Publish Go's go cache (<os>)` job of each of the test selection's `unit-systems`,
at most 25 minutes after that run started (`gocache.PublishBound`; the
`test-selection` job's timeout of 80 minutes holds its own 10, this bound
and the landed run wait's 45). It
reads the run with the job's `actions: read`. It does not wait when no
publish run of the merge base exists or is queued, when that run's cache
jobs are skipped because the landed run packed no cache, when the run
ended without them, or when the bound has passed, and a read of GitHub
that fails ends the wait with a warning; the jobs then restore the
newest older cache. Each restoring job's summary names the commit whose
cache it restored and, for another commit's, how far it lies from the
merge base: `Go cache: restored <key>, the cache of <commit>, <n> commits
behind <merge base>: no cache of <merge base> is published.` The FIPS
jobs restore the merge base's `fips` cache when it is saved and are not
waited for: its job ends last.

On a push to `main`, `selection-maps.yml`'s `Find the landed run` finds
the landed pull request's last passing run whose tree equals the pushed commit's, and
`Publish the selection maps and coverage baseline` and
`Publish Go's <kind> cache (<os>)` publish under the pushed commit its
read map, its coverage baseline, and each system's Go build and test
cache, unpacked from its jobs' packs on a runner of that system. They run
no test. `Publish the selection maps and coverage baseline` then runs
`infraweave-lab maps check`, which fails when the newest published read map is stale or
lacks a tested package of `main`'s tree. A landed run that recorded no
read map or no coverage leaves the pushed commit its first parent's,
which `maps landed` names as `maps-from` and `baseline-from` and the job
fetches with `maps fetch` and `baseline fetch` and republishes. The
baseline it publishes also holds the newest coverage of `main`'s own runs
([below](#main-only-coverage)). A run
that packed no cache, in mode `packages`, leaves `main`'s caches as they
are. `publish` finds the run with `infraweave-lab maps landed`, the lookup
the test selection makes for a merge-base whose record is not published yet.

A push no passing pull-request run tested, as a pull request merged
behind `main` or with a red run, or a direct push, would leave `main`
without a record of its own tree, and `maps check` fails on a read map
with no entry for a package that landed since. `Record the pushed commit`
then calls `quality-gate.yml` on the pushed commit, with `head` the
pushed commit and `base` the commit `main` moved from, on GitHub's
runners: the whole gate, as a pull request's run, its test selection
diffing from the newest record at or before `base`. Its jobs upload
`selection-maps-<pushed commit>`, `coverage-baseline-<pushed commit>` and
the Go cache packs in the Publish run, which is a run on `main` like any
other publish, so `maps fetch`, `baseline fetch` and the test selection
read them as published. The call's outputs say what the run recorded: an
artifact its test selection was not due to record, as for a change of
documentation alone, comes from the record that test selection read,
which `Publish the selection maps and coverage baseline` fetches and
republishes, and `Publish Go's <kind> cache (<os>)` saves the run's packs
when it ran every package. A red gate on the pushed commit fails the
Publish workflow and publishes no record; the miss report, which reruns a
pull request's failures on its base, does not run on a pushed commit. A
gate that selects everything takes about 30 minutes and about 170
runner-minutes, a macOS and a Windows unit job among them.

Every job that uploads a `validation-` artifact writes its
`revision.json` with
[`infraweave-lab revision record`](infraweave-lab.md#infraweave-lab-revision-record)
or `fips-gate record`, which share one writer; a job that builds no
`infraweave-lab` runs it with `go run`. The `evidence` rule of
`ci.TestUnitWorkflowsRunTheCatalogue` refuses a step that writes the file
any other way. The `cloud-controls` job takes down what a cancelled
controls run left with
[`infraweave-lab controls managed-cloud-platform down`](infraweave-lab.md#infraweave-lab-controls-managed-cloud-platform-down),
which leaves each managed cloud platform journal.

`grep -c 'jq ' .github/workflows/quality-gate.yml` prints 21. Each of
those lines reports, collects or lists, and selects nothing, so it stays
in shell:

- the cucumber count of a parallel job partition, and `parity`'s merge
  and count of every parallel job partition's report (three lines);
- the coverage gate's listing of the baseline's entries (one line);
- the `selection maps` summary (two lines);
- the `selection maps` job's `gh --jq` filter in `Download the recorded
  reads` (one line): it lists the run's `reads-*` artifacts to download
  each by name and selects nothing;
- the `miss report` job, which reads the misses and reruns the plan
  wrote and files their issues (fourteen lines, two of them `gh --jq`).

### Main-only coverage

A capability profile whose `runTriggerCadence` is not `pull-request`, one
of a cloud hosting environment, `vcs-provider-integration` or
`chat-service-integration`, is covered
only by its own workflow's runs on `main`:
`cloud-hosting-environments.yml`, `vcs-provider-integration.yml` or
`chat-service-integration.yml`. `main`
can move on while such a run is under way, and the commit it tests can have
no baseline, so the run's `coverage` job neither reads nor writes `main`'s.
It uploads what the run covered as a baseline of the tested commit with
those entries alone, `coverage-baseline-<commit>-<workflow>`, kept 90 days.

`baseline fetch` and `baseline publish` join those uploads into every
baseline they write. The coverage gate and the Publish workflow go through
them, so from the moment a run's upload is there, every reader of the newest
baseline of `main` gets it, and the next push to `main` publishes it as part
of its own `coverage-baseline-<commit>`, where each later one takes it from:

- They read the newest 10 runs of each of the two workflows on `main` of this
  repository, and count a run when the checked-out commit descends from the
  commit it tested. A run of any other branch or a fork never counts.
- Of one capability profile's coverage, that of the newest commit in `main`'s
  history is the entry, whichever run ended last. Older coverage stays beside
  it as a part, `<entry>@<commit>`, while it covers a block the others lack in
  a file unchanged since. Two runs of one commit are one entry.
- Uploads are never rewritten, so two runs, or a run and a push, that end
  together both count.
- A capability profile the tree no longer has is left out.

A run whose test selection read no maps selects everything and so produces
every other entry itself; its gate takes the main-only entries of the newest
record at or before the merge base with `baseline fetch --main-only`.

The Publish run's summary lists, under *Main-only coverage*, each such entry
and the commit it was recorded at. In a checkout of `main`, this lists what
its newest commit has:

```sh
infraweave-lab baseline fetch -o "$(mktemp -d)" "$(git rev-parse origin/main)"
```

### Ruleset

`main` has no ruleset, and the maintainer keeps it off; no workflow
changes repository settings. Nothing in GitHub requires a check, an
up-to-date branch or a merge method. By practice a pull request merges
only when `Quality gate` and `✅ Validate PR Title` have passed on
`pull_request`, and only by squash: `✅ Validate PR Title` checks the
title, which the squash commit takes.

## Python allowlist

Python runs only where a runner image needs it.
`docscheck.TestUnitRepositoryKeepsThePythonAllowlist`
(`internal/devtools/docscheck`), a repository-wide test of the docs check, reads every tracked
file and fails on a Python source file, a `requirements*.txt` or
`requirements*.in` file, or a line that starts Python or pip,
sets up Python in a workflow or has Dependabot keep pip pins, outside the
allowlist that `Default` in `internal/devtools/pythonallowlist` holds, each entry with its
reason. It also fails on an entry that no longer allows anything, so the
pull request that removes the last use of an entry deletes the entry.

Python source and requirements files are allowed in
`deploy/images/runner-ansible/`, whose callback plugin Ansible loads, and
`deploy/images/tests/pulumi.py`, the program the Pulumi runner image's
contract runs. Lines that start Python or pip are allowed in
`deploy/images/runner-ansible/`, `deploy/images/runner-pulumi/Dockerfile`,
`deploy/images/tests/pulumi.sh`, `test/fixtures/vendor-documents/ansible/`,
`docs/research/`,
`internal/devtools/image/runnerimage/ansiblelock.go` and the guard's own
package.

## What runs where

A capability profile file's `runTriggerCadence` (`pull-request`,
`nightly-if-changed` or `weekly-if-changed`) places it in a column.
Every matrix of capability profiles, parallel job partitions and version
control providers comes from `infraweave-lab matrix` over those files;
`ci.TestUnitWorkflowsRunTheCatalogue` holds the workflows to the
catalogue. No workflow sets `paths` or `paths-ignore` on its `pull_request`
trigger, which its `no-pull-request-path-filters` rule holds: what a pull
request runs is the test selection's decision alone.

| Platform capability profile | Kind | Pull request | Push to `main` | Nightly | Weekly, pre-release, dispatch |
|---|---|---|---|---|---|
| [go-unit-tests](go-unit-tests.md), three systems: `go-unit-tests · os=<system>` | `TestUnit` | every package, the cache skipping the unchanged, when Go code changed; only the packages that read a changed file, on Linux, when no Go code changed; none for a documentation-only or release-only change | – | – | – |
| [product-feature-acceptance](product-feature-acceptance.md): `local-machine · product-feature-acceptance · parallel-job-partition=<parallel job partition>` | `TestAcc` | selected parallel job partitions, run whole | – | – | stress (`local-machine · product-feature-acceptance · stress=true · parallel-job-partition=<parallel job partition>`): weekly when changed, and on dispatch; not approved |
| [go-acceptance-packages](go-acceptance-packages.md): `local-machine · go-acceptance-packages` | `TestAcc` | every package, the cache skipping the unchanged, when the Go tests run every package or a package that read a changed file has `TestAcc` tests | – | – | – |
| [FIPS](product-feature-acceptance.md#fips): `go-unit-tests · fips=true`, `local-machine · <capability profile> · fips=true[ · parallel-job-partition=<parallel job partition>]` | as above | when the test selection selects FIPS | – | – | – |
| [postgres=next](product-feature-acceptance.md#postgres-next): `local-machine · product-feature-acceptance · postgres=next · parallel-job-partition=<core or identity>`, `local-machine · go-acceptance-packages · postgres=next` | `TestAcc` | – | – | `core`, `identity` and `go-acceptance-packages`, when their inputs changed | – |
| Newest tool releases: `vendors-upstream` | `TestAcc` | – | – | when a release index changed | – |
| [policy-workflows](policy-workflows.md), [kubernetes-worker-execution](kubernetes-worker-execution.md): `local-machine · policy-workflows`, `local-machine · kubernetes-worker-execution` | `TestE2E`, on the runner | when selected | – | – | – |
| [deployed-server-journeys](deployed-server-journeys.md): `local-machine · deployed-server-journeys` | `TestE2E`, on the runner | when selected | – | – | – |
| [scim-protocol-compliance](scim-protocol-compliance.md): `local-machine · scim-protocol-compliance` | `TestAcc` | when selected | – | – | – |
| [`managed-cloud-platform controls (fake provider)`](provisioned-test-infrastructure.md#managed-cloud-platform): `controls managed-cloud-platform` for `aws`, `azure` and `gcp` | controls, on the runner | when the test selection selects `check:cloud-controls` | – | – | – |
| [vcs-provider-integration](vcs-provider-integration.md) (`vcs-provider-integration.yml`): `local-machine · vcs-provider-integration · version-control-provider=<provider>` | `TestE2E`, outside | – | – | all five, when what they cover changed; feeds the baseline | – |
| [chat-service-integration](chat-service-integration.md) (`chat-service-integration.yml`): `local-machine · chat-service-integration · chat-service=<service>` | `TestE2E`, outside | – | – | each service, when what it covers changed since its last pass; feeds the baseline | – |
| [object-storage-drivers](object-storage-drivers.md) (`cloud-hosting-environments.yml`): `<cloud> · object-storage-drivers` | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
| [key-encryption-keys](key-encryption-keys.md) (`cloud-hosting-environments.yml`): `<cloud> · key-encryption-keys` | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
| [cloud-credential-federation](cloud-credential-federation.md) (`cloud-hosting-environments.yml`): `<cloud> · managed-cloud-platform` | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
| [cross-cloud-workers](cross-cloud-workers.md), and [deployed-server-journeys](deployed-server-journeys.md) and [vcs-provider-integration](vcs-provider-integration.md) on the clouds (`cloud-hosting-environments.yml`): `<cloud> · managed-cloud-platform` | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
| `Coverage gate (≥95% total, ≥90% per package)` | – | every run | baseline published | VCS runs feed the baseline | cloud runs feed the baseline |
| `selection maps` | – | recorded | published, then checked | – | – |
| Go caches | – | restored from `main` | published | – | – |
| `miss report` | – | when a job fails | – | – | – |

- **Pull request.** The selected run, on Go's cache. It is the only
  gating run.
- **Push to `main`.** No tests when a passing pull-request run tested the
  pushed tree. `release-please.yml` and the publishing it calls,
  `runner-images.yml` when the image definitions change, and
  `selection-maps.yml`: the selection maps, the coverage baseline and the
  Go caches of the landed pull request's passing run, or, when no such run
  tested the pushed tree, of the quality gate it runs on the pushed
  commit, then `infraweave-lab maps check`.
- **Nightly.** Only what pull requests never run: the VCS providers
  (`vcs-provider-integration.yml`), the chat services
  (`chat-service-integration.yml`), the newest tool releases (`vendors-upstream.yml`) and
  postgres=next (`nightly.yml`). Each starts only when something it
  covers changed since its last pass on `main`, and otherwise reports
  that it had nothing to run. What the VCS providers cover is derived
  from their capability profile file, as is the chat services'; the other two
  list it by hand. The VCS providers' run feeds `main`'s coverage
  baseline ([main-only coverage](#main-only-coverage)).
- **Every second hour.** `cloud-resource-reaper.yml` runs `infraweave-lab reap`
  against aws, azure, gcp, the test GitHub organization and the hosted VCS
  providers' stale run repositories, at minute 17, from
  `main` only, in no environment and with no reviewer; it reads only its
  own `LAB_REAPER_*` repository secrets, dedicated credentials that can
  read and delete, and none of the cloud runs'. It is the second line of defence behind a
  run's own cleanup. A dispatch takes
  a `dry-run` input that reports and deletes nothing; a run that leaves
  anything, or cannot read a cloud, fails and opens or comments on the issue
  `cloud resource reaper left resources`. GitHub disables a schedule after 60
  days without repository activity.
- **By hand.** `infraweave-lab chat` checks the Slack and Microsoft Teams
  integrations against the real services with a person at a terminal, and
  no workflow runs it
  ([infraweave-lab.md](infraweave-lab.md#infraweave-lab-chat)).
- **Weekly, before each release, and on dispatch.** The cloud hosting
  environments' capability profiles: `object-storage-drivers`,
  `key-encryption-keys`, `cloud-credential-federation`,
  `cross-cloud-workers`, and `deployed-server-journeys` and
  `vcs-provider-integration` on the clouds, all in
  `cloud-hosting-environments.yml`. It runs each Monday at 04:17 UTC and on
  dispatch, and starts only from `main` or a branch named `cloud-run/*`;
  any other ref fails its `changed` job naming the rule. "Approved" means
  a maintainer approves the job in its GitHub environment: the
  `object-storage-drivers` and `key-encryption-keys` jobs and the three
  `<cloud> · managed-cloud-platform` jobs wait on no other reviewed job, so
  one "Review deployments" dialog lists them all, approved together or
  each alone. The three hosting environments then run at the same time,
  each on its own hosting environment's test GitHub App, which no other
  job reads, and each job's concurrency group is its own job's on its own
  hosting environment, `cloud-<hosting environment>-<job>`: two runs of one
  hosting environment never overlap, and no group is
  `vcs-provider-integration.yml`'s. The weekly run decides each hosting
  environment's capability profile apart, and skips it when no input its
  capability profile file derives changed since its last `success` commit
  status `cloud/<hosting environment>/<capability profile>`; a dispatched
  run always runs what its inputs select, `hosting-environment`,
  `capability-profile` (comma separated) and each dimension, and the
  platform job runs the selected capability profiles of its managed cloud
  platform together on one deployment. Before a release a maintainer
  dispatches it on `main` with `cadence=pre-release`, which deploys the
  release pins and collects no coverage. A run on `main` posts the commit
  status `cloud/<hosting environment>/<capability profile>` for each
  capability profile it ran, and a run from a `cloud-run/*` branch posts
  none, publishes no `-cover` image and writes no baseline or selection
  map. A full run reaches three deployments and nine worker clusters at
  once: on each cloud one deployment, three worker clusters, 48 vCPUs and
  pool capacity 12, three times one run's bounds, the figure each cloud's
  quotas are requested for; preflight still checks one run's bounds, and
  the budget alerts are unchanged. and a
  `release-check` job, not built yet, holds release-please's pull request
  until its base carries `success` for every cloud capability profile. A
  scheduled run on `main`, or a dispatch with `coverage`, deploys the
  `-cover` images it publishes for the commit, and its `coverage` job,
  after all three platform jobs, uploads their coverage for `main`'s
  baseline ([main-only coverage](#main-only-coverage)).
  Stress runs weekly and on dispatch, needs
  no approval, and its weekly run is skipped when nothing it covers
  changed since its last pass.

Every run of `quality-gate.yml` and `nightly.yml` ends with a `timings`
job, which writes each job's queue time (`created_at` to `started_at`)
and run time to the run's summary; the test selection job's summary records the
selection's size. Larger runners are a separate decision, taken a month
after selection is on.

## Local development

`make test` runs every package on the local Go cache, which skips the
unchanged ones. `make accept` runs the test selection for the working tree against
`origin/main`, writes it to `cover/test-selection.json`, and calls
`infraweave-lab run` for each parallel job partition the test selection selects,
then for `go-acceptance-packages`. `ALL=1` runs everything with the cache off and
tests in random order (`-count=1 -shuffle=on`), and `make gate` always
does; these local full runs are the only ones that shuffle.
`make accept PARALLEL_JOB_PARTITION=<name>` runs one parallel job partition in
full, and `make accept CAPABILITY_PROFILE=<name>` one capability profile of
`test/lab/hosting-environments/local-machine`.

## Glossary

The test vocabulary (test dependency kind, platform hosting environment,
platform capability profile, worker pool cloud, version control provider,
credential issuing path, run deploys into cloud, provisioned test
infrastructure, run trigger cadence, parallel job partition and lab) is <!-- vocabulary:allow -->
defined in the [glossary](../../GLOSSARY.md#testing). These terms belong
to the test harness alone:

- **Run space, `{space}`.** The space a gherkin feature scenario creates
  everything in: the run space the manifest names on a deployed server,
  the top space on a server process the harness starts.
- **Deployment manifest.** `acceptance.json`, the one file the
  provisioned test infrastructure hands the gherkin feature scenarios,
  typed in `test/lab/deployment`.
- **Test selection.** `infraweave-lab select-tests`'s output: the parallel job partitions,
  platform capability profiles, images and FIPS a change selects, each with its
  reason.
- **Selection maps.** `reads.json`, the read map, recorded by each pull
  request's run and published by `main`, which the test selection reads.
- **Coverage baseline.** `main`'s coverage per unit system, platform
  capability profile and parallel job partition, which a pull request's gate merges for what
  it skipped.
- **Main-only coverage.** The coverage of the capability profiles no pull
  request runs, which their own workflows on `main` record.
- **Selection miss.** A test the test selection should have selected and did not,
  confirmed by its failing the same way on `main`.

## Diagrams

Diagrams marked target state show the target of the
[test harness test selection](../implementation/test-harness-test selection.md), in its
vocabulary, and name parts not yet built; the pages above describe what
runs today. The [diagram index](../diagrams/README.md#test) describes each
one.

- [taxonomy](../diagrams/test/taxonomy.drawio.svg): target state: the
  terms and their values.
- [architecture-matrix](../diagrams/test/architecture-matrix.drawio.svg):
  target state: each kind of run's cadence, entry point, provisioned test
  infrastructure, tests and infraweave under test.
- [architecture-components](../diagrams/test/architecture-components.drawio.svg):
  target state: the triggers, entry points, `infraweave-lab`'s packages,
  the capability profile files and the Terraform roots.
- [scheduling-and-selection](../diagrams/test/scheduling-and-selection.drawio.svg):
  target state: when each test dependency kind runs, and what decides each
  run: the Go cache, the test selection's parallel job partition selection,
  capability profile selection or FIPS rule, or a change since the last
  pass.
- [terraform-layout](../diagrams/test/terraform-layout.drawio.svg): target
  state: the `test/terraform` tree, with the one-time roots' remote state.
- [image-build](../diagrams/test/image-build.drawio.svg): target state: the
  bake file, the image tool and the publishing workflows.
- [artifact-versions](../diagrams/test/artifact-versions.drawio.svg): target
  state: for each artifact kind, the action, the workflow and the version or
  pin that results, and what the gate runs on its pull request.
- [local-k3s-cluster/kubernetes-worker-execution](../diagrams/test/local-k3s-cluster/kubernetes-worker-execution.drawio.svg):
  `kubernetes-worker-execution` on `local-docker-services` and
  `local-k3s-cluster`.
- [hosted-vcs-providers/version-control-providers](../diagrams/test/hosted-vcs-providers/version-control-providers.drawio.svg):
  `vcs-provider-integration` on the five version control providers.
- [bootstrapped-cloud-resources/object-storage-and-keys](../diagrams/test/bootstrapped-cloud-resources/object-storage-and-keys.drawio.svg):
  target state: `object-storage-drivers` and `key-encryption-keys` in each
  cloud.
- [managed-cloud-platform/hosting-environment-run](../diagrams/test/managed-cloud-platform/hosting-environment-run.drawio.svg):
  target state: one cloud hosting environment run.
- [managed-cloud-platform/hosting-environment-aws](../diagrams/test/managed-cloud-platform/hosting-environment-aws.drawio.svg),
  [hosting-environment-azure](../diagrams/test/managed-cloud-platform/hosting-environment-azure.drawio.svg)
  and
  [hosting-environment-gcp](../diagrams/test/managed-cloud-platform/hosting-environment-gcp.drawio.svg):
  target state: the hosting deployment on each cloud.
- [managed-cloud-platform/cross-cloud-workers](../diagrams/test/managed-cloud-platform/cross-cloud-workers.drawio.svg):
  target state: the worker pools on all three clouds.
- [managed-cloud-platform/cloud-credential-federation](../diagrams/test/managed-cloud-platform/cloud-credential-federation.drawio.svg):
  the three credential issuing paths.
- [managed-cloud-platform/cost-safety](../diagrams/test/managed-cloud-platform/cost-safety.drawio.svg):
  target state: the guards between a cloud run and a bill.
