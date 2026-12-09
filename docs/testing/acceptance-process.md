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
| Pull request | the feature files `infraweave-lab plan` selects, grouped into their partitions' jobs, and every native package on Go's cache from `main`; the FIPS shards when the plan selects FIPS, with the same selection |
| Push to `main` | nothing |
| Nightly | postgres-next on `core`, `identity` and native (`nightly.yml`), when the store packages or the next major's image changed |
| Weekly, dispatch | stress on `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials` and `runs`; the weekly run only when something it covers changed |

- **Features.** Main's coverage map records which packages each feature
  covers. A changed package selects the features that cover it; a changed
  feature file or step package selects its features, and so does a change
  the features' test binary links outside the step packages or a path a
  confirmed selection miss joined to a feature's entry. A feature the map
  does not list is selected, unless its scenarios all run in labs: only a
  pull request partition's run records features. A suite on
  `local-docker-services` or `local-k3s-cluster` records its whole run as its own
  entry, and is selected when the entry covers a changed package or the
  map has none.

  The map is `features.json`, strict JSON beside `reads.json` in
  `selection-maps-<commit>`, with the same `schema` and `commit`:

  ```json
  {
    "schema": 1,
    "commit": "<the 40-hex commit the maps belong to>",
    "features": {
      "features/stacks/stack_create.feature": {
        "packages": ["github.com/weaveplatform/infraweave/internal/stacks/api"],
        "steps": ["github.com/weaveplatform/infraweave/test/acceptance/internal/steps/stacks"],
        "commit": "<the 40-hex commit whose run recorded the entry>",
        "paths": ["docs/runbooks"]
      }
    },
    "suites": {
      "kubernetes": {
        "packages": ["github.com/weaveplatform/infraweave/internal/workers/kubernetes"],
        "commit": "<the 40-hex commit whose run recorded the entry>"
      }
    }
  }
  ```

  Feature paths are relative to `test/acceptance`, as a suite file's
  `features` is; `packages` are the import paths the feature covered and
  `steps` the step-definition packages whose steps it used. `commit` is
  the feature's last pass: the commit whose run recorded the entry, the
  map's own for a feature that ran in the run that wrote it. `paths`,
  present only after a confirmed miss, are repository paths whose change
  selects the feature: those changed between its last pass and the base
  on which it failed again. A re-record keeps them. `suites`, present once
  a deployed suite has recorded, maps a suite file's name to the packages
  its whole run covered, its servers' and its test binary's, and the
  commit whose run recorded it.
- **Partitions.** A scenario's partition is the first of
  `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`,
  `runs`, `integrations`, `identity` and `core` that lists one of its
  tags. A partition with no selected feature does not start.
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
# also write the partition's feature map, features.json
infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition identity --record-features
infraweave-lab maps features -o features.json out/*/features.json   # join the partitions' maps into one
# every TestAcc except TestAccFeatures, on the cache
infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages
infraweave-lab progress test/acceptance/out    # the bounded progress trace while go test buffers output
make accept                        # infraweave-lab run, for the plan's features, and go-acceptance-packages on the cache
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

`--record-features` refuses a working tree that differs from the
checked-out commit, naming the changed paths, since the map is keyed by
that commit. On any infrastructure but `local-testcontainers` it writes the suite's entry
alone, covering every package that ran in any `GOCOVERDIR` below the run's
`coverage` directory, as the deployment's servers are not the harness's
subprocesses. On `local-testcontainers` it sets
`INFRAWEAVE_ACCEPT_FEATURE_COVERAGE=1`. The harness then gives every
process a scenario starts, servers, the operator, the CLI, secrets
tooling and launchers among them, the `GOCOVERDIR`
`cover/accept/by-feature/<feature path>`, and the processes several
features share, the template database's migration, the `GOCOVERDIR`
`cover/accept/by-feature-shared`. A godog formatter records the package
of each step definition a feature's steps match, a Scenario Outline's
and a Background's for their own file, in
`cover/accept/feature-steps.json`. After a passing census the run writes
the partition's `features.json` into its run directory: each feature's
packages are those with a statement that ran in its directory or the
shared one (read with `go tool covdata textfmt`, since `pkglist` lists
every package `-coverpkg` names), and its steps those the formatter
recorded. The test binary's own counters are credited to no feature,
since a change the features' test binary links outside the step packages
already selects every feature. The per-feature directories stay below
`cover/accept`, together holding what an unrecorded run writes there: the
coverage baseline keeps one entry per feature from them, and one per
partition from the test binary's counters and the shared directory.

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
`evidence-local-machine-product-feature-acceptance-<partition>`. Every pull request's run writes
one `GOCOVERDIR` per feature it runs. Each partition's `features.json` is
joined by `infraweave-lab maps features` into one map whose features
cover the union of what every partition that runs them recorded, and the
`maps` job keeps `main`'s entries for the features the run skipped; a
push to `main` publishes the result. The join refuses maps of two commits
and a feature that covers no package.

The `coverage` job merges the partitions' and native coverage with
`main`'s coverage baseline for every feature the run skipped, and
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
  confirmed selection miss: `main` is red and is fixed first, and the
  miss opens a `selector-miss` issue; see
  [README.md](README.md#selection).

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- #1033: `make accept` through `infraweave-lab run`, `TestAccFeatures`
  refusing a deployment manifest, native packages on the Go cache, the
  coverage baseline, FIPS selection, and the FIPS aggregate in
  `infraweave-lab`.
