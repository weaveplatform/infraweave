# Unit tests

Status: target strategy, owned by UNIT-01 #1034, UNIT-03 #1036 UNIT-04 #1054, UNIT-06 #1056 and UNIT-07 #1057; today a pull request's unit jobs run `make test PACKAGES=<the plan's unit packages>` on ubuntu, macOS and Windows, and are skipped when the plan selects none; the merge queue runs every package with `INFRAWEAVE_TEST_READS` set, publishes the read map and keeps `go test -json` for the miss report, which opens a `selector-miss` issue for a failed package outside every grouped pull request's plan; locally `make test` still runs every package until UNIT-07 #1057.

## What it proves

Each package's decision logic, parsing, encoding and error paths, without
anything outside the test process. Unit coverage on three operating
systems feeds the merged coverage gate.

**Kind.** `TestUnit`: the test needs nothing outside its process.

## Trigger and cadence

Every pull request, every merge queue run, and locally.

## Selection

| Where | What runs |
|---|---|
| Pull request | the packages `infraweave-lab plan` selects, on ubuntu, macOS and Windows |
| Merge queue | every package on all three |
| Nightly, weekly | nothing |
| Local | `make test` runs the plan for the working tree against `origin/main`; `ALL=1` runs every package |

A changed Go file selects its package and every package that imports it.
Build-tagged and OS-suffixed files count as their package. A non-Go file
selects the packages whose tests read it, as main's read map records. The
run-everything paths are in [README.md](README.md#selection).

## Platform and prerequisites

Go at the `go.mod` version on `ubuntu-latest`, `macos-latest` and
`windows-latest`. Nothing else: no Docker, no network.

## Entry point

```sh
make test            # the plan's packages
make test ALL=1      # every package
make test FIPS=1     # the same under certified FIPS 140-3
make test PACKAGES='./internal/x ./pkg/y'   # these packages, as a pull request's unit jobs run the plan's
```

`make test` runs `go test -race -shuffle=on -count=1 -run '^TestUnit'`
with coverage to `cover/unit`.

## System under test

The package's own code, through its exported and internal functions.
External APIs are chi fakes beside their clients: `githubfake`,
`gitlabfake`, `bitbucketcloudfake`, `bitbucketdcfake`, `azuredevopsfake`,
`awsfake`, `entrafake`, `gcpfake`, `identityfake` and `deliveryfake`. Time
is an injected clock, and waiting code runs under `testing/synctest`.

### Repository reads

Tests and test-support code read files only through `test/repofiles`:
`Read`, `Open`, `FS` and `Walk` stand in for `os.ReadFile`, `os.Open`,
`os.DirFS` and `filepath.WalkDir`, and `Root` returns the module root. A
relative path is relative to the module root. A test-support helper that
reads a file, such as `harness.LoadCaptures` or `iactest.Drifted`, takes
its caller's `testing.TB`, so the read is recorded under the package whose
test calls it. Acceptance steps read under the `TestAcc` that runs the
features, which `harness.Suite.T` holds.

A forbidigo rule in `.golangci.yml` rejects `os.ReadFile`, `os.Open` and
`os.DirFS`, whatever the path, as it cannot see it, in every `_test.go`
file, every package under `test/`, and every package whose name ends in
`test`. Production packages are outside it. A temporary file is read
through the helper too, which passes it through unrecorded. Code that runs
without a test, an `infraweave-lab` command or a `test/deps` path it
reaches, and the helper itself keep a direct read with an inline
`//nolint:forbidigo` that names why; the rule has no path exclusion.
`make lint-fixtures` proves it fires and where it does not.

When `INFRAWEAVE_TEST_READS` names an absolute directory, as on the
queue's full unit and native runs, each test binary appends a JSON line
of `{package, path, kind}` there for each repository read outside its
package, `kind` being `file` or `dir`. The package is the binary's
starting directory relative to the module root. A package's own
directory, testdata included, and its embeds count without a record; a
subdirectory that holds a package of its own does not. Reads outside the
module, such as of `t.TempDir()`, are not recorded. `Walk` and a
directory listed through `FS` record the directory. A listing of the
module root records `.` with kind `dir`, which stands for the names
directly at the root and not the tree below, so a `Walk` of the root
also records each top-level directory it enters. `repofiles.Merge` turns the lines into `reads.json`, and
main publishes it as the read map. Without the variable the helper only
reads.

The read map is `reads.json`, strict JSON that the plan refuses, and so
runs everything, when its `schema` differs or a key is unknown:

```json
{
  "schema": 1,
  "commit": "<the 40-hex commit the run tested>",
  "reads": {
    "internal/devtools/docscheck": {"files": ["README.md"], "dirs": [".", "docs"]}
  }
}
```

Each key is a package directory relative to the repository; `files` are
the files its tests read and `dirs` the directories they walked, so a file
added under one selects the package too. The directory `.` is the root's
listing: it selects the package when the change adds, deletes or renames
a path directly at the root, either side of a rename included. An edit of
an existing top-level file, or any change below a subdirectory, does not
match `.`; those match the package's other recorded paths. It travels with `features.json`
in the `selection-maps-<commit>` artifact, and both must name the same
commit.

## Evidence

The `go test` log and `cover/unit` per OS, uploaded as
`cover-unit-<os>`. The plan, with each package's reason, is in the job
summary, beside the job's queue and run times.

## Cleanup and readback

None: a unit test starts nothing outside its process.

## Pass, skip and fail rules

- Pass: every selected `TestUnit` test passes on all three operating
  systems.
- Fail: any test fails, or a top-level `Test` function is not
  `TestUnit…`, `TestAcc…` or `TestE2E…` (`TestUnitTestNames`).
- A unit test never skips for a missing dependency.
- A queue failure in a package the PR's plan did not select is a selector
  bug.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- UNIT-01 #1034: `infraweave-lab plan`, the import graph and the
  run-everything rules.
- UNIT-03 #1036: the merge queue and its full run.
- UNIT-04 #1054: the read helper, the forbidigo rule and the migration of
  existing readers.
- UNIT-06 #1056: pull requests run the plan on three operating systems.
- UNIT-07 #1057: `make test` runs the plan, with `ALL=1`.
- UNIT-08 #1076: the root's listing, `.`, in the read map and the plan.
- UNIT-09 #1077: test-support helpers read through the helper, and the
  read ban covers test-support packages.
