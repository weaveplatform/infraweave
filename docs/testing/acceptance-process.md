# Acceptance against the process target

Status: target strategy, owned by LAB-01 #1020, LAB-04 #1023, LAB-14 #1033 UNIT-05 #1055 and UNIT-06 #1056; today a pull request's `accept` and FIPS jobs run `infraweave-lab run <partition> --features <selected>` for each partition the plan selects a feature in and `infraweave-lab run native --plan plan.json`, and the merge queue runs every partition with `--record-features`, native and every FIPS shard in full; partitions are defined in `test/lab/suites` and read through `test/lab/suite`; postgres-next still runs on every pull request, outside the gate's needs, until it moves to nightly in #1056's second part.

## What it proves

The served API and its behaviour against real dependencies: the godog
features in `test/acceptance/features/<area>/` against `infraweave` built
from the checkout with `-cover`, and the native `TestAcc` suites beside
the code (the `sqltest`, `objectstoretest`, `queuetest` and `kektest`
contracts, and `TestAccCaptures`).

**Kind.** `TestAcc`: the tests need only Docker on the runner, for
testcontainers, the binary built from the checkout and the emulators.
`TestAccFeatures` runs the features against the process target; every
other `TestAcc` function is a native package test.

## Trigger and cadence

Every pull request, every merge queue run, and locally. The newest-tools
run and postgres-next run nightly. Stress runs on Saturdays and on demand.

## Selection

| Where | What runs |
|---|---|
| Pull request | the feature files `infraweave-lab plan` selects, grouped into their partitions' jobs, and the native packages in the plan's `acc` section; FIPS shards follow the same selection |
| Merge queue | every partition, native and every FIPS shard |
| Nightly | every partition and native on the newest tool releases (`nightly.yml`); postgres-next on `core`, `identity` and native |
| Weekly | stress on `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials` and `runs` |

- **Features.** Main's coverage map records which packages each feature
  covers. A changed package selects the features that cover it; a changed
  feature file or step package selects its features, and so does a change
  the features' test binary links outside the step packages. A feature
  the map does not list is selected.

  The map is `features.json`, strict JSON beside `reads.json` in
  `selection-maps-<commit>`, with the same `schema` and `commit`:

  ```json
  {
    "schema": 1,
    "commit": "<the 40-hex commit the run tested>",
    "features": {
      "features/stacks/stack_create.feature": {
        "packages": ["github.com/weaveplatform/infraweave/internal/stacks/api"],
        "steps": ["github.com/weaveplatform/infraweave/test/acceptance/internal/steps/stacks"]
      }
    }
  }
  ```

  Feature paths are relative to `test/acceptance`, as a suite file's
  `features` is; `packages` are the import paths the feature covered and
  `steps` the step-definition packages whose steps it used.
- **Partitions.** A scenario's partition is the first of
  `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`,
  `runs`, `integrations`, `identity` and `core` that lists one of its
  tags. A partition with no selected feature does not start.
- **Native `TestAcc`.** Selected through the import graph, as unit
  packages are, into the plan's `acc` section. `infraweave-lab run native`
  runs them as one suite of kind `packages`.

Partitions and suites are YAML files in `test/lab/suites`. Both
`infraweave-lab` and the harness read them through the public package
`test/lab/suite`. `TestUnitFeaturePartitions` moves with them, and a tag
no partition lists still fails.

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
infraweave-lab run core            # one partition, as make accept PARTITION=core
infraweave-lab run core --fips     # the same under certified FIPS
infraweave-lab run identity --features features/auth/sessions_unavailable.feature   # exactly these feature files of the partition
infraweave-lab run identity --record-features   # also write the partition's feature map, features.json
infraweave-lab maps features -o features.json out/*/features.json   # join the partitions' maps into one
infraweave-lab run native [--plan plan.json]   # a suite of kind packages: every TestAcc except TestAccFeatures
infraweave-lab progress test/acceptance/out    # the bounded progress trace while go test buffers output
make accept                        # the plan's features and native packages
make accept ALL=1                  # every partition and native
```

`INFRAWEAVE_ACCEPT_TAGS`, or `--tags`, narrows a run with a Cucumber tag
expression. `infraweave-lab run <partition>` runs the `go test` command
`make accept PARTITION=<partition>` runs, with the same variables, and
writes coverage and `cucumber.json` to `cover/accept`; `run native` runs
`make accept-native`'s, with coverage in `cover/native`. Its log and
`result.json` go to `--directory`, by default
`test/acceptance/out/lab/<suite>`. `--features` takes feature files
relative to `test/acceptance`, joined into `INFRAWEAVE_ACCEPT_FEATURES`
with ";" on every operating system; a list that selects no scenario in the
partition fails, as a focus expression that selects none does, and so does
a listed feature none of whose scenarios ran when no tag expression
narrows the run. Unlike
`make accept`, `infraweave-lab run` fails a features run whose
`cucumber.json` shows no scenario, or any step skipped or undefined.
`--stress` alone sets `make accept-stress`'s default stress, and `--fips`
sets `GOFIPS140=certified` and `GODEBUG=fips140=only`, as `FIPS=1` does.

`--record-features`, on platform `containers` alone, refuses a working
tree that differs from the checked-out commit, naming the changed paths,
since the map is keyed by that commit. It sets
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
already selects every feature. The per-feature directories are then
merged into `cover/accept` with `go tool covdata merge` and removed, so
the merged profile is an unrecorded run's.

## System under test

`infraweave all`, `launcher` and `runner` as subprocesses of the harness,
built from the checkout, each scenario with its own database, object
store prefix and server. Steps drive the API through `pkg/sdk`.

### FIPS

Each FIPS shard runs the same selection with the binary built with
`GOFIPS140=certified` and every process run with `GODEBUG=fips140=only`.
The required aggregate, which `.github/fips_gate.py` checks today, is an
`infraweave-lab` command. FIPS coverage is not merged.

### Newest tools

`nightly.yml` runs every partition and native on `main` each night, with
the Terraform and OpenTofu scenarios against the newest tool releases
rather than the pins in `test/deps/tools.go`. A pull request never runs
an unpinned release, so this job stays nightly. It never blocks a merge;
a failure opens an issue, or comments on the open one.

### postgres-next

`INFRAWEAVE_POSTGRES=next` runs `core`, `identity` and native on the next
PostgreSQL major. It runs nightly, never on a pull request, and never
blocks a merge.

## Evidence

Per partition: `cover/accept` with `cucumber.json`, the scenario count in
the job summary, and `out/progress.jsonl`. A failed scenario leaves its
logs, configuration and database dump in `test/acceptance/out/<scenario>/`,
uploaded as `accept-evidence-<partition>`. The queue's run writes one
`GOCOVERDIR` per feature, from which main publishes the coverage map: each
partition's `features.json`, joined by `infraweave-lab maps features` into
one map whose features cover the union of what every partition that runs
them recorded. The join refuses maps of two commits and a feature that
covers no package.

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
- Newest-tools, postgres-next and stress failures open an issue and never
  block a merge.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- LAB-01 #1020: suite files and `test/lab/suite`.
- LAB-04 #1023: `infraweave-lab run <partition>`, `run native` as a suite
  of kind `packages`, and `TestUnitTestNames` accepting `TestE2E`.
- LAB-14 #1033: the FIPS aggregate moves into `infraweave-lab`.
- UNIT-05 #1055: the feature coverage map and feature-level selection.
- UNIT-06 #1056: pull requests run the plan; postgres-next moves to nightly.
