# Test strategy

Status: target strategy, owned by Epic UNIT #1019 (with UNIT-01 #1034 and UNIT-03 #1036), Epic LAB #1018 and Epic ACC #1043; today a pull request runs what `infraweave-lab plan` selects, and everything until the merge queue has published selection maps; `quality-gate.yml` runs in full on `merge_group`, where it records and publishes the maps, and the queue gates merges under the ruleset below; a queue run with a failure runs the miss report, which opens a `selector-miss` issue per failure outside every grouped pull request's plan; nightly runs postgres-next, the map drift check and Saturday's stress; every run of `quality-gate.yml` and `nightly.yml` ends with a `timings` job that writes each job's queue and run time to the run's summary.

This directory records, for each test scenario, what it proves, when it
runs, what selects it and what counts as a pass. Decision
[0016](../research/decisions/0016-testing-and-acceptance.md) holds the
rules every scenario shares: test kinds, the harness, the evidence rule
and the coverage gate. The tickets cite these files as their source of
truth. [infraweave-lab.md](infraweave-lab.md) is the design of
`infraweave-lab`, the tool every scenario runs through: its model, every
command and setting, when to use each, and the rules decided for it.

## Test kinds

A test's name states what it needs, and so where it can run.
`TestUnitTestNames` (`api/testnames_test.go`) accepts exactly these three
prefixes (LAB-04 #1023).

| Kind | Needs | Selected on a pull request | Runs |
|---|---|---|---|
| `TestUnit` | nothing outside the test process | through the import graph | on Linux, macOS and Windows |
| `TestAcc` | only Docker on the runner: testcontainers, the binary built from the checkout, and emulators | native packages through the import graph, into the plan's `acc` section; `TestAccFeatures` per feature file | native packages as `infraweave-lab run native [--plan plan.json]`, a suite of kind `packages`; `TestAccFeatures` against the process target, in its partitions, for suites on platform `containers` only |
| `TestE2E` | infrastructure `infraweave-lab` provisions, or a live service | only a suite whose platform runs entirely on the runner, when the plan selects it | see below |

A `TestE2E` test fails, and never skips, when a prerequisite is missing.
A provider its suite file declares optional reports as skipped, never as
passed.

- **On the runner.** A suite whose platform runs entirely on the runner
  ([`dockerservices`, `kubecluster`](local-platforms.md), or the
  [`deployed` suite](deployed-target.md) on Docker services) runs on a pull
  request when the plan selects it, and always in the merge queue.
- **Outside infrastructure.** A suite that needs managed clouds, live VCS
  providers, or real buckets and keys never runs on a pull request or in
  the merge queue. It runs on its own cadence: the
  [VCS providers](vcs-providers.md) and
  [`objectstore-cloud`](objectstore-kek-cloud.md) nightly;
  [`kek-cloud`](objectstore-kek-cloud.md) and the cloud platforms weekly,
  approved once per run, and before each release.

Each suite file declares its platform and Terraform roots (`platform:`,
`roots:`; UNIT-01 #1034). Suites on platform `containers` run the feature
files through `TestAccFeatures`. Every suite on any other platform
(`dockerservices`, `kubecluster`, `vcs` and the clouds) runs the same
feature files through `TestE2EFeatures`, whether its server is a process
from the build or a deployed image, and a missing lab prerequisite fails
it. LAB-04 #1023 adds the process-target entry point and ACC-02 #1045 the
deployed one.

The VCS providers' source contracts are `TestE2E<Provider>Lab` (LAB-08
#1027). The real-cloud object store, KEK and signer tests are `TestE2E`
tests that LAB-16 #1059 names.

## Scenarios

| File | Scenario | Entry point |
|---|---|---|
| [unit.md](unit.md) | `TestUnit`: selected by package, on Linux, macOS and Windows | `make test` |
| [acceptance-process.md](acceptance-process.md) | `TestAcc`: godog features against the process target, native packages, FIPS and postgres-next | `infraweave-lab run <partition>`, `infraweave-lab run native` |
| [local-platforms.md](local-platforms.md) | `TestE2E` on the runner: the `dockerservices` and `kubecluster` suites | `infraweave-lab run policies`, `infraweave-lab run kubernetes` |
| [deployed-target.md](deployed-target.md) | `TestE2E` on the runner: `@target:deployed` features against the server image on Docker services | `infraweave-lab run deployed` |
| [vcs-providers.md](vcs-providers.md) | `TestE2E`: the five VCS providers against their real services | `infraweave-lab run vcs --provider <provider>` |
| [objectstore-kek-cloud.md](objectstore-kek-cloud.md) | `TestE2E`: the object store contract and the KEK and signer providers against real clouds | `infraweave-lab run objectstore-cloud`, `infraweave-lab run kek-cloud` |
| [federation.md](federation.md) | `TestE2E`: run credentials and OIDC federation on each real cloud | `infraweave-lab run federation-<cloud>` |
| [managed-cloud-platform.md](managed-cloud-platform.md) | `TestE2E`: the platform scenario and one cloud's worker pools | `infraweave-lab run workers-<cloud>` |
| [multicloud-workers.md](multicloud-workers.md) | `TestE2E`: three clouds' pools against one platform, and the HOST-06 proof | `infraweave-lab run workers-multicloud` |
| [bootstrap.md](bootstrap.md) | the one-time cloud roots and the secrets they produce | `infraweave-lab bootstrap <root>` |

Each scenario file has the same sections: what it proves, trigger and
cadence, selection, platform and prerequisites, entry point, system under
test, evidence, cleanup and readback, pass, skip and fail rules, cost and
approval, and owning tickets.

## Selection

One selector, `infraweave-lab plan`, reads the diff and prints one plan.
Each entry names a unit package, a feature, a partition, a lab suite or an
image, with the reason it was selected. CI fans out from the plan, and a
developer runs the same command locally. It replaces the `changes` job's
image diff in `quality-gate.yml`.

- **Base.** The plan diffs the PR head against its merge-base with `main`.
  It reads the maps recorded at that merge-base, or the newest older ones.
- **Unit and native `TestAcc`.** A changed Go file selects its package and
  every package whose test binary links it, through the import graph of
  `linux`, `darwin` and `windows` joined. Build-tagged and OS-suffixed files
  count as their package. A `_test.go` file, testdata or another file in a
  package's directory that it neither compiles nor embeds selects that
  package alone. Packages with `TestUnit` tests go into the plan's `unit`
  section, packages with a `TestAcc` test other than `TestAccFeatures` into
  its `acc` section.
- **Features.** Main's runs record each feature's coverage, with one
  `GOCOVERDIR` per feature. A changed package selects every feature that
  covers it. A changed feature file or step package selects its features.
  Selected features run in their partitions' jobs; a partition with
  nothing selected does not start.
- **Suites.** Each suite file declares its `platform` (`containers`,
  `dockerservices`, `kubecluster`, `vcs`, `aws`, `azure`, `google` or
  `multicloud`) and the Terraform `roots` it applies. A suite whose platform
  runs on the runner (`containers`, `dockerservices` or `kubecluster`) is
  selected when it runs a selected feature or a listed root changes, and
  when its platform package changes once those exist. A suite that needs
  outside infrastructure is never selected.
- **Images.** `runner-images` is selected by a change under
  `deploy/images/` other than its lock, upstream and notes files;
  `server-image` by a change under `deploy/infraweave-image/` or to a
  package `cmd/infraweave` links.
- **Non-Go files.** A file selects the packages whose tests read it, as
  main's runs record. Tests read repository files only through one helper,
  which records each read (see [unit.md](unit.md#repository-reads)). A
  diagram-only change runs docscheck. A path no test reads selects nothing.
- **Everything.** The plan selects everything when any of these change or
  are missing: `go.mod` or `go.sum`, the `Makefile`, `.github/workflows/`,
  `.golangci.yml`, `.testcoverage.yml`, the suite files in
  `test/lab/suites`, the selector itself (`internal/devtools/lab/plan`,
  `tools/infraweave-lab`), or the coverage and read maps. Anything the plan
  cannot attribute also selects everything: a base or head that does not
  resolve, a `go list` failure, a feature it cannot parse or place. Every
  section then lists all its entries, the runner-local suites only, each
  with the rule as its reason. None of these is an error exit.

The plan is JSON, `schema: 1`:

```json
{
  "schema": 1,
  "base": "<merge-base commit>",
  "head": "worktree",
  "maps": "<commit the maps were recorded at, or null>",
  "everything": null,
  "unit": {"entries": [{"name": "<import path>", "reasons": ["changed internal/x/y.go"]}]},
  "acc": {"entries": [], "reason": "<why nothing is selected>"},
  "features": {"partitions": [{"name": "core", "entries": [{"name": "features/<area>/<topic>.feature", "reasons": ["..."]}]}]},
  "suites": {"entries": [{"name": "policies", "reasons": ["runs selected feature features/..."]}]},
  "images": {"entries": [{"name": "server-image", "reasons": ["the server binary links ..."]}]}
}
```

`everything` is `null` or `{"rule": "<base|head|path|go-list|features|maps>",
"detail": "..."}`. `--format text` prints the same, and `--explain
<package|feature|suite|image|path>` prints the chain of reasons behind an
entry. The maps' formats are in [unit.md](unit.md#repository-reads) and
[acceptance-process.md](acceptance-process.md#selection).

## Merge queue and coverage gate

A GitHub merge queue gates every merge. It groups up to three pull
requests, runs the full suite on the merge commit and splits the group
when it fails. The queue's run is the only one that enforces the coverage
gate: 95% in total and 90% per package, merged across unit runs on three
operating systems and every acceptance run, as `.testcoverage.yml` sets.
It also runs every FIPS shard. A maintainer adds each pull request to
the queue by hand, dependency updates included; nothing merges on its own.

`quality-gate.yml` runs on `merge_group` with the same jobs as on a pull
request, each in full: the runner images build whatever the diff, every
FIPS shard in the catalogue runs and `fips-only` requires all of them, and
`coverage` enforces 95/90 on the merge commit, and a pull request skips
it under the same name.

The `plan` job comes first on every event. On a pull request it runs
`infraweave-lab plan --head <merge commit>`, whose base is the merge-base
with `main`, uploads the plan as the `plan` artifact and hands each job
its part: `unit` and `fips-unit` run `make test PACKAGES=<packages>`,
`native` runs `infraweave-lab run native --plan plan.json`, `accept` and
`fips-tests` take the matrix `infraweave-lab matrix [--fips] --plan`
prints, `lab-batch` the plan's `policies` and `kubernetes` suites, and
`images` and `server-image` its images. A job with nothing selected is
skipped, and `parity`, which needs every partition's results, runs only
when the plan selects everything. Any other event selects everything.
The `gate` job passes a skipped job only on a pull request whose plan
selected nothing for it.

The queue's run records the selection maps: its unit and native runs set
`INFRAWEAVE_TEST_READS`, its partitions run with `--record-features`, and
the `maps` job joins them with `infraweave-lab maps reads` and
`maps features` into `selection-maps-<merge commit>`. The queue merges
the commit it tested, and on the push to `main`, `selection-maps.yml`
re-publishes that artifact for 90 days.

Dependency pull requests, from Dependabot, `deps-refresh.yml` and
`tools/runnerimages/pr.sh`, open and wait for a maintainer like any
other. The queue makes the merge, so push workflows on `main` run after
it.

### Repository settings

A maintainer sets these by hand; no workflow changes repository settings.

- **Ruleset** on the default branch, enforcement active, no bypass:
  - *Require merge queue*: merge method squash; build concurrency 2;
    minimum group size 1; maximum group size 3; wait 5 minutes to meet
    the minimum group size; "Require all queue entries to pass required
    checks" on, so a failing entry leaves the group and the entries
    behind it are rebuilt without it; status check timeout 120 minutes,
    above the longest chain of job budgets in the gate (`plan` 10,
    `fips-unit` 20, a FIPS shard 75 and `fips-only` 5).
  - *Require status checks to pass*: `Quality gate` and
    `✅ Validate PR Title`, both from GitHub Actions. "Require branches to
    be up to date" off: the queue tests the merge commit with the branch
    already on top of `main`.

Both required checks report on `pull_request` and `merge_group`.
`Quality gate` fails when any job it needs failed or was cancelled, and
passes a skipped job only on a pull request whose plan selected nothing
for it, which never happens in the queue.
`✅ Validate PR Title` checks the title on the pull request and passes in
the queue, since the squash commit takes the title already checked.

A pull request runs only its plan, FIPS shards included. The queue reports
each test that failed outside the PR's selection, and each one is a
selector bug. Selection has no report-only period: it switches on once
the queue gates merges.

## What runs where

| Scenario | Kind | Pull request | Merge queue | Push to `main` | Nightly | Weekly | Release |
|---|---|---|---|---|---|---|---|
| [Unit](unit.md), three OSes | `TestUnit` | selected packages | all | – | – | – | – |
| [Process partitions](acceptance-process.md) | `TestAcc` | selected features | all | – | – | stress, Saturday | – |
| [Native `TestAcc`](acceptance-process.md) | `TestAcc` | the plan's `acc` section | all | – | – | – | – |
| [FIPS](acceptance-process.md#fips) | as above | as the non-FIPS selection | all | – | – | – | – |
| [postgres-next](acceptance-process.md#postgres-next) | `TestAcc` | – | – | – | `core`, `identity`, native | – | – |
| [Local platforms](local-platforms.md) | `TestE2E`, on the runner | when selected | all | – | – | – | – |
| [Deployed target](deployed-target.md) | `TestE2E`, on the runner | when selected | always | – | – | – | – |
| [VCS providers](vcs-providers.md) | `TestE2E`, outside | – | – | – | all five | – | – |
| [objectstore-cloud](objectstore-kek-cloud.md) | `TestE2E`, outside | – | – | – | yes | – | – |
| [kek-cloud](objectstore-kek-cloud.md) | `TestE2E`, outside | – | – | – | – | approved | approved |
| [Federation](federation.md) | `TestE2E`, outside | – | – | – | – | approved | approved |
| [Managed cloud platform](managed-cloud-platform.md) | `TestE2E`, outside | – | – | – | – | approved | approved |
| [Multicloud workers](multicloud-workers.md) | `TestE2E`, outside | – | – | – | – | approved | approved |
| Coverage gate | – | – | yes | – | – | – | – |
| Coverage and read maps | – | – | recorded | published from the queue's run | drift check | – | – |
| Miss report | – | – | when a job fails | – | – | – | – |

Push to `main` runs only `release-please.yml` and the publishing it
calls, `runner-images.yml` when the image definitions change, the map
refresh from the queue's run, and `go-caches.yml`. Nothing reruns the
suite on a push to `main`. `go-caches.yml` compiles the unit test
binaries with `make test`'s flags on the three systems, and again as
certified FIPS builds, without running them, and saves the Go build
caches: a cache saved on a pull request or queue branch is visible to
that branch alone, so pull requests and the queue restore main's. Nightly runs only what pull requests and the queue never run:
the VCS providers (`infraweave-lab.yml`), postgres-next and the map
drift check (`nightly.yml`), `objectstore-cloud` and
`vendors-upstream.yml`. The queue runs every partition and native, so
the nightly does not run them again. Stress runs on Saturdays. "Approved" means a maintainer
approves the run once in its GitHub environment. The pre-release trigger
is decided in #1047.

The drift check, `infraweave-lab maps check`, fails when main's newest
maps are more than a day older than main, or have no entry for a tested
package or a feature file of main's tree. A plan with stale maps selects
too little without failing, so the check is what notices.

A merge queue run with a failed job runs the miss report:
`infraweave-lab misses` plans each grouped pull request again, as the
commit the queue made of it against its parent, and reads the failed
packages of the unit and native runs (`go test -json` and the native
log) and the failed features of the partitions (`cucumber.json`). Each
failure that no grouped plan selected is listed in the job summary and
opens a `selector-miss` issue, labelled `area:testing` and `bug`, or
comments on the open one. The report never changes the run's result.

Every run of `quality-gate.yml` and `nightly.yml` ends with a `timings`
job, which writes each job's queue time (`created_at` to `started_at`)
and run time to the run's summary; the plan job's summary records the
selection's size. Larger
runners are a separate decision, taken a month after selection is on.

## Local development

`make test` and `make accept` run everything. `make gate` always runs
everything. `make accept PARTITION=<name>` runs one partition in full.
Planned in #1057: `make test` and `make accept` run the plan for the
working tree against `origin/main`, and `ALL=1` runs everything; neither
works yet.

## Diagrams

- [architecture-matrix](../diagrams/test/architecture-matrix.drawio.svg):
  each scenario's trigger, entry point, platform, tests and system under
  test.
- [architecture-components](../diagrams/test/architecture-components.drawio.svg):
  the triggers, entry points, `infraweave-lab`'s packages, the suite files
  and the Terraform roots.
- [terraform-layout](../diagrams/test/terraform-layout.drawio.svg): the
  `test/terraform` tree, with the one-time roots' remote state.
- [kubecluster/lab](../diagrams/test/kubecluster/lab.drawio.svg),
  [vcsplatform/providers](../diagrams/test/vcsplatform/providers.drawio.svg)
  and the [cloudplatform](../diagrams/README.md#test) diagrams: one
  platform each.
