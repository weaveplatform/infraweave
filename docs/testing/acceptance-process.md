# Acceptance against the process target

## What it proves

The served API and its behaviour against real dependencies: the godog
features in `test/acceptance/features/<area>/` against `infraweave` built
from the checkout with `-cover`, and the native `TestAcc` suites beside
the code (the `sqltest`, `objectstoretest`, `queuetest` and `kektest`
contracts, and `TestAccCaptures`).

**Kind.** `TestAcc`: the tests need only Docker on the runner, for
testcontainers, the binary built from the checkout and the emulators.
`TestAccFeatures` runs the features against the process target, for
suites on `local-testcontainers` only, and refuses to start when
`INFRAWEAVE_LAB_MANIFEST` is set: every run against a deployment manifest
goes through `TestE2EFeatures`. Every other `TestAcc` function is a
native package test.

## Trigger and cadence

Every pull request, and locally. postgres-next runs nightly when its
inputs changed. Stress runs weekly and on dispatch, with no approval;
the weekly run is skipped when nothing it covers changed since its last
pass.

## Selection

| Where | What runs |
|---|---|
| Pull request | the parallel job partitions `infraweave-lab plan` selects, each run whole, and every native package on Go's cache from `main`; the FIPS shards when the plan selects FIPS, with the same selection |
| Push to `main` | nothing |
| Nightly | postgres-next on `core`, `identity` and native (`nightly.yml`), when the store packages or the next major's image changed |
| Weekly, dispatch | stress on `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials` and `runs`; the weekly run only when something it covers changed |

- **Parallel job partitions.** A pull request selects whole parallel job
  partitions; nothing is recorded per feature. A changed feature file
  under `test/acceptance/features` selects each parallel job partition
  that places one of its gherkin feature scenarios. Every parallel job
  partition is selected by a change to any other file of the features'
  test binary's directory, to a package the features' test binary links
  with its tests, to a package a shipped binary under `cmd/` links, which
  the harness builds and runs as subprocesses, or to a path the read map's
  entry for the features' test binary lists. A change the local
  testcontainers platform package links selects every parallel job
  partition of a capability profile on `local-testcontainers`. A package
  that neither the features' test binary nor a shipped binary links
  selects none. A selected parallel job partition runs whole, and one
  with nothing selected does not start. A capability profile that runs
  gherkin feature scenarios on a deployment, such as
  `local-machine/policy-workflows`, is selected by the same import-graph
  rule, by a changed feature file it runs, by a Terraform root, by its
  provisioned test infrastructure's package and, for target `deployed`,
  by the server image.
- **Placement.** A gherkin feature scenario runs in the first of
  `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`,
  `runs`, `integrations`, `identity` and `core` that lists one of its
  tags.
- **Native `TestAcc`.** Selected by Go's test cache, as unit packages
  are: `infraweave-lab run --hosting-environment local-machine
  --capability-profile go-acceptance-packages` runs every package as one
  capability profile that runs `go-packages`, with only the flags the cache accepts and a coverage
  profile, and Go skips each package whose test binary, files read and
  environment are unchanged. A cached package's result and coverage are
  replayed. A test that builds and runs `infraweave` stats every file the
  build reads, so a change to the application runs it again.
- **FIPS.** The plan selects the FIPS shards only when a change touches
  `go.mod` or `go.sum`, a package that imports a `crypto/...` or
  `golang.org/x/crypto/...` package directly, or the build flags.

The gherkin placement and the capability profiles are YAML files in
`test/lab/hosting-environments`. Both `infraweave-lab` and the harness read
them through the public package `test/lab/capabilityprofile`, whose
`TestUnitEveryGherkinTagIsPlaced` fails on a tag no placement group lists.

## Platform and prerequisites

`ubuntu-latest` with Docker. testcontainers starts what a scenario's tags
name, from the digests in `test/deps/images.go`: PostgreSQL, RustFS,
fake-gcs-server, Azurite, Vault, Gitea, k3s, moto and navikt's
mock-oauth2-server. In-process fakes serve the five VCS providers, the
cloud STS endpoints (`awsfake`, `entrafake`, `gcpfake`), OIDC and SAML.
Terraform, OpenTofu, Terragrunt and kubectl come from `test/deps/tools.go`.
None is optional in CI.

## Entry point

```sh
# one partition, as make accept PARALLEL_JOB_PARTITION=core
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core
# the same under certified FIPS
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core --fips
# exactly these feature files of the partition
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition identity \
  --features features/auth/sessions_unavailable.feature
# every TestAcc except TestAccFeatures, on the cache
infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages
infraweave-lab progress test/acceptance/out    # the bounded progress trace while go test buffers output
make accept                        # infraweave-lab run, for the parallel job partitions the plan selects, and go-acceptance-packages on the cache
make accept ALL=1                  # every partition, and go-acceptance-packages with the cache off and shuffled
```

`INFRAWEAVE_ACCEPT_TAGS`, or `--tags`, narrows a run with a Cucumber tag
expression. Each run prints the seed of its scenario order, and
`INFRAWEAVE_ACCEPT_SEED` set to it repeats that order. `make accept` and `make accept PARALLEL_JOB_PARTITION=<partition>` call
`infraweave-lab run`, which is the only entry point to the acceptance
suites. A `run` of a parallel job partition writes coverage and
`cucumber.json` to `cover/accept`; a `run` of `go-acceptance-packages`
writes its coverage profile to `cover/go-acceptance-packages`. Its log and
`result.json` go to `--directory`, by default
`test/acceptance/out/lab/<hosting-environment>/<capability-profile>`. `--features` takes feature files
relative to `test/acceptance`, joined into `INFRAWEAVE_ACCEPT_FEATURES`
with ";" on every operating system; a list that selects no scenario in the
partition fails, as a focus expression that selects none does, and so does
a listed feature none of whose scenarios ran when no tag expression
narrows the run. `infraweave-lab run` fails a features run whose `cucumber.json` shows no
scenario, or any step skipped or undefined.
`--stress` alone sets the default stress,
`refuse=0.2,latency=500ms,cpus=0.5`, and `--fips`
sets `GOFIPS140=certified` and `GODEBUG=fips140=only`, as `FIPS=1` does.

## System under test

`infraweave all`, `launcher` and `runner` as subprocesses of the harness,
built from the checkout, each scenario with its own database, object
store prefix and server. Steps drive the API through `pkg/sdk`.

### FIPS

Each FIPS shard runs the same selection with the binary built with
`GOFIPS140=certified` and every process run with `GODEBUG=fips140=only`.
The required aggregate, `fips-only`, is an `infraweave-lab` command.
FIPS coverage is not merged. The shards run only when the plan selects
FIPS (see [Selection](#selection)).

### postgres-next

`INFRAWEAVE_POSTGRES=next` runs `core`, `identity` and native on the next
PostgreSQL major. It runs nightly in `nightly.yml` when the store
packages or the next major's image changed since its last pass, never on
a pull request, and never blocks a merge; a failure opens an issue, or
comments on the open one.

## Evidence

Per partition: `cover/accept` with `cucumber.json`, the scenario count in
the job summary, and `out/progress.jsonl`. A failed scenario leaves its
logs, configuration and database dump in `test/acceptance/out/<scenario>/`,
uploaded as
`evidence-local-machine-product-feature-acceptance-<partition>`. Every
process a run starts writes coverage to `cover/accept`, which the job
uploads as the parallel job partition's one coverage entry.

The `coverage` job merges the partitions' and native coverage with
`main`'s coverage baseline for every parallel job partition the run
skipped, and
enforces 95% in total and 90% per package.

## Cleanup and readback

Each test binary removes its own containers; a runner's containers end
with the runner.

## Pass, skip and fail rules

- Pass: every selected scenario and native test passes.
- Locally, a `TestAcc` test without a reachable Docker daemon skips and
  names what it skipped.
- CI sets `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, so a scenario skipped for
  want of Docker fails the run.
- A focus expression that selects no scenario fails.
- `infraweave-lab run` fails a features run with no scenario, or with a
  skipped or undefined step, on every platform.
- A deferred capture is an explicit skip that names its implementation
  issue, counted apart from passes.
- postgres-next and stress failures open an issue and never block a
  merge.
- A failed feature that also fails on the pull request's base is a
  confirmed selection miss: `main` is red and is fixed first, the miss
  opens a `selector-miss` issue, and the selector's code is fixed so the
  change that broke it selects it; no path joins a map; see
  [README.md](README.md#selection).

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- #1033: `make accept` through `infraweave-lab run`, `TestAccFeatures`
  refusing a deployment manifest, native packages on the Go cache, the
  coverage baseline, FIPS selection, and the FIPS aggregate in
  `infraweave-lab`.
