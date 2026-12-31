# go-acceptance-packages

## What it proves

Every `TestAcc` go test function beside the code but `TestAccFeatures`:
the storage, queue and key contracts against real dependencies (the
`sqltest`, `objectstoretest`, `queuetest` and `kektest` contracts) and
the capture replays (`TestAccCaptures`).

**Kind.** `TestAcc`: the tests need only Docker on the runner, for
testcontainers, the binary built from the checkout and the emulators. It
is the one platform capability profile that runs Go packages (`runs:
go-packages`) rather than gherkin feature scenarios.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/go-acceptance-packages.yaml` | `local-testcontainers` | runs |

## Run trigger cadence

`pull-request` and `developer-machine`. The next-PostgreSQL run is
`nightly-if-changed` and `manual-dispatch`, as is the release index run.
The file declares both, with its `postgresNext` and `vendorsUpstream`
keys.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | every package on Go's cache from `main`, which skips the packages whose inputs are unchanged, when the test selection's `go-acceptance` is true: the Go tests run every package, or a package that read a changed file has `TestAcc` tests; the FIPS job when the test selection selects FIPS |
| `main-publish` | what `pull-request` runs, when the Publish workflow runs the gate on a pushed commit no passing pull-request run tested |
| `nightly-if-changed` | postgres=next (`nightly.yml`), when the store packages or the next major's image changed; [vendors=upstream](#vendors-upstream) (`vendors-upstream.yml`), when a release index or its reader changed |

Go's test cache selects the packages, as it does for
[`go-unit-tests`](go-unit-tests.md): `infraweave-lab run` runs every
package with only the flags the cache accepts and a coverage profile, and
Go skips each package whose test binary, files read and environment are
unchanged. A cached package's result and coverage are replayed. A test
that builds and runs `infraweave` stats every file the build reads, so a
change to the application runs it again. The test selection decides only whether
the job starts: it and the unit jobs run together, when the test selection selects
the Go tests, or not at all.

## Provisioned test infrastructure and prerequisites

`local-testcontainers` on `ubuntu-latest` with Docker (see
[provisioned test infrastructure](provisioned-test-infrastructure.md#local-testcontainers)).
Each package's tests start the containers they need from the digests in
`test/deps/images.go`. None is optional in CI.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile go-acceptance-packages
make accept-go-packages            # the same
make accept                        # the selected parallel job partitions of product-feature-acceptance, then this on the cache
make accept ALL=1                  # every parallel job partition, then this with the cache off and shuffled
```

In CI, the `quality-gate.yml` job `local-machine · go-acceptance-packages`
runs the first command with `--directory`, and
`local-machine · go-acceptance-packages · fips=true` adds `--fips`. In
`nightly.yml`, `local-machine · go-acceptance-packages · postgres=next` calls `make accept-go-packages`
with `INFRAWEAVE_POSTGRES=next`. The job is a leg of the matrix
`infraweave-lab matrix postgres-next` prints, because
`go-acceptance-packages.yaml` declares `postgresNext` with no
parallel job partition: the whole capability profile runs on the next
major. The key's `packages` and `paths` are the store packages and the
next major's image, whose change reruns every leg of the run.

A `run` of `go-acceptance-packages` writes its coverage profile to
`cover/go-acceptance-packages`, and its log and `result.json` to
`--directory`.

## System under test

The packages' own code against real dependencies in containers: the
PostgreSQL stores, the object store drivers on the emulators, the queue
and the key providers, and the recorded captures replayed against the
code that reads them.

### vendors-upstream

The `vendors=upstream` run holds the release index readers to the
vendors' real indexes, which pull requests read as recorded fixtures. The
`vendorsUpstream` key names its one test and package, which
`infraweave-lab matrix vendors-upstream` prints and
`vendors-upstream.yml` runs. It never blocks a merge; a failure opens an
issue, or comments on the open one.

## Evidence

`cover/go-acceptance-packages`, with the capture reports, uploaded as
`cover-local-machine-go-acceptance-packages`; the tests' recorded reads,
uploaded as `reads-local-machine-go-acceptance-packages`; and after a
failure `test/acceptance/out` and the run's directory, uploaded as
`evidence-local-machine-go-acceptance-packages`. The `coverage` job
merges the coverage with `main`'s coverage baseline, keyed
`go-acceptance-packages`.

## Cleanup and readback

Each test binary removes its own containers; a runner's containers end
with the runner.

## Pass, skip and fail rules

- Pass: every `TestAcc` go test function the cache does not replay
  passes.
- Locally, a `TestAcc` test without a reachable Docker daemon skips and
  names what it skipped.
- CI sets `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, so a test skipped for
  want of Docker fails the run.
- A postgres=next failure opens an issue and never blocks a merge.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- SELECTION-03a ([#1227](https://github.com/weaveplatform/infraweave/issues/1227)):
  the read map keeps every test binary's recorded reads.
- SELECTION-11 ([#1249](https://github.com/weaveplatform/infraweave/issues/1249)):
  the Go cache's transfer time.
