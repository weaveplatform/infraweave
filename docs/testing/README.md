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

| Component | Target | Today | Ticket |
|---|---|---|---|
| Onboarding | Go onboarding through the runner's one Dex creates the deployed tenants; the clouds reach that Dex through the run's tunnel | the `deployed` suite onboards through the Dex in the Docker services root with `internal/devtools/lab/onboard`; `internal/devtools/lab/managedcloudplatform` starts the runner's Dex alone behind the run's quick tunnel with the tunnel's URL as its issuer, proved with a stand-in tunnel; the clouds still run their own Dex until #1255 and have no runnable entry point | #1028, #1255 |
| Deployed and cloud coverage | images built with `-cover`; each platform copies `GOCOVERDIR` out before Down | the `deployed` suite's server image is built with `-cover` and its coverage copied out before Down; the clouds collect none | #1028 |
| Cloud platforms | the Go `aws`, `azure` and `gcp` platforms, each hosting the deployment with pools on all three clouds, and their `workers-<cloud>` suites, weekly when what they cover changed, and before each release | no runnable entry point | #1028 |
| Real-cloud object store and KEK | the `objectstore-cloud` and `kek-cloud` suites, on the cloud suites' weekly cadence | `objectstore-cloud.yml` runs `go test` directly every night; the KEK and signer tests have no CI path | #1028 |
| One-time cloud roots | remote, locked state; `infraweave-lab bootstrap` | `bootstrap` exists; the roots' state has not moved to the remote state bucket | #1028 |
| Product proofs on the clouds | the worker grant and federation suites on the deployed target | wait on the cloud cut-over | #759, #870, #871, #872 |

The open work is four tickets, in this order: #1033 alone, then #1046 and
#1027 in parallel, then #1028. The VCS and cloud cut-overs start only once
#1033 has landed and `main` is green. A ticket closes under the done rule
in [0016](../research/decisions/0016-testing-and-acceptance.md#migration-to-infraweave-lab-and-the-done-rule).
The image tooling is tracked apart, in the IMAGES tickets #1239 to #1253
of epic #1167.

## Names today and their targets

The pages under `docs/testing/` and the code still use these names. Each
ticket deletes its rows when it lands; TAXONOMY-12 (#1230) deletes this
section.
`make docs-check` holds the files outside its pending list to this
vocabulary (`internal/devtools/docscheck/vocabulary.go`).

| Today | Target | Renamed by |
|---|---|---|
| environments `objectstore-cloud`, `kek-cloud`, `workers-cloud`; `objectstore-cloud.yml` | see TAXONOMY-08b (#1185) | TAXONOMY-08b (#1185) |
| cloud ID `google` | `gcp` | TAXONOMY-10 (#1175) (Go test tooling, capability profile files, workflows), TAXONOMY-13a (#1186) and -13b (product Go code and the served API), CLOUD-27a (#1184) (Terraform root directories, state keys, secrets), CLOUD-27b (#1226) (identifiers inside the Terraform roots and modules, the product worker module and its `provider` value) | <!-- vocabulary:allow -->

## Test dependency kinds

A go test function's name states what it needs, and so where it can run.
`TestUnitTestNames` (`api/testnames_test.go`) accepts exactly these three
prefixes.

| Kind | Needs | On a pull request | Runs |
|---|---|---|---|
| `TestUnit` | nothing outside the test process | every package, on Go's test cache from `main`, which skips the unchanged | on Linux, macOS and Windows |
| `TestAcc` | only Docker on the runner: testcontainers, the binary built from the checkout, and emulators | native packages as unit packages are; `TestAccFeatures` per feature file the plan selects | native packages as `infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages`, the one platform capability profile that runs Go packages; `TestAccFeatures` against the process target, in its parallel job partitions, for platform capability profiles on `local-testcontainers` only |
| `TestE2E` | infrastructure `infraweave-lab` provisions, or a live service | only a platform capability profile whose provisioned test infrastructure runs entirely on the runner, when the plan selects it | see below |

A `TestE2E` go test function fails, and never skips, when a prerequisite
is missing. A version control provider its capability profile file
declares optional reports as skipped, never as passed.

- **On the runner.** A platform capability profile whose provisioned test
  infrastructure runs entirely on the runner
  ([`local-docker-services`, `local-k3s-cluster`](local-platforms.md), or
  [`deployed-server-journeys`](deployed-target.md) on `local-machine`)
  runs on a pull request when the plan selects it.
- **Outside infrastructure.** A platform capability profile that needs
  managed clouds, live version control providers, or real buckets and
  keys never runs on a pull request.
  [`vcs-provider-integration`](vcs-providers.md) on `local-machine` runs
  nightly when something it covers changed;
  [`object-storage-drivers`, `key-encryption-keys`](objectstore-kek-cloud.md)
  and the other capability profiles of the cloud hosting environments run
  weekly, approved once per run, when something they cover changed, and
  always before each release and on dispatch.

Each capability profile file declares its provisioned test infrastructure
and Terraform roots. Platform capability profiles on
`local-testcontainers` run the feature files through `TestAccFeatures`,
which refuses a deployment manifest. Every capability profile on other
provisioned test infrastructure (`local-docker-services`,
`local-k3s-cluster`, `hosted-vcs-providers` and `managed-cloud-platform`)
runs the same feature files through `TestE2EFeatures`, whether its server
is a process from the build or a deployed image, and a missing
prerequisite fails it.

The version control providers' source contracts are
`TestE2E<Provider>SourceContract`. The real-cloud object store, KEK and
signer tests are `TestE2E` go test functions, run on
`bootstrapped-cloud-resources`: `TestE2ES3Cloud`, `TestE2EGCSCloud`,
`TestE2EAzureBlobCloud` and the `TestE2E…Live` KEK and signer tests.

## Platform capability profiles

The [Names today and their targets](#names-today-and-their-targets) table
maps the entry points below to the target names.

| Hosting environment | Platform capability profile | Provisioned test infrastructure | Run trigger cadence | Page | Entry point |
|---|---|---|---|---|---|
| (none) | Go unit tests through `make test` | none | pull-request | [unit.md](unit.md) | `make test` |
| local-machine | `go-acceptance-packages` | local-testcontainers | pull-request | [acceptance-process.md](acceptance-process.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages` |
| local-machine | `product-feature-acceptance` (parallel job partitions `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`, `runs`, `integrations`, `identity`, `core`) | local-testcontainers | pull-request | [acceptance-process.md](acceptance-process.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition <parallel-job-partition>` |
| local-machine | `policy-workflows` | local-docker-services | pull-request | [local-platforms.md](local-platforms.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile policy-workflows` |
| local-machine | `kubernetes-worker-execution` | local-k3s-cluster | pull-request | [local-platforms.md](local-platforms.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile kubernetes-worker-execution` |
| local-machine | `deployed-server-journeys` | local-docker-services and the pull request's `-cover` server image | pull-request | [deployed-target.md](deployed-target.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile deployed-server-journeys` |
| local-machine | `scim-protocol-compliance` | local-testcontainers | pull-request | – | `infraweave-lab run --hosting-environment local-machine --capability-profile scim-protocol-compliance` |
| local-machine | `vcs-provider-integration` (five version control providers; `bitbucket-data-center` optional) | hosted-vcs-providers | nightly-if-changed | [vcs-providers.md](vcs-providers.md) | `infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration --version-control-provider <provider>` |
| aws, azure, gcp | `object-storage-drivers` | bootstrapped-cloud-resources | weekly-if-changed | [objectstore-kek-cloud.md](objectstore-kek-cloud.md) | none: `objectstore-cloud.yml` runs `go test -run '^TestAcc…Cloud$'` per driver package |
| aws, azure, gcp | `key-encryption-keys` | bootstrapped-cloud-resources | weekly-if-changed | [objectstore-kek-cloud.md](objectstore-kek-cloud.md) | none |
| aws, azure, gcp | `deployed-server-journeys` | managed-cloud-platform | weekly-if-changed | [managed-cloud-platform.md](managed-cloud-platform.md) | no runnable entry point |
| aws, azure, gcp | `cross-cloud-workers` (three worker pool clouds at once) | managed-cloud-platform | weekly-if-changed | [managed-cloud-platform.md](managed-cloud-platform.md) | no runnable entry point |
| aws, azure, gcp | `cloud-credential-federation` | managed-cloud-platform | weekly-if-changed | [federation.md](federation.md) | none |
| aws, azure, gcp | `vcs-provider-integration` (`github`, `gitlab`, `bitbucket-cloud`, `azure-devops`) | managed-cloud-platform | weekly-if-changed | [managed-cloud-platform.md](managed-cloud-platform.md) | no runnable entry point |

The next-PostgreSQL run and the stress run (jobs postgres-next and stress
of nightly.yml) and the upstream release index run (vendors-upstream.yml)
have no row yet. The one-time cloud roots and the secrets they produce are
in [bootstrap.md](bootstrap.md), applied with
`infraweave-lab bootstrap <root>`.

Each page has the same sections: what it proves, trigger and cadence,
selection, platform and prerequisites, entry point, system under test,
evidence, cleanup and readback, pass, skip and fail rules, cost and
approval, and owning tickets.

## Selection

A test whose inputs did not change is not run again. Two mechanisms
decide what changed.

**Go's test cache decides packages.** Every CI job restores Go's build
and test cache from `main`, for its own operating system. `go test` skips
a package whose test binary, the files its tests opened and the
environment variables they read are unchanged, and replays its result and
its `-coverprofile`. That decides every unit package and every native
`TestAcc` package on Linux, macOS and Windows alike: each system's job
runs `./...` on its own cache. Go keys an opened file by its size and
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

**`infraweave-lab plan` decides the rest.** One selector reads the diff
and prints one plan for what the cache cannot see: the parallel job
partitions `TestAccFeatures` runs, the capability profiles, the images
and FIPS. It also decides whether each Go job runs at all. Each entry carries
the reason it was selected. CI fans out from the plan, and a developer
runs the same command locally.

- **Base.** The plan diffs the pull request's head against its merge-base
  with `main`, reading the read map of the merge-base's record. The record
  of a `main` commit `C` is, in this order: the `selection-maps-<C>` and
  `coverage-baseline-<C>` artifacts a run on `main` of this repository
  uploaded (published; a run of any other branch or a fork never counts);
  else the `selection-maps-<M>` and `coverage-baseline-<M>` artifacts of
  the successful pull-request run of the pull request that landed as `C`
  whose merge commit `M` has `C`'s tree (landed); else none. The plan
  takes the record of the nearest first parent of the merge-base that has
  one, the merge-base first, looking for a landed record on the first 3
  and a published one on up to 50. The maps and the coverage baseline
  describe the tree they were recorded on, so the diff starts there: at
  the merge-base, while the Publish workflow is still running too, since
  the landed run recorded the merge-base's tree. A merge-base no run
  tested, as a pull request merged behind `main` or with a red or
  unfinished run, or a direct push, has no record: the plan diffs from the
  nearest recorded ancestor `A`, selects what `A..merge-base` changed as
  its own, and says `no pull request run recorded <merge-base>; planning
  from <A>`. That never selects less than a diff from where the maps were
  recorded, and the widening ends with the next pull request whose run
  tested the tree that lands.
- **Parallel job partitions.** The plan selects whole parallel job
  partitions; nothing is recorded per feature. A changed feature file
  selects each parallel job partition that places one of its gherkin
  feature scenarios. Every parallel job partition is selected by a change
  to another file of the features' test binary's directory, to a package
  the features' test binary links, to a package a shipped binary under
  `cmd/` links, since the harness builds and runs those binaries, or to a
  file the features' test binary read, as main's read map records. A
  package neither binary links selects none. A selected parallel job
  partition runs whole; one with nothing selected does not start. The
  grain follows [the selection measurement](../implementation/selection-measurement.md):
  the median product commit selected every feature at feature grain too.
- **Suites.** Each suite file declares its `provisionedTestInfrastructure`
  (`local-testcontainers`, `local-docker-services`, `local-k3s-cluster`,
  `hosted-vcs-providers` or `managed-cloud-platform`) and
  the Terraform `roots` it applies. A suite whose infrastructure
  runs on the runner (`local-testcontainers`, `local-docker-services` or
  `local-k3s-cluster`) is
  selected when it runs a changed feature file, or when its suite file, a
  listed root, or its infrastructure's package or a package that one links
  changes. One that runs gherkin feature scenarios is also selected by a
  change the features' test binary or a shipped binary under `cmd/`
  links, or the features' test binary read. A suite whose `target` is `deployed` runs the server image,
  so it is also selected when the plan selects `server-image` or
  `internal/devtools/lab/deployedserver`, which deploys that image, or a
  package it links changes. A suite that needs outside infrastructure is
  never selected.
- **Images.** `runner-images` is selected by a change under
  `deploy/images/` other than its lock, upstream and notes files;
  `server-image` by a change under `deploy/infraweave-image/`, to
  `deploy/docker-bake.hcl`, under the image tool's
  `tools/infraweave-image/` or `internal/devtools/image/`, or to a
  package `cmd/infraweave` links.
- **FIPS.** The FIPS shards are selected only when a change touches
  `go.mod` or `go.sum`, a package that imports a `crypto/...` or
  `golang.org/x/crypto/...` package directly, or the build flags (the
  `Makefile`, the workflows). They then run the same selection as their
  non-FIPS jobs.
- **Go jobs.** A Go job runs only when one of its inputs changed:
  - `tests` (unit on every system, and native): a path in a package's
    directory, or one a package's recorded reads match;
  - `build` (cross-compile, govulncheck): a package's source;
  - `lint`: a Go file, `test/depguard/`, `test/terraform/` or
    `.github/golangci-lint-version`;
  - `workers` (worker image and chart): `deploy/infraweave-image/`,
    `deploy/docker-bake.hcl`, `tools/infraweave-image/`,
    `internal/devtools/image/`, `deploy/helm/`,
    `deploy/images/images.lock.json` or `imagectl.py`, or a package
    `cmd/infraweave` links.

  Unit and native run together or not at all. When they run, they run
  every package on the cache. A docs change that no test reads runs no Go
  job.
- **Non-Go files.** Tests read repository files only through
  `test/repofiles` (see [unit.md](unit.md#repository-reads)). A package
  whose tests read a changed file runs again through the cache. A file the
  acceptance test binary read selects every parallel job partition, as
  main's read map records. A diagram-only change reruns docscheck, whose tests read the
  diagrams. A path nothing reads selects nothing.
- **Everything.** The plan selects everything when any of these change or
  are missing: `go.mod` or `go.sum`, the `Makefile`, `.github/workflows/`,
  `.golangci.yml`, `.testcoverage.yml`, the capability profile files in
  `test/lab/hosting-environments`, the selector itself (`internal/devtools/lab/plan`,
  `tools/infraweave-lab`), or the read map. Anything the plan
  cannot attribute also selects everything: a base or head that does not
  resolve, a `go list` failure, a feature it cannot parse or place.
  Everything is every parallel job partition, every runner-local suite, every image,
  FIPS and every Go job, each with the rule as its reason; Go's cache
  still decides the packages. None of these is an error exit.

The plan is JSON, `schema: 4`; `infraweave-lab` refuses a plan of another
schema:

```json
{
  "schema": 4,
  "base": "<merge-base commit, or the recorded ancestor the diff starts at>",
  "head": "worktree",
  "maps": "<commit the read map was recorded at, or null>",
  "unrecorded": "<merge-base no run recorded, or null>",
  "everything": null,
  "features": {"parallelJobPartitions": [{"name": "core", "reasons": ["the shipped binary ./cmd/infraweave links ..."]}]},
  "capabilityProfiles": {"entries": [{"name": "local-machine/policy-workflows", "reasons": ["the shipped binary ./cmd/infraweave links ..."]}]},
  "images": {"entries": [{"name": "server-image", "reasons": ["the server binary links ..."]}]},
  "fips": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go, whose package imports crypto/aes, crypto/cipher"]},
  "go": {
    "tests": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go in package .../kek"]},
    "build": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go, a source of package .../kek"]},
    "lint": {"selected": true, "reasons": ["changed internal/platform/crypt/kek/kek.go"]},
    "workers": {"selected": true, "reasons": ["the server binary links .../kek"]}
  }
}
```

`everything` is `null` or `{"rule": "<base|head|path|go-list|features|maps>",
"detail": "..."}`. Without FIPS, `fips` is `{"selected": false,
"reasons": [], "reason": "..."}`, and so is each Go job it skips.
`--format text` prints the same, and
`--explain <parallel job partition|capability-profile|image|fips|tests|build|lint|workers|path>`
prints the chain of reasons behind an entry.
The read map's format is in [unit.md](unit.md#repository-reads).

A selection miss is a test the plan should have selected and did not.
When a job of a pull request fails, and no newer push has superseded the
run, the `misses` job runs each failed feature again on the pull
request's base, in the capability profile, parallel job partition and
FIPS mode it failed in, and
`infraweave-lab misses` compares the results. One that fails on the base
too is a confirmed miss of an earlier change: `main` is red, and is fixed
before anything else merges. Every confirmed miss is a bug in the
selector, fixed in the selector's code so the change that broke it
selects it; no path joins a map. Each confirmed miss opens a
`selector-miss` issue, labelled `area:testing` and `bug`, or comments on
the open one. Nothing reruns on
a schedule to look for misses.

## The gate

A pull request's run is the only gating run. The ruleset requires the
branch to be up to date with `main`, so that run tests exactly the tree
that lands; there is no merge queue. A failed required check blocks the
merge, with no exceptions. A red `main` is fixed before anything else
merges. A maintainer merges each pull request by squash, dependency
updates included; nothing merges on its own.

`quality-gate.yml` runs on `pull_request`. The `plan` job comes first and
runs `infraweave-lab plan --head <merge commit>`, whose base is the
merge-base with `main`, uploads the plan as the `plan` artifact and hands
each job its part:

Each test job is named for its platform hosting environment and platform
capability profile, `<hosting environment> · <capability profile>`, then
` · <dimension>=<value>` for each dimension it varies;
`TestUnitCITestJobNamesFollowTheTaxonomy` holds every test job to that
grammar. The Go unit tests are named `go-unit-tests · <dimension>=<value>`.

- `unit` (`go-unit-tests · os=<system>`), on three systems, and
  `go-acceptance-packages` (`local-machine · go-acceptance-packages`) run
  every package on the cache restored from `main` when the plan selects
  the Go tests;
- `lint`, `build` and `vuln`, and `worker-artifacts` run when the plan
  selects `lint`, `build` and `workers`;
- `product-feature-acceptance`
  (`local-machine · product-feature-acceptance · parallel-job-partition=<partition>`)
  and `fips-tests`
  (`local-machine · <capability profile> · fips=true[ · parallel-job-partition=<partition>]`)
  take the matrices the plan's `parallel-job-partitions` and
  `fips-partitions` outputs hold;
- `local-machine-capability-profile` (`local-machine · <capability profile>`)
  runs the `local-machine/policy-workflows` and
  `local-machine/kubernetes-worker-execution` capability profiles the
  plan's `capabilityProfiles` lists, and `deployed-server-journeys`
  (`local-machine · deployed-server-journeys`) runs
  `local-machine/deployed-server-journeys`, each through
  `infraweave-lab run`;
- `fips-unit` (`go-unit-tests · fips=true`), `fips-tests` and `fips-only`
  run when the plan selects FIPS;
- `images` and `server-image` build the plan's images;
- `parity`, which needs every partition's results, runs only when the
  plan selects everything;
- `coverage` merges the run's coverage with `main`'s baseline for what the
  run skipped, keyed `unit/<system>`, `go-acceptance-packages`,
  `capability-profile/<capability profile ID>`, one per capability profile
  and one per parallel job partition, and
  enforces 95% in total and 90% per package, as `.testcoverage.yml` sets.

A job with nothing selected is skipped. The `plan` job writes its outputs
and its summary with `infraweave-lab plan --read plan.json --format
github-output` and `--format github-summary`: one `name=value` line per
output, among them the matrices, the booleans each job's `if` reads and
`skippable`, a JSON object that is true for each gate job the plan lets be
skipped. `Quality gate` has one step that fails, under an expression
`plan.GateExpression` builds from `plan.GateJobs`, the one list where a gate
job is registered: it fails when any job it needs failed or was cancelled,
and passes a skipped job only when `skippable` says the plan selected
nothing for it; a job with no `skippable` entry must succeed. When `plan`
itself fails, no job is skippable and the gate fails.

Every run records what the next plan reads: its `unit` and
`go-acceptance-packages` jobs set `INFRAWEAVE_TEST_READS`, and the `maps`
job joins the reads, with the read map of `main` for what the cache
replayed, into `selection-maps-<merge commit>`. The `coverage` job leaves
the merged coverage as `coverage-baseline-<merge commit>`. A pull
request's Actions cache is its own, so `unit`, `go-acceptance-packages`, `fips-unit` and
the FIPS shards age the cache entries restored from `main` before their
builds and pack the entries they used or wrote, with the outputs those
entries name, into `go-cache-<kind>-<system>-<arch>-<job>` at their end
([`infraweave-lab gocache`](infraweave-lab.md#infraweave-lab-gocache)).

On a push to `main`, `publish` finds the landed pull request's last
passing run whose tree equals the pushed commit's, and publishes under
the pushed commit its read map, its coverage baseline, and each
system's Go build and test cache, unpacked from its jobs' packs on a
runner of that system. It runs no test. It then runs `infraweave-lab maps
check`, which fails when the newest published read map is stale or
lacks a tested package of `main`'s tree. A push no passing run tested publishes
nothing and says so in its summary; the next plans diff from the nearest
recorded ancestor, so what landed unrecorded stays selected. `publish`
finds the run with `infraweave-lab maps landed`, the lookup the plan makes
for a merge-base whose record is not published yet.

### Ruleset

A maintainer sets these by hand on the default branch; no workflow
changes repository settings.

- Enforcement active, no bypass list.
- *Restrict deletions* and *Block force pushes* on.
- *Require a pull request before merging*: allowed merge method squash
  only.
- *Require status checks to pass*: `Quality gate` and
  `✅ Validate PR Title`, both from GitHub Actions, with *Require branches
  to be up to date before merging* on.
- *Require merge queue* off.

`Quality gate` reports on `pull_request`. `✅ Validate PR Title` checks
the title, which the squash commit takes.

## What runs where

| Scenario | Kind | Pull request | Push to `main` | Nightly | Weekly, pre-release, dispatch |
|---|---|---|---|---|---|
| [Unit](unit.md), three systems: `go-unit-tests · os=<system>` | `TestUnit` | every package, the cache skipping the unchanged | – | – | – |
| [Parallel job partitions](acceptance-process.md): `local-machine · product-feature-acceptance · parallel-job-partition=<partition>` | `TestAcc` | selected parallel job partitions, run whole | – | – | stress: weekly when changed, and on dispatch; not approved |
| [Go acceptance packages](acceptance-process.md): `local-machine · go-acceptance-packages` | `TestAcc` | every package, the cache skipping the unchanged | – | – | – |
| [FIPS](acceptance-process.md#fips): `go-unit-tests · fips=true`, `local-machine · <capability profile> · fips=true[ · parallel-job-partition=<partition>]` | as above | when the plan selects FIPS | – | – | – |
| [postgres-next](acceptance-process.md#postgres-next) | `TestAcc` | – | – | `core`, `identity`, native, when their inputs changed | – |
| Newest tool releases (`vendors-upstream`) | `TestAcc` | – | – | when a release index changed | – |
| [Local platforms](local-platforms.md): `local-machine · policy-workflows`, `local-machine · kubernetes-worker-execution` | `TestE2E`, on the runner | when selected | – | – | – |
| [Deployed target](deployed-target.md): `local-machine · deployed-server-journeys` | `TestE2E`, on the runner | when selected | – | – | – |
| SCIM protocol compliance (`scim-protocol-compliance.yml`): `local-machine · scim-protocol-compliance` | `TestAcc` | when the SCIM service provider changes; informational | – | – | – |
| [VCS providers](vcs-providers.md) (`vcs-provider-integration.yml`): `local-machine · vcs-provider-integration · version-control-provider=<provider>` | `TestE2E`, outside | – | – | all five, when what they cover changed; feeds the baseline | – |
| [objectstore-cloud (`<cloud> · object-storage-drivers`), kek-cloud](objectstore-kek-cloud.md) | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
| [Federation](federation.md) | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
| [Managed cloud platform](managed-cloud-platform.md) | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
| Coverage gate | – | every run | baseline published | VCS runs feed the baseline | cloud runs feed the baseline |
| Selection maps | – | recorded | published, then checked | – | – |
| Go caches | – | restored from `main` | published | – | – |
| Miss report | – | when a job fails | – | – | – |

- **Pull request.** The selected run, on Go's cache. It is the only
  gating run.
- **Push to `main`.** No tests. `release-please.yml` and the publishing
  it calls, `runner-images.yml` when the image definitions change, and
  `publish` (`selection-maps.yml`): the selection maps, the coverage
  baseline and the Go caches of the landed pull request's passing run,
  then `infraweave-lab maps check`.
- **Nightly.** Only what pull requests never run: the VCS providers
  (`vcs-provider-integration.yml`), the newest tool releases (`vendors-upstream.yml`) and
  postgres-next (`nightly.yml`). Each starts only when something it
  covers changed since its last pass, and otherwise reports that it had
  nothing to run. The VCS providers' run feeds `main`'s coverage
  baseline.
- **Weekly, before each release, and on dispatch.** The cloud suites:
  `objectstore-cloud`, `kek-cloud`, `federation-<cloud>` and
  `workers-<cloud>`. "Approved" means a
  maintainer approves the run once in its GitHub environment. The weekly
  run is skipped when nothing a suite covers changed since its last
  pass; a pre-release or dispatched run always runs. Before a release a
  maintainer dispatches them on `main`; each run posts the commit status
  `cloud/<suite>` on the commit it tested, and `release-check` holds
  release-please's pull request until its base carries `success` for
  every cloud suite. A cloud run feeds `main`'s coverage baseline.
  Stress runs weekly and on dispatch, needs
  no approval, and its weekly run is skipped when nothing it covers
  changed since its last pass.

Every run of `quality-gate.yml` and `nightly.yml` ends with a `timings`
job, which writes each job's queue time (`created_at` to `started_at`)
and run time to the run's summary; the plan job's summary records the
selection's size. Larger runners are a separate decision, taken a month
after selection is on.

## Local development

`make test` runs every package on the local Go cache, which skips the
unchanged ones. `make accept` runs the plan for the working tree against
`origin/main`, writes it to `cover/plan.json`, and calls
`infraweave-lab run` for each partition the plan selects, then for
`native`. `ALL=1` runs everything with the cache off and
tests in random order (`-count=1 -shuffle=on`), and `make gate` always
does; these local full runs are the only ones that shuffle.
`make accept PARALLEL_JOB_PARTITION=<name>` runs one partition in full.

## Glossary

The test vocabulary (test dependency kind, platform hosting environment,
platform capability profile, worker pool cloud, version control provider,
credential issuing path, run deploys into cloud, provisioned test
infrastructure, run trigger cadence, parallel job partition and lab) is
defined in the [glossary](../../GLOSSARY.md#testing). These terms belong
to the test harness alone:

- **Run space, `{space}`.** The space a gherkin feature scenario creates
  everything in: the run space the manifest names on a deployed server,
  the top space on a server process the harness starts.
- **Deployment manifest.** `acceptance.json`, the one file the
  provisioned test infrastructure hands the gherkin feature scenarios,
  typed in `test/lab/deployment`.
- **Plan.** `infraweave-lab plan`'s output: the parallel job partitions,
  platform capability profiles, images and FIPS a change selects, each with its
  reason.
- **Selection maps.** `reads.json`, the read map, recorded by each pull
  request's run and published by `main`, which the plan reads.
- **Coverage baseline.** `main`'s coverage per unit system, platform
  capability profile and parallel job partition, which a pull request's gate merges for what
  it skipped.
- **Selection miss.** A test the plan should have selected and did not,
  confirmed by its failing on `main`.

## Diagrams

The diagrams show the target state of the
[test harness plan](../implementation/test-harness-plan.md), in its
vocabulary; the pages above describe what runs today.

- [taxonomy](../diagrams/test/taxonomy.drawio.svg): the terms and their
  values.
- [architecture-matrix](../diagrams/test/architecture-matrix.drawio.svg):
  each kind of run's cadence, entry point, provisioned test infrastructure,
  tests and system under test.
- [architecture-components](../diagrams/test/architecture-components.drawio.svg):
  the triggers, entry points, `infraweave-lab`'s packages, the capability
  profile files and the Terraform roots.
- [scheduling-and-selection](../diagrams/test/scheduling-and-selection.drawio.svg):
  when each test dependency kind runs, and what decides each run: the Go
  cache, the plan's parallel job partition selection, capability profile
  selection or FIPS rule,
  or a change since the last pass.
- [terraform-layout](../diagrams/test/terraform-layout.drawio.svg): the
  `test/terraform` tree, with the one-time roots' remote state.
- [image-build](../diagrams/test/image-build.drawio.svg): the bake file,
  the image tool and the publishing workflows.
- One folder for each provisioned test infrastructure, listed in the
  [diagram index](../diagrams/README.md#test).
