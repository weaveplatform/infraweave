# product-feature-acceptance

## What it proves

The served API and its behaviour against real dependencies: the
gherkin feature scenarios in `test/acceptance/features/<area>/` against
`infraweave` built from the checkout with `-cover`, split across CI jobs
by parallel job partition.

**Kind.** `TestAcc`: the tests need only Docker on the runner, for
testcontainers, the binary built from the checkout and the emulators.
`TestAccFeatures` runs the features against the process target, for
capability profiles on `local-testcontainers` only, and refuses to start
when `INFRAWEAVE_LAB_MANIFEST` is set: every run against a deployment
manifest goes through `TestE2EFeatures`. The other `TestAcc` go test
functions, the ones beside the code, are
[`go-acceptance-packages`](go-acceptance-packages.md).

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/product-feature-acceptance.yaml` | `local-testcontainers` | runs |

## Run trigger cadence

`pull-request` and `developer-machine`. The next-PostgreSQL run is
`nightly-if-changed` and `manual-dispatch`; the stress run is
`weekly-if-changed` and `manual-dispatch`, with no approval. The file
declares both, with its `postgresNext` and `stress` keys.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | the parallel job partitions `infraweave-lab select-tests` selects, each run whole; the FIPS jobs when the test selection selects FIPS, with the same selection |
| `main-publish` | what `pull-request` runs, when the Publish workflow runs the gate on a pushed commit no passing pull-request run tested |
| `nightly-if-changed` | postgres=next on the `core` and `identity` parallel job partitions (`nightly.yml`), when the store packages or the next major's image changed |
| `weekly-if-changed`, `manual-dispatch` | stress on the `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials` and `runs` parallel job partitions; the weekly run only when something it covers changed |

- **Parallel job partitions.** A pull request selects whole
  parallel job partitions; nothing is recorded per feature. A changed feature file
  under `test/acceptance/features` selects each parallel job partition
  that places one of its gherkin feature scenarios. Every
  parallel job partition is selected by a change to any other file of the features'
  test binary's directory, to a package the features' test binary links
  with its tests, to a package a shipped binary under `cmd/` links, which
  the harness builds and runs as subprocesses, or to a path the read map's
  entry for the features' test binary lists. A change the local
  testcontainers package links selects every parallel job partition of a
  capability profile on `local-testcontainers`. A package that neither
  the features' test binary nor a shipped binary links selects none. A
  selected parallel job partition runs whole, and one with nothing
  selected does not start. A capability profile that runs
  gherkin feature scenarios on a deployment, such as
  [`policy-workflows`](policy-workflows.md), is selected by the same
  import-graph rule, by a changed feature file it runs, by a Terraform
  root, by its provisioned test infrastructure's package and, for target
  `deployed`, by the server image.
- **Placement.** A gherkin feature scenario runs in the first
  parallel job partition of `terraform-plans`, `terraform-vcs`, `terraform`,
  `run-credentials`, `runs`, `integrations`, `identity` and `core` that
  lists one of its tags, after the capability profiles' tag groups have
  taken theirs; `core` takes every gherkin feature scenario no group
  lists.
- **FIPS.** The test selection selects the FIPS jobs only when a change touches
  `go.mod` or `go.sum`, a package that imports a `crypto/...` or
  `golang.org/x/crypto/...` package directly, or the build flags.

The gherkin placement and the capability profiles are YAML files in
`test/lab/hosting-environments`. Both `infraweave-lab` and the harness read
them through the public package `test/lab/capabilityprofile`, whose
`TestUnitEveryGherkinTagIsPlaced` fails on a tag no placement group lists.

## Provisioned test infrastructure and prerequisites

`local-testcontainers` on `ubuntu-latest` with Docker (see
[provisioned test infrastructure](provisioned-test-infrastructure.md#local-testcontainers)).
testcontainers starts what a gherkin feature scenario's tags name, from
the digests in `test/deps/images.go`: PostgreSQL, RustFS,
fake-gcs-server, Azurite, Vault, Gitea, k3s, moto and navikt's
mock-oauth2-server. In-process fakes serve the five version control
providers, the cloud STS endpoints (`awsfake`, `entrafake`, `gcpfake`),
OIDC and SAML. Terraform, OpenTofu, Terragrunt and kubectl come from
`test/deps/tools.go`. None is optional in CI.

## Entry point

```sh
# one parallel job partition, as make accept PARALLEL_JOB_PARTITION=core
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core
# the same under certified FIPS
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core --fips
# exactly these feature files of the parallel job partition
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition identity \
  --features features/auth/sessions_unavailable.feature
infraweave-lab progress test/acceptance/out    # the bounded progress trace while go test buffers output
make accept                        # the parallel job partitions the test selection selects, then go-acceptance-packages on the cache
make accept ALL=1                  # every parallel job partition, and go-acceptance-packages with the cache off and shuffled
make accept-stress PARALLEL_JOB_PARTITION=runs   # one parallel job partition under the default stress
```

In CI, the `quality-gate.yml` job
`local-machine · product-feature-acceptance · parallel-job-partition=<parallel job partition>`
runs the first command for each parallel job partition the test selection selects,
and `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=<parallel job partition>`
adds `--fips`. In `nightly.yml`, `local-machine · product-feature-acceptance · postgres=next · parallel-job-partition=core` and
`local-machine · product-feature-acceptance · postgres=next · parallel-job-partition=identity` call `make accept PARALLEL_JOB_PARTITION=<parallel job partition>`
with `INFRAWEAVE_POSTGRES=next`, and `local-machine · product-feature-acceptance · stress=true · parallel-job-partition=<parallel job partition>`
calls `make accept-stress PARALLEL_JOB_PARTITION=<parallel job partition>`.

`INFRAWEAVE_ACCEPT_TAGS`, or `--tags`, narrows a run with a Cucumber tag
expression. Each run prints the seed of its gherkin feature scenario
order, and `INFRAWEAVE_ACCEPT_SEED` set to it repeats that order.
`make accept` and `make accept PARALLEL_JOB_PARTITION=<parallel job partition>`
call `infraweave-lab run`, which is the only entry point to the acceptance
runs. A `run` of a parallel job partition writes coverage and
`cucumber.json` to `cover/accept`. Its log and `result.json` go to
`--directory`, by default
`test/acceptance/out/lab/<hosting-environment>/<capability-profile>`.
`--features` takes feature files relative to `test/acceptance`, joined
into `INFRAWEAVE_ACCEPT_FEATURES` with ";" on every operating system; a
list that selects no gherkin feature scenario in the
parallel job partition fails, as a focus expression that selects none does, and so
does a listed feature none of whose gherkin feature scenarios ran when no
tag expression narrows the run. `infraweave-lab run` fails a features run
whose `cucumber.json` shows no gherkin feature scenario, or any step
skipped or undefined. `--stress` alone sets the default stress,
`refuse=0.2,latency=500ms,cpus=0.5`, and `--fips` sets
`GOFIPS140=certified` and `GODEBUG=fips140=only`, as `FIPS=1` does.

## System under test

`infraweave all`, `launcher` and `runner` as subprocesses of the harness,
built from the checkout, each gherkin feature scenario with its own
database, object store prefix and server. Steps drive the API through
`pkg/sdk`.

### FIPS

Each FIPS job runs the same selection with the binary built with
`GOFIPS140=certified` and every process run with `GODEBUG=fips140=only`.
The required aggregate, `fips-only`, is an `infraweave-lab` command.
FIPS coverage is not merged. The FIPS jobs run only when the test selection selects
FIPS (see [Selection](#selection)).

### postgres-next

The `postgres=next` dimension, `INFRAWEAVE_POSTGRES=next`, runs `core`, `identity` and
[`go-acceptance-packages`](go-acceptance-packages.md) on the next
PostgreSQL major. It runs nightly in `nightly.yml` when the store
packages or the next major's image changed since its last pass, never on
a pull request, and never blocks a merge; a failure opens an issue, or
comments on the open one. Its parallel job partitions are the
`postgresNext.parallelJobPartitions` of `product-feature-acceptance.yaml`,
and `infraweave-lab matrix postgres-next` prints the job's matrix from the
files that declare `postgresNext`.

### Stress

`make accept-stress` runs a parallel job partition under the stress
`INFRAWEAVE_ACCEPT_STRESS` names, by default a fifth of the signed uploads
refused, 500ms on each object store request and half a CPU for each run
container. `nightly.yml` runs it weekly, and on dispatch, on the
`stress.parallelJobPartitions` of `product-feature-acceptance.yaml`,
which `infraweave-lab matrix stress` prints; a failure is triaged as a
product defect or a harness assumption.

## Evidence

Per parallel job partition: `cover/accept` with `cucumber.json`, the
gherkin feature scenario count in the job summary, and
`out/progress.jsonl`. A failed gherkin feature scenario leaves its logs,
configuration and database dump in `test/acceptance/out/<gherkin feature scenario>/`,
uploaded as
`evidence-local-machine-product-feature-acceptance-<parallel-job-partition>`.
Every process a run starts writes coverage to `cover/accept`, which the
job uploads as the parallel job partition's one coverage entry.

The `coverage` job merges the parallel job partitions' coverage with
`main`'s coverage baseline for every parallel job partition the run
skipped, and enforces 95% in total and 90% per package.

## Cleanup and readback

Each test binary removes its own containers; a runner's containers end
with the runner.

## Pass, skip and fail rules

- Pass: every selected gherkin feature scenario passes.
- Locally, a `TestAcc` test without a reachable Docker daemon skips and
  names what it skipped.
- CI sets `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, so a
  gherkin feature scenario skipped for want of Docker fails the run.
- A focus expression that selects no gherkin feature scenario fails.
- `infraweave-lab run` fails a features run with no
  gherkin feature scenario, or with a skipped or undefined step, on every operating
  system.
- A deferred capture is an explicit skip that names its implementation
  issue, counted apart from passes.
- postgres=next and stress=true failures open an issue and never block a
  merge.
- A failed feature that also fails on the pull request's base is a
  confirmed selection miss: `main` is red and is fixed first, the miss
  opens a `selector-miss` issue, and the selector's code is fixed so the
  change that broke it selects it; no path joins a map; see
  [README.md](README.md#selection).

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- SELECTION-02 ([#1193](https://github.com/weaveplatform/infraweave/issues/1193)):
  the test selection diffs a pull request from its merge base only.
- SELECTION-03b ([#1236](https://github.com/weaveplatform/infraweave/issues/1236)):
  a narrower run-everything list.
- SELECTION-05 ([#1194](https://github.com/weaveplatform/infraweave/issues/1194)):
  workflow outputs from the test selection instead of the `jq` blocks.
- SELECTION-06 ([#1195](https://github.com/weaveplatform/infraweave/issues/1195)):
  CI matrices generated from the capability profile files.
