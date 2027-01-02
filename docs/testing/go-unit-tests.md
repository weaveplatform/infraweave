# go-unit-tests

## What it proves

Each package's decision logic, parsing, encoding and error paths, without
anything outside the test process. Unit coverage on three operating
systems feeds the merged coverage gate.

**Kind.** `TestUnit`: the test needs nothing outside its process.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| none: the runner's own operating system | none: `make test` runs every package | none | runs |

## Run trigger cadence

`pull-request` and `developer-machine`, and `main-publish` as
`pull-request` does, in the gate the Publish workflow runs on a pushed
commit no passing pull-request run tested. Nothing reruns them on a
schedule.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | every package on ubuntu, macOS and Windows, each on its own system's Go cache from `main`, which skips the packages whose inputs are unchanged, when Go code changed; the packages whose recorded reads match a changed file, on ubuntu alone, when nothing else did; nothing for a change no test reads |
| `main-publish` | what `pull-request` runs, when the Publish workflow runs the gate on a pushed commit no passing pull-request run tested |
| `nightly-if-changed`, `weekly-if-changed` | nothing |
| `developer-machine` | `make test` runs every package on the local Go cache; `ALL=1` runs every package with the cache off and the tests shuffled |

Go's test cache is the selector for unit packages. `go test` skips a
package whose test binary, the files its tests opened and the environment
variables they read are unchanged since a cached run, and replays its
result and its coverage profile. A change to a Go file reruns every
package whose test binary links it; a change to a file a test read reruns
that package. Build-tagged and OS-suffixed files count as their package.
The three systems run the same packages, `./...`, each on its own cache,
when the test selection's Go tests mode is `all`. In mode `packages` no Go code
changed, so every other package would replay: only the listed packages
run, on ubuntu, and the job vets nothing, packs no cache and uploads no
coverage. The repository-wide `TestUnitRepository…` tests of
`internal/devtools/docscheck` run in the docs check alone.
A package that reruns can write an output the cache already holds,
such as the same list of variables read or the same coverage profile, and
Go leaves that output's time unchanged; `gocache pack` carries it with the
new entry that names it, so the next pull request replays the package
([`infraweave-lab gocache pack`](infraweave-lab.md#infraweave-lab-gocache-pack)).

The cache keys an opened file by its size and modification time, not its
content. CI therefore sets each checked-out file's modification time to
a time derived from its content before `make test` runs, with
`infraweave-lab mtimes`; with the checkout's own times, every test that
opens a file would run again, and with a commit's time, every test that
opens a file a merge changed would run again on the pull requests after
it, since a squash merge commits the same content at another time. It sets every directory, `.git` included,
to one fixed time, so a test that lists a directory, as the test-name and
documentation checks list the root, runs again only when the entries it
lists change. Git moves `.git`'s time whenever it takes its index lock,
and a run's outputs move `cover`'s and `bin`'s, so `make test` restamps
the root and every directory in it and runs its tests' git commands with
`GIT_OPTIONAL_LOCKS=0`. Those checks skip `cover`, `bin`, `node_modules`
and `vendor`, which hold outputs and installed dependencies.

`make test` uses only flags the cache accepts: `-race`, `-run`,
`-coverprofile` and `-timeout`. `-count=1` or `-shuffle` turn the cache
off for the whole run, so only the local full runs, `ALL=1` and
`make gate`, add them, and a full run still shows a test that depends on
order. CI never shuffles, so the cache stays on.

The cache also keys a test on the value of every environment variable it
reads, and `t.Setenv` reads a variable before it sets it. `make test`
therefore runs the tests without the variables GitHub Actions sets for a
run, `GITHUB_*`, `RUNNER_*` and `ACTIONS_*`: with them, a test that reads
`GITHUB_REF` or `GITHUB_HEAD_REF` would run again on every pull request,
whose ref and branch differ from those of the run that filled the cache.
A unit test sees the environment it sees on a developer's machine.
`repofiles` finds the module root from the test binary's package path
rather than by looking for `go.mod`, so a test that reads through it is
not keyed on `go.mod`, and a dependency change reruns only the packages
whose test binary links the changed module and the tests that read
`go.mod` itself.

## Provisioned test infrastructure and prerequisites

Go at the `go.mod` version on `ubuntu-latest`, `macos-latest` and
`windows-latest`. Nothing else: no Docker, no network.

## Entry point

```sh
make test            # every package, on the Go cache
make test ALL=1      # every package, cache off, -count=1 -shuffle=on
make test FIPS=1     # the same under certified FIPS 140-3, on its own cache
make test PACKAGES='./internal/x ./pkg/y'   # these packages only
```

No `infraweave-lab run` command runs it: `go-unit-tests` is no capability
profile file. In CI, `go-unit-tests · os=<system>` (on `ubuntu-latest`,
`macos-latest` and `windows-latest`) calls `make test` with the test selection's
`go-tests-packages`: every package on the three systems when Go code
changed, and the packages that read a changed file on `ubuntu-latest`
alone when nothing else did. `go-unit-tests · fips=true` calls
`make test FIPS=1`.

`make test` runs [`infraweave-lab unit`](infraweave-lab.md#infraweave-lab-unit),
which runs `go test -race -run '^TestUnit' -skip '^TestUnitRepository'` once
per package, a CPU count
at a time, each with the module-wide `-coverpkg`, and merges their
profiles into `cover/unit/coverage.out`. One invocation per package keeps
each package's cache entry keyed on its own test binary; one invocation
over every package would key each on every package's coverage metadata,
and a change to one package would rerun them all. A cached package's
profile is the one Go replays.

## System under test

The package's own code, through its exported and internal functions.
External APIs are chi fakes beside their clients: `githubfake`,
`gitlabfake`, `bitbucketcloudfake`, `bitbucketdcfake`, `azuredevopsfake`,
`awsfake`, `entrafake`, `gcpfake`, `identityfake` and `deliveryfake`. Time
is an injected clock, and waiting code runs under `testing/synctest`.

### Repository reads

Tests and test-support code read files only through `internal/platform/testkit/repofiles`:
`Read`, `Open`, `FS` and `Walk` stand in for `os.ReadFile`, `os.Open`,
`os.DirFS` and `filepath.WalkDir`, and `Root` returns the module root. A
relative path is relative to the module root. A test-support helper that
reads a file, such as `harness.LoadCaptures` or `iactest.Drifted`, takes
its caller's `testing.TB`, so the read is recorded under the package whose
test calls it. Acceptance steps read under the `TestAcc` that runs the
features, whose `testing.T` the harness holds.

A forbidigo rule in `.golangci.yml` rejects `os.ReadFile`, `os.Open` and
`os.DirFS`, whatever the path, as it cannot see it, in every `_test.go`
file, every package under `test/`, and every package whose name ends in
`test`. Production packages are outside it. A temporary file is read
through the helper too, which passes it through unrecorded. Code that runs
without a test, an `infraweave-lab` command or a `test/deps` path it
reaches, and the helper itself keep a direct read with an inline
`//nolint:forbidigo` that names why; the rule has no path exclusion.
`make lint-fixtures` proves it fires and where it does not.

When `INFRAWEAVE_TEST_READS` names an absolute directory, as on every
pull request's unit and native runs and every run of the features' test
binary, which `infraweave-lab run` points at its run directory's `reads`, each test binary appends a JSON line
of `{package, path, kind}` there for each repository read outside its
package, `kind` being `file` or `dir`. The package is the binary's
starting directory relative to the module root. A package's own
directory, testdata included, and its embeds count without a record; a
subdirectory that holds a package of its own does not. Reads outside the
module, such as of `t.TempDir()`, are not recorded. `Walk` and a
directory listed through `FS` record the directory. A listing of the
module root records `.` with kind `dir`, which stands for the names
directly at the root and not the tree below, so a `Walk` of the root
also records each top-level directory it enters. `repofiles.Merge` turns one recording job's lines into what
it read, `infraweave-lab maps reads` joins the jobs into `reads.json`,
and main publishes it as the read map. Without the variable the helper
only reads.

The read map is `reads.json`, strict JSON that the test selection refuses, and so
runs everything, when its `schema` differs or a key is unknown:

```json
{
  "schema": 4,
  "commit": "<the 40-hex commit the run tested>",
  "reads": {
    "internal/devtools/docscheck": {
      "files": ["README.md"], "dirs": [".", "docs"],
      "sources": {
        "unit-linux": {"files": ["README.md"], "dirs": ["."]},
        "unit-windows": {"files": [], "dirs": ["docs"]}
      }
    }
  }
}
```

Each key is a package directory relative to the repository; `files` are
the files its tests read and `dirs` the directories they walked, so a file
added under one selects the package too. The directory `.` is the root's
listing: it selects the package when the change adds, deletes or renames
a path directly at the root, either side of a rename included. An edit of
an existing top-level file, or any change below a subdirectory, does not
match `.`; those match the package's other recorded paths. It is the
one file of the `selection-maps-<commit>` artifact, and names that
commit.

`sources` keeps apart what each recording job read for the package:
`unit-linux`, `unit-darwin` and `unit-windows`, `go-acceptance-packages`,
each parallel job partition by its ID
(`local-machine/product-feature-acceptance/<parallel job partition>`), and
each other capability profile job that runs the features' test binary by
its capability profile's ID. `files` and `dirs` are their union, a
directory under another walked one left out, and the test selection reads the
union alone; a map whose union differs from its sources is refused. Each
job uploads its recording as `reads-<name>`, the name of its `cover-`
artifact with `reads-` for `cover-`, and the `maps` job downloads each
into a directory of its own. For each package and source, a recording
replaces `main`'s entry for that source: a test binary that runs, runs all
its tests, and a selected parallel job partition runs whole. A source
that recorded nothing for the package, because Go's cache replayed its
tests or its job did not run, keeps `main`'s entry; a package the tree no
longer tests drops out.

Go's cache already reruns a package when a file its tests read changes,
so the test selection reads the read map only for the acceptance test binary: a
file it read selects every parallel job partition.

## Evidence

The `go test -json` log and `cover/unit` per system, uploaded as
`cover-unit-<os>`. The job summary counts the packages that ran and the
packages the cache skipped, beside the job's queue and run times.

## Cleanup and readback

None: a unit test starts nothing outside its process.

## Pass, skip and fail rules

- Pass: every selected `TestUnit` test passes on all three operating
  systems.
- Fail: any test fails, or a top-level `Test` function is not
  `TestUnit…`, `TestAcc…` or `TestE2E…` (`TestUnitRepositoryTestNames`,
  in the docs check).
- A unit test never skips for a missing dependency.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- SELECTION-02 ([#1193](https://github.com/weaveplatform/infraweave/issues/1193)):
  the test selection diffs a pull request from its merge base only.
- SELECTION-03a ([#1227](https://github.com/weaveplatform/infraweave/issues/1227)):
  the read map keeps every test binary's recorded reads.
- SELECTION-04 ([#1238](https://github.com/weaveplatform/infraweave/issues/1238)):
  a documentation-only or release-only change runs only the docs check.
- SELECTION-11 ([#1249](https://github.com/weaveplatform/infraweave/issues/1249)):
  the Go cache's transfer time.
