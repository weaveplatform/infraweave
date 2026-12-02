# Unit tests

Status: target strategy, owned by UNIT-01 #1034, UNIT-03 #1036 UNIT-04 #1054, UNIT-06 #1056 and UNIT-07 #1057; today `make test` runs every `TestUnit` test in every package on ubuntu, macOS and Windows on every pull request, with no selection and no read helper.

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

Tests read repository files only through one helper. On the queue's run
the helper records each read under the test's package, and main publishes
those records as the read map. A forbidigo rule in `.golangci.yml`
rejects `os.ReadFile`, `os.Open` and `os.DirFS` on paths outside the
package in `_test.go` files. A package's own directory and its embeds
count without the helper. The helper's package and name are decided in
UNIT-04 #1054.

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
