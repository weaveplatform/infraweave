# Unit tests

Status: target strategy, owned by UNIT-01 #1034, UNIT-03 #1036 UNIT-04 #1054, UNIT-06 #1056 and UNIT-07 #1057; today `make test` runs every `TestUnit` test in every package on ubuntu, macOS and Windows on every pull request, with no selection; tests read files through `test/repofiles`, which records nothing until the queue sets `INFRAWEAVE_TEST_READS`.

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

Tests read files only through `test/repofiles`: `Read`, `Open`, `FS` and
`Walk` stand in for `os.ReadFile`, `os.Open`, `os.DirFS` and
`filepath.WalkDir`, and `Root` returns the module root. A relative path is
relative to the module root. A forbidigo rule in `.golangci.yml` rejects
`os.ReadFile`, `os.Open` and `os.DirFS` in every `_test.go` file, as it
cannot see the path; `make lint-fixtures` proves it fires. Code under
`test/` that is not a `_test.go` file, the harness among it, is exempt.

When `INFRAWEAVE_TEST_READS` names an absolute directory, as on the
queue's full unit and native runs, each test binary appends a JSON line
of `{package, path, kind}` there for each repository read outside its
package, `kind` being `file` or `dir`. The package is the binary's
starting directory relative to the module root. A package's own
directory, testdata included, and its embeds count without a record; a
subdirectory that holds a package of its own does not. Reads outside the
module, such as of `t.TempDir()`, are not recorded. `Walk` and a
directory listed through `FS` record the directory; the module root is
never recorded. `repofiles.Merge` turns the lines into `reads.json`, and
main publishes it as the read map. Without the variable the helper only
reads.

The read map is `reads.json`, strict JSON that the plan refuses, and so
runs everything, when its `schema` differs or a key is unknown:

```json
{
  "schema": 1,
  "commit": "<the 40-hex commit the run tested>",
  "reads": {
    "internal/devtools/docscheck": {"files": ["README.md"], "dirs": ["docs"]}
  }
}
```

Each key is a package directory relative to the repository; `files` are
the files its tests read and `dirs` the directories they walked, so a file
added under one selects the package too. It travels with `features.json`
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
