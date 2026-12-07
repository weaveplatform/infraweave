# Test strategy

This directory records, for each test scenario, what it proves, when it
runs, what selects it and what counts as a pass. It describes the target.
The one place that says what works today is the [Today](#today) table
below. Decision
[0016](../research/decisions/0016-testing-and-acceptance.md) holds the
rules every scenario shares and the decisions behind them: test kinds,
the harness, the evidence rule, selection, the gate and the coverage
gate. [infraweave-lab.md](infraweave-lab.md) is the design of
`infraweave-lab`, the tool every acceptance run goes through: its model,
every command and setting, when to use each, and the rules decided for
it.

## Today

| Component | Target | Today | Ticket |
|---|---|---|---|
| Onboarding | Go onboarding through the runner's one Dex creates the deployed tenants; the clouds reach that Dex through the run's tunnel | the `deployed` suite onboards through the Dex in the Docker services root with `internal/devtools/lab/onboard`; the clouds use `onboard.py` | #1028 |
| Deployed and cloud coverage | images built with `-cover`; each platform copies `GOCOVERDIR` out before Down | the `deployed` suite's server image is built with `-cover` and its coverage copied out before Down; the clouds collect none | #1028 |
| Cloud platforms | the Go `aws`, `azure` and `google` platforms, each hosting the deployment with pools on all three clouds, and their `workers-<cloud>` suites, weekly when what they cover changed, and before each release | no Go platform: `cloudlab.py`, its batch files in `test/terraform/lab/batches`, `onboard.py` and workflow shell in `managed-cloud-workers.yml` | #1028 |
| Real-cloud object store and KEK | the `objectstore-cloud` and `kek-cloud` suites, on the cloud suites' weekly cadence | `objectstore-cloud.yml` runs `go test` directly every night; the KEK and signer tests have no CI path | #1028 |
| One-time cloud roots | remote, locked state; `infraweave-lab bootstrap` | `bootstrap` exists; the roots' state has not moved to the remote state bucket | #1028 |
| Cloud spend backstop | budgets with e-mail alerts on all three lab accounts | aws applied once the maintainer runs bootstrap; azure and gcp follow | SAFETY-02 (#1199), SAFETY-03 (#1200) |
| Product proofs on the clouds | the worker grant and federation suites on the deployed target | wait on the cloud cut-over | #759, #870, #871, #872 |

The open work is four tickets, in this order: #1033 alone, then #1046 and
#1027 in parallel, then #1028. The VCS and cloud cut-overs start only once
#1033 has landed and `main` is green. A ticket closes under the done rule
in [0016](../research/decisions/0016-testing-and-acceptance.md#migration-to-the-go-lab-and-the-done-rule).
The image tooling is tracked apart, in #1060, #1061 and #1062.

## Test kinds

A test's name states what it needs, and so where it can run.
`TestUnitTestNames` (`api/testnames_test.go`) accepts exactly these three
prefixes.

| Kind | Needs | On a pull request | Runs |
|---|---|---|---|
| `TestUnit` | nothing outside the test process | every package, on Go's test cache from `main`, which skips the unchanged | on Linux, macOS and Windows |
| `TestAcc` | only Docker on the runner: testcontainers, the binary built from the checkout, and emulators | native packages as unit packages are; `TestAccFeatures` per feature file the plan selects | native packages as `infraweave-lab run native`, a suite of kind `packages`; `TestAccFeatures` against the process target, in its partitions, for suites on platform `containers` only |
| `TestE2E` | infrastructure `infraweave-lab` provisions, or a live service | only a suite whose platform runs entirely on the runner, when the plan selects it | see below |

A `TestE2E` test fails, and never skips, when a prerequisite is missing.
A provider its suite file declares optional reports as skipped, never as
passed.

- **On the runner.** A suite whose platform runs entirely on the runner
  ([`dockerservices`, `kubecluster`](local-platforms.md), or the
  [`deployed` suite](deployed-target.md) on Docker services) runs on a pull
  request when the plan selects it.
- **Outside infrastructure.** A suite that needs managed clouds, live VCS
  providers, or real buckets and keys never runs on a pull request. The
  [VCS providers](vcs-providers.md) run nightly when something they cover
  changed; [`objectstore-cloud`, `kek-cloud`](objectstore-kek-cloud.md)
  and the cloud platforms run weekly, approved once per run, when
  something they cover changed, and always before each release and on
  dispatch.

Each suite file declares its platform and Terraform roots (`platform:`,
`roots:`). Suites on platform `containers` run the feature files through
`TestAccFeatures`, which refuses a deployment manifest. Every suite on any
other platform (`dockerservices`, `kubecluster`, `vcs` and the clouds)
runs the same feature files through `TestE2EFeatures`, whether its server
is a process from the build or a deployed image, and a missing lab
prerequisite fails it.

The VCS providers' source contracts are `TestE2E<Provider>Lab`. The
real-cloud object store, KEK and signer tests are `TestE2E` tests:
`TestE2ES3Cloud`, `TestE2EGCSCloud`, `TestE2EAzureBlobCloud` and the
`TestE2E…Live` KEK and signer tests.

## Scenarios

| File | Scenario | Entry point |
|---|---|---|
| [unit.md](unit.md) | `TestUnit`: every package on Go's cache, on Linux, macOS and Windows | `make test` |
| [acceptance-process.md](acceptance-process.md) | `TestAcc`: godog features against the process target, native packages, FIPS and postgres-next | `infraweave-lab run <partition>`, `infraweave-lab run native` |
| [local-platforms.md](local-platforms.md) | `TestE2E` on the runner: the `dockerservices` and `kubecluster` suites | `infraweave-lab run policies`, `infraweave-lab run kubernetes` |
| [deployed-target.md](deployed-target.md) | `TestE2E` on the runner: `@target:deployed` features against the server image on Docker services | `infraweave-lab run deployed` |
| [vcs-providers.md](vcs-providers.md) | `TestE2E`: the five VCS providers against their real services | `infraweave-lab run vcs --provider <provider>` |
| [objectstore-kek-cloud.md](objectstore-kek-cloud.md) | `TestE2E`: the object store contract and the KEK and signer providers against real clouds | `infraweave-lab run objectstore-cloud`, `infraweave-lab run kek-cloud` |
| [federation.md](federation.md) | `TestE2E`: run credentials and OIDC federation from every cloud's pool into every cloud, per host | `infraweave-lab run federation-<cloud>` |
| [managed-cloud-platform.md](managed-cloud-platform.md) | `TestE2E`: the platform scenario on one host cloud with worker pools on all three clouds | `infraweave-lab run workers-<cloud>` |
| [bootstrap.md](bootstrap.md) | the one-time cloud roots and the secrets they produce | `infraweave-lab bootstrap <root>` |

Each scenario file has the same sections: what it proves, trigger and
cadence, selection, platform and prerequisites, entry point, system under
test, evidence, cleanup and readback, pass, skip and fail rules, cost and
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
and prints one plan for what the cache cannot see: the feature files
`TestAccFeatures` runs, grouped by partition, the suites, the images and
FIPS. It also decides whether each Go job runs at all. Each entry carries
the reason it was selected. CI fans out from the plan, and a developer
runs the same command locally.

- **Base.** The plan diffs the pull request's head against its merge-base
  with `main`. It reads the maps recorded at that merge-base, or the
  newest of its 50 first parents that has them.
- **Features.** Main's runs record each feature's coverage, with one
  `GOCOVERDIR` per feature. A changed package selects every feature that
  covers it. A changed feature file or step package selects its features.
  Selected features run in their partitions' jobs; a partition with
  nothing selected does not start. A feature whose scenarios all run in
  labs has no entry, since only a pull request partition's run records
  features.
- **Suites.** Each suite file declares its `platform` (`containers`,
  `dockerservices`, `kubecluster`, `vcs`, `aws`, `azure` or `google`) and
  the Terraform `roots` it applies. A suite whose platform
  runs on the runner (`containers`, `dockerservices` or `kubecluster`) is
  selected when it runs a selected feature, or when its suite file, a
  listed root, or its platform package or a package that one links
  changes. A suite on `dockerservices` or `kubecluster` runs against a
  deployment whose servers are not the harness's subprocesses, so its
  coverage has no feature: its run records the suite's own entry, and it
  is also selected when that entry covers a changed package or the map
  has none. A suite whose `target` is `deployed` runs the server image,
  so it is also selected when the plan selects `server-image` or
  `internal/devtools/lab/deployed`, which deploys that image, or a
  package it links changes. A suite that needs outside infrastructure is
  never selected.
- **Images.** `runner-images` is selected by a change under
  `deploy/images/` other than its lock, upstream and notes files;
  `server-image` by a change under `deploy/infraweave-image/` or to a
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
    `deploy/helm/`, `deploy/images/images.lock.json` or `imagectl.py`, or
    a package `cmd/infraweave` links.

  Unit and native run together or not at all. When they run, they run
  every package on the cache. A docs change that no test reads runs no Go
  job.
- **Non-Go files.** Tests read repository files only through
  `test/repofiles` (see [unit.md](unit.md#repository-reads)). A package
  whose tests read a changed file runs again through the cache. A file the
  acceptance test binary read selects every feature, as main's read map
  records. A diagram-only change reruns docscheck, whose tests read the
  diagrams. A path nothing reads selects nothing.
- **Everything.** The plan selects everything when any of these change or
  are missing: `go.mod` or `go.sum`, the `Makefile`, `.github/workflows/`,
  `.golangci.yml`, `.testcoverage.yml`, the suite files in
  `test/lab/suites`, the selector itself (`internal/devtools/lab/plan`,
  `tools/infraweave-lab`), or the selection maps. Anything the plan
  cannot attribute also selects everything: a base or head that does not
  resolve, a `go list` failure, a feature it cannot parse or place.
  Everything is every feature, every runner-local suite, every image,
  FIPS and every Go job, each with the rule as its reason; Go's cache
  still decides the packages. None of these is an error exit.

The plan is JSON, `schema: 1`:

```json
{
  "schema": 1,
  "base": "<merge-base commit>",
  "head": "worktree",
  "maps": "<commit the maps were recorded at, or null>",
  "everything": null,
  "features": {"partitions": [{"name": "core", "entries": [{"name": "features/<area>/<topic>.feature", "reasons": ["..."]}]}]},
  "suites": {"entries": [{"name": "policies", "reasons": ["runs selected feature features/..."]}]},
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
`--explain <feature|suite|image|fips|tests|build|lint|workers|path>`
prints the chain of reasons behind an entry.
The maps' formats are in [unit.md](unit.md#repository-reads) and
[acceptance-process.md](acceptance-process.md#selection).

A selection miss is a test the plan should have selected and did not.
When a job of a pull request fails, and no newer push has superseded the
run, the `misses` job runs each failed feature again on the pull
request's base, in the suite and FIPS mode it failed in, and
`infraweave-lab misses` compares the results. One that fails on the base
too is a confirmed miss of an earlier change: `main` is red, and is fixed
before anything else merges. The paths changed since the feature's last
pass, which hold the change that broke it, join that feature's entry in
the next maps `main` publishes, so the plan selects it when they change
again. Each confirmed miss opens a `selector-miss` issue, labelled
`area:testing` and `bug`, or comments on the open one. Nothing reruns on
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

- `unit`, on three systems, and `native` run every package on the cache
  restored from `main` when the plan selects the Go tests;
- `lint`, `build` and `vuln`, and `worker-artifacts` run when the plan
  selects `lint`, `build` and `workers`;
- `accept` and `fips-tests` take the matrix
  `infraweave-lab matrix [--fips] --plan plan.json` prints;
- `lab-suite` runs the plan's `policies` and `kubernetes` suites, and
  `deployed` the `deployed` suite, each through `infraweave-lab run`;
- `fips-unit`, `fips-tests` and `fips-only` run when the plan selects
  FIPS;
- `images` and `server-image` build the plan's images;
- `parity`, which needs every partition's results, runs only when the
  plan selects everything;
- `coverage` merges the run's coverage with `main`'s baseline for what the
  run skipped and enforces 95% in total and 90% per package, as
  `.testcoverage.yml` sets.

A job with nothing selected is skipped. `Quality gate` fails when any job
it needs failed or was cancelled, and passes a skipped job only when the
plan selected nothing for it.

Every run records what the next plan reads: its partitions and its
`dockerservices` and `kubecluster` suites run with `--record-features`,
its unit and native runs set `INFRAWEAVE_TEST_READS`,
and the `maps` job joins them, with the maps of `main` for what the run
skipped, into `selection-maps-<merge commit>`. The `coverage` job leaves
the merged coverage as `coverage-baseline-<merge commit>`. A pull
request's Actions cache is its own, so `unit`, `native`, `fips-unit` and
the FIPS shards age the cache entries restored from `main` before their
builds and pack the entries they used or wrote, with the outputs those
entries name, into `go-cache-<kind>-<system>-<arch>-<job>` at their end
([`infraweave-lab gocache`](infraweave-lab.md#infraweave-lab-gocache)).

On a push to `main`, `publish` finds the landed pull request's last
passing run whose tree equals the pushed commit's, and publishes under
the pushed commit its selection maps, joined with the selection misses
confirmed since the last publish, its coverage baseline, and each
system's Go build and test cache, unpacked from its jobs' packs on a
runner of that system. It runs no test. It then runs `infraweave-lab maps
check`, which fails when the newest published maps are stale or lack a
feature file of `main`'s tree. A push no passing run tested publishes
nothing and says so in its summary; the next plans read the newest older
maps and diff from their commit, so what landed unpublished stays
selected.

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
| [Unit](unit.md), three systems | `TestUnit` | every package, the cache skipping the unchanged | – | – | – |
| [Process partitions](acceptance-process.md) | `TestAcc` | selected features | – | – | stress: weekly when changed, and on dispatch; not approved |
| [Native `TestAcc`](acceptance-process.md) | `TestAcc` | every package, the cache skipping the unchanged | – | – | – |
| [FIPS](acceptance-process.md#fips) | as above | when the plan selects FIPS | – | – | – |
| [postgres-next](acceptance-process.md#postgres-next) | `TestAcc` | – | – | `core`, `identity`, native, when their inputs changed | – |
| Newest tool releases (`vendors-upstream`) | `TestAcc` | – | – | when a release index changed | – |
| [Local platforms](local-platforms.md) | `TestE2E`, on the runner | when selected | – | – | – |
| [Deployed target](deployed-target.md) | `TestE2E`, on the runner | when selected | – | – | – |
| [VCS providers](vcs-providers.md) | `TestE2E`, outside | – | – | all five, when what they cover changed; feeds the baseline | – |
| [objectstore-cloud, kek-cloud](objectstore-kek-cloud.md) | `TestE2E`, outside | – | – | – | approved; weekly when changed, always before a release and on dispatch |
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
  (`vcs-lab.yml`), the newest tool releases (`vendors-upstream.yml`) and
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
`make accept PARTITION=<name>` runs one partition in full.

## Glossary

- **Lab.** The `infraweave-lab` tool and its runs, nothing else.
- **Suite.** One YAML file in `test/lab/suites`: what one
  `infraweave-lab run <suite>` runs.
- **Partition.** A set of scenarios that one CI job runs, placed by tag.
- **Platform.** A suite's lab platform, what `infraweave-lab` provisions
  before its scenarios start: `containers`, `dockerservices`,
  `kubecluster`, `vcs`, `aws`, `azure` or `google`.
- **Target.** What the scenarios test: `process`, infraweave built from
  the checkout and started by the harness, or `deployed`, an infraweave
  a platform deployed.
- **Provider.** One external service a platform reaches: a VCS provider
  or a managed cloud.
- **Run space, `{space}`.** The space a scenario creates everything in:
  the run space the manifest names on a deployed target, the top space on
  a process target.
- **Deployment manifest.** `acceptance.json`, the one file a platform
  hands the scenarios, typed in `test/lab/deployment`.
- **Plan.** `infraweave-lab plan`'s output: the features, suites, images
  and FIPS a change selects, each with its reason.
- **Selection maps.** `features.json` and `reads.json`, recorded by each
  pull request's run and published by `main`, which the plan reads.
- **Coverage baseline.** `main`'s coverage per unit system, feature and
  suite, which a pull request's gate merges for what it skipped.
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
  cache, the plan's feature map, capability profile selection or FIPS rule,
  or a change since the last pass.
- [terraform-layout](../diagrams/test/terraform-layout.drawio.svg): the
  `test/terraform` tree, with the one-time roots' remote state.
- [image-build](../diagrams/test/image-build.drawio.svg): the bake file,
  the image tool and the publishing workflows.
- One folder for each provisioned test infrastructure, listed in the
  [diagram index](../diagrams/README.md#test).
