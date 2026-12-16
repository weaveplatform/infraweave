# Go cache transfer

How long each job spends moving Go's build and test cache, and what the
unit jobs spend the rest on, measured on ten runs of `quality-gate.yml` in
mode `all`: the plan's Go tests mode was `all`, so each system's unit job
packed its cache. All ten are pull-request runs of 2026-12-15, the newest
ten whose three unit jobs all packed. The run summary's `Cache transfer`
table (`internal/devtools/jobtimings`) lists the same columns for every
run from now on.

Fill the per-run rows from a run's jobs with:

```sh
gh api --paginate "repos/{owner}/{repo}/actions/runs/<id>/attempts/1/jobs?per_page=100" \
  --jq '.jobs[]' | jq -s . > jobs.json && go run ./tools/jobtimings jobs.json
```

## The unit jobs, per run

Seconds. `Transfer` is restore + module download + pack, as a share of the
job's total. `Age` and `Vet` are the steps between the download and the
tests; `Tests` is `make test` (`infraweave-lab unit`) on the restored cache.

| Run | System | Restore | Download | Age | Vet | Tests | Pack | Total | Transfer |
|---|---|---|---|---|---|---|---|---|---|
| [49494816148](https://github.com/weaveplatform/infraweave/actions/runs/49494816148) | macos | 104 | 51 | 86 | 130 | 1479 | 157 | 2088 | 15% |
| [49501059143](https://github.com/weaveplatform/infraweave/actions/runs/49501059143) | macos | 76 | 21 | 44 | 69 | 829 | 78 | 1161 | 15% |
| [49506891577](https://github.com/weaveplatform/infraweave/actions/runs/49506891577) | macos | 66 | 16 | 31 | 43 | 501 | 85 | 776 | 22% |
| [49512768231](https://github.com/weaveplatform/infraweave/actions/runs/49512768231) | macos | 65 | 24 | 49 | 80 | 1296 | 105 | 1675 | 12% |
| [49525690960](https://github.com/weaveplatform/infraweave/actions/runs/49525690960) | macos | 74 | 29 | 63 | 84 | 1257 | 121 | 1686 | 13% |
| [49528296040](https://github.com/weaveplatform/infraweave/actions/runs/49528296040) | macos | 100 | 29 | 62 | 99 | 1360 | 159 | 1877 | 15% |
| [49532030659](https://github.com/weaveplatform/infraweave/actions/runs/49532030659) | macos | 123 | 35 | 86 | 130 | 1561 | 157 | 2181 | 14% |
| [49540536048](https://github.com/weaveplatform/infraweave/actions/runs/49540536048) | macos | 77 | 36 | 84 | 100 | 1225 | 126 | 1703 | 14% |
| [49553843985](https://github.com/weaveplatform/infraweave/actions/runs/49553843985) | macos | 116 | 33 | 83 | 121 | 1438 | 139 | 1997 | 14% |
| [49558075744](https://github.com/weaveplatform/infraweave/actions/runs/49558075744) | macos | 95 | 23 | 25 | 13 | 755 | 72 | 1037 | 18% |
| [49494816148](https://github.com/weaveplatform/infraweave/actions/runs/49494816148) | ubuntu | 48 | 10 | 56 | 103 | 957 | 43 | 1245 | 8% |
| [49501059143](https://github.com/weaveplatform/infraweave/actions/runs/49501059143) | ubuntu | 89 | 6 | 36 | 65 | 591 | 59 | 876 | 18% |
| [49506891577](https://github.com/weaveplatform/infraweave/actions/runs/49506891577) | ubuntu | 95 | 14 | 53 | 94 | 872 | 78 | 1237 | 15% |
| [49512768231](https://github.com/weaveplatform/infraweave/actions/runs/49512768231) | ubuntu | 99 | 10 | 52 | 94 | 875 | 52 | 1214 | 13% |
| [49525690960](https://github.com/weaveplatform/infraweave/actions/runs/49525690960) | ubuntu | 87 | 8 | 38 | 68 | 641 | 48 | 923 | 15% |
| [49528296040](https://github.com/weaveplatform/infraweave/actions/runs/49528296040) | ubuntu | 95 | 11 | 44 | 79 | 759 | 38 | 1059 | 14% |
| [49532030659](https://github.com/weaveplatform/infraweave/actions/runs/49532030659) | ubuntu | 90 | 6 | 36 | 64 | 619 | 53 | 903 | 17% |
| [49540536048](https://github.com/weaveplatform/infraweave/actions/runs/49540536048) | ubuntu | 81 | 14 | 45 | 83 | 764 | 61 | 1075 | 15% |
| [49553843985](https://github.com/weaveplatform/infraweave/actions/runs/49553843985) | ubuntu | 87 | 10 | 38 | 70 | 638 | 43 | 911 | 15% |
| [49558075744](https://github.com/weaveplatform/infraweave/actions/runs/49558075744) | ubuntu | 101 | 13 | 7 | 5 | 488 | 40 | 679 | 23% |
| [49494816148](https://github.com/weaveplatform/infraweave/actions/runs/49494816148) | windows | 127 | 98 | 83 | 167 | 1503 | 105 | 2146 | 15% |
| [49501059143](https://github.com/weaveplatform/infraweave/actions/runs/49501059143) | windows | 102 | 58 | 69 | 100 | 1017 | 71 | 1462 | 16% |
| [49506891577](https://github.com/weaveplatform/infraweave/actions/runs/49506891577) | windows | 104 | 107 | 65 | 99 | 1039 | 143 | 1605 | 22% |
| [49512768231](https://github.com/weaveplatform/infraweave/actions/runs/49512768231) | windows | 133 | 83 | 96 | 187 | 1581 | 96 | 2238 | 14% |
| [49525690960](https://github.com/weaveplatform/infraweave/actions/runs/49525690960) | windows | 126 | 106 | 99 | 178 | 1522 | 73 | 2164 | 14% |
| [49528296040](https://github.com/weaveplatform/infraweave/actions/runs/49528296040) | windows | 130 | 79 | 91 | 158 | 1255 | 133 | 1909 | 18% |
| [49532030659](https://github.com/weaveplatform/infraweave/actions/runs/49532030659) | windows | 101 | 66 | 73 | 120 | 1228 | 91 | 1737 | 15% |
| [49540536048](https://github.com/weaveplatform/infraweave/actions/runs/49540536048) | windows | 130 | 107 | 80 | 118 | 1204 | 76 | 1766 | 18% |
| [49553843985](https://github.com/weaveplatform/infraweave/actions/runs/49553843985) | windows | 112 | 80 | 113 | 136 | 1411 | 81 | 1993 | 14% |
| [49558075744](https://github.com/weaveplatform/infraweave/actions/runs/49558075744) | windows | 109 | 65 | 21 | 43 | 896 | 112 | 1295 | 22% |

### Median per system

| System | Restore | Download | Age | Vet | Tests | Pack | Total | Transfer |
|---|---|---|---|---|---|---|---|---|
| ubuntu | 90 | 10 | 41 | 75 | 700 | 50 | 991 | 15% |
| macos | 86 | 29 | 63 | 92 | 1277 | 124 | 1695 | 15% |
| windows | 119 | 82 | 82 | 128 | 1242 | 94 | 1838 | 16% |

The medians are of each column alone, so a row's columns need not add up
to its total; the rest of a job is checkout, setup and the stamp step.

### Size of each published cache

From `gh cache list --json key,sizeInBytes` on 2026-12-15, for the main
commit `ded6ca63`'s entries (Linux, macOS, Windows) and the newest FIPS
entry:

| Cache | Bytes |
|---|---|
| `go-cache-v1-go-Linux-X64` | 2469336861 |
| `go-cache-v1-go-macOS-ARM64` | 1696165259 |
| `go-cache-v1-go-Windows-X64` | 1680121525 |
| `go-cache-v1-fips-Linux-X64` | 2531588811 |
| `go-modules-v1-Linux` | 393371244 |
| `go-modules-v1-macOS` | 393155243 |
| `go-modules-v1-Windows` | 393247924 |

Repository caches share a 10 GB limit and evict the least recently used
entry first. At 14:32 UTC the Linux `go` cache had no entry at all (the
restore logged `Cache not found for input keys`), so `plan` compiled
`infraweave-lab` from nothing in 140 s.

## Jobs that only build a tool

Median seconds over the same ten runs, for the runs in which the job ran;
every one restores the whole Go cache for its system.

| Job | Runs | Restore | Download | Total |
|---|---|---|---|---|
| `plan` | 10 | 72 | 11 | 165 |
| `Workflow lint` | 8 | 61 | 10 | 102 |
| `Spacelift reference up to date` | 9 | 80 | 12 | 115 |
| `Generated code up to date` | 9 | 60 | 10 | 122 |
| `fips-only` | 10 | 76 | 11 | 159 |
| `Coverage gate (≥95% total, ≥90% per package)` | 10 | 58 | 10 | 166 |
| `selection maps` | 10 | 82 | 10 | 168 |
| `Docs check` (`build: 'false'`, one run) | 1 | 6 | 11 | 75 |

The tool jobs spend 35 to 70 percent of their time restoring a
cache of 1.7 to 2.5 GB to build a few tools. `Docs check` ran in one of the ten runs, restoring the module downloads
alone.

## Findings

### What share of the Windows job is transfer

Restore, module download and pack are a median of 294 s of the Windows
job's 1838 s, 16%; per run the share runs from 14% to 22%. Linux and
macOS are 15%. The tests, 1242 s at the median, are 68% of the Windows job.
The shape differs from a run whose tests replay: in the run that motivated
this measurement (Windows 696 s: restore 104 s, module download 71 s, pack
103 s, tests 319 s) transfer was 40%.

### What the tests are spent on

The per-package lines of the unit step in the logs of the newest run in the
table that changed no Go code (run 49553843985, a release-only change)
show that Go's test cache replayed 85 of 327 packages on Linux, 84 on
macOS and 85 on Windows; the other 242 ran. The ten longest to run on
Windows, in seconds of their own wall time, packages running side by
side: `internal/devtools/lab/plan` 394, `internal/devtools/docscheck` 394,
`internal/devtools/lab/deployedserver` 217,
`internal/devtools/lab/managedcloudplatform` 145, `api` 134,
`internal/vcs/internal/adapters/github` 119,
`internal/devtools/pythonallowlist` 113,
`internal/devtools/lab/changed` 55, `test/acceptance` 55 and
`internal/devtools/lab/baseline` 37. Linux and macOS run the same
packages longest (`docscheck` 271 s and 426 s). Why each of them ran is
in [Why packages rerun](#why-packages-rerun): most because the run
restored a cache seventeen commits older than its base.

### The managed-cloud-platform package under `-race`

`internal/devtools/lab/managedcloudplatform` ran 544, 560, 604 and 609 s on
`macos-latest` with `-race` and the default 10-minute `-timeout`, the last
one timing out. On an Apple-silicon laptop,
`go test -race -json -count=1` took 274 s before the change and 56 s after.
Hashing the generated passwords (PBKDF2 and bcrypt, in `hash`) was 62 s of
a 226 s CPU profile before, 28% of it, and 4 s of 36 s after.

| Test | Before (s) | After (s) |
|---|---|---|
| `TestUnitControlsFailNamingTheFirstFailedControl` | 29.9 | 5.8 |
| `TestUnitSecretsFileIsPrivateAndWrittenOnce` | 11.1 | 11.3 |
| `TestUnitASecretNotVerifiedGoneKeepsTheCluster` | 9.7 | 0.5 |
| `TestUnitACloudRunAppliesVerifiesAndLeavesNothing` | 7.8 | 4.8 |
| `TestUnitDownTakesItsBoundsFromTheJournalOrTheEnvironment` | 6.6 | 0.5 |
| `TestUnitGeneratedSecretsHashesVerifyAgainstTheirPasswords` | n/a | 9.2 |

The tests that assert nothing about the hashes reuse one generation per test
binary; the two that drive the real `generateSecrets` are the slowest left,
at 11 s and 9 s. No test dominates, so no bound test guards it: the package's
`ok` line on the gate's macOS job is the figure to watch, and the acceptance
criterion is under 300 s there.

### Which candidate cuts the numbers support

- **(a) Pack only the entries a job wrote.** Pack is 50 s on Linux, 124 s
  on macOS and 94 s on Windows at the median, 5% to 7% of each job; the
  most the cut can save. Supported, modestly.
- **(b) Skip `go vet ./...` on macOS and Windows.** Vet is 92 s on macOS
  and 128 s on Windows, 5% and 7% of each job. Supported, modestly; Linux
  keeps its vet.
- **(c) Restore the module download cache before `setup-go` on Windows.**
  The module download step is 82 s on Windows against 10 s on Linux and
  29 s on macOS, so Windows is where it costs. The table does not split
  the 119 s restore step between the build cache and the module downloads,
  so whether the order changes anything is not shown. Not supported by
  these numbers.
- **(d) Run the unit jobs' packages in fewer `go test` invocations.** Not
  supported: `infraweave-lab unit` already runs one `go test` per package so
  that each package's cache entry is keyed on its own test binary, and
  fewer invocations would key a group of packages together.

Cutting (a) and (b) together saves at most 222 s of Windows's 1838 s, 12%.
Raising the share of packages that replay moves more: tests are 68% of the
Windows job.

## Why packages rerun

Go's test cache replays a package when its test binary, its flags, the
files its tests opened or stat'd and the variables they read match a
cached run. For each package that ran in two release-only runs, the
cause below comes from two checks against the commit whose cache the job
restored. The test binary: whether a module package among the package's
test dependencies (`go list -deps -test`) has a changed file, or a module
it links has another version in `go.mod`. The reads: Go's own test log of
the package's tests (`-test.testlogfile`, the list the cache keys on),
from a local run, against the files the diff changed and the variables
that differ between the runs. No package that replayed fails either
check.

- [49553843985](https://github.com/weaveplatform/infraweave/actions/runs/49553843985),
  base `120b6a33`: every system restored the cache of `54731891`, seventeen
  commits older. The sixteen landed pull requests between them published
  no cache, as none of their runs was in mode `all`, and the base's own
  publish saved its caches four to eight minutes after the unit jobs had
  restored. Those commits changed Go code and refreshed `go.mod`.
- [49755606411](https://github.com/weaveplatform/infraweave/actions/runs/49755606411),
  base `e41ce176`: every system restored the cache of `8603fea1`, two
  commits older, one of which changed Go code. 321 of 327 packages
  replayed on Linux and macOS, 309 on Windows.

| Cause | 49553843985 ubuntu, macos, windows | 49755606411 ubuntu, macos, windows | Change |
|---|---|---|---|
| The test binary changed between the restored cache's commit and the base | 201, 201, 201 | 2, 2, 2 | The jobs restore the cache of the commit the checkout merges into, waiting for its publish: [Which commit's cache a run restores](#which-commits-cache-a-run-restores) |
| `go.mod` changed, and `repofiles` stat'd it to find the module root | 41, 41, 41 | 0, 0, 0 | `repofiles` takes the root from the test binary's package path |
| A variable GitHub Actions sets per run, `GITHUB_REF`, differs | 0, 0, 0 | 1, 1, 1 | `infraweave-lab unit` runs the tests without `GITHUB_*`, `RUNNER_*` and `ACTIONS_*` |
| A file the tests read changed | 0, 0, 0 | 3, 3, 3 | None: a real input |
| `PATH` differs: the Windows runner image of the run that filled the cache, `20261213.340.1`, is not this run's, `20261207.335.1` | 0, 0, 0 | 0, 0, 12 | None: the runner image is GitHub's |
| Not found | 0, 1, 0 | 0, 0, 0 | None |

The `PATH` cause is inferred: all twelve Windows-only misses read `PATH`,
fourteen of the fifteen packages that read it ran on Windows, Linux and
macOS ran on the same image in both runs and replayed them, and the logs
do not print `PATH`. `internal/devtools/lab/plan` also reads
`GITHUB_HEAD_REF`, the pull request's branch, which no longer reaches it.

What a run restores is the larger cause: main saves a cache only after a
landed run in mode `all`, a pull request that starts within minutes of a
push would restore before main's publish of that push has saved, and a
run restores the newest entry of its prefix when its base's is missing or
evicted (at 14:39 UTC on 2026-12-15 the Linux entry was gone). A run that
restores its base's own cache reruns only what its own change and the
runner image change.

## Which commit's cache a run restores

Every job that restores keys on the commit its checkout merges into, the
merge commit's first parent, which the `plan` job names as its
`merge-base` output. The pull request's recorded base can lag behind it:
run [49564718543](https://github.com/weaveplatform/infraweave/actions/runs/49564718543)
recorded base `120b6a33` but merged into `ded6ca63`; its Windows unit job,
keyed on the recorded base, restored `120b6a33`'s cache and replayed 0 of
389 packages. When the unit jobs run,
`plan` waits with `infraweave-lab gocache wait` for the Publish run of the
merge base to end its go cache job of each unit system, at most
`gocache.PublishBound`, 25 minutes, after that run started. It waits only
while a publish of the merge base can still come: not when the merge base
has no publish run, when the run's cache jobs are skipped because the
landed run packed nothing, or when the run ended. Each restoring job's
summary names the commit whose cache it restored and its distance from
the merge base. The process is in
[docs/testing/README.md](../testing/README.md#the-gate).

The bound is sized from the publish runs that saved go caches on
2026-12-15 and 2026-12-16: minutes from the run's start to the end of each
leg, the FIPS leg, which is not waited for, beside them:

| Publish run | Commit | Linux | macOS | Windows | Last go leg | FIPS |
|---|---|---|---|---|---|---|
| [49489322965](https://github.com/weaveplatform/infraweave/actions/runs/49489322965) | `54731891` | 9.0 | 12.6 | 9.7 | 12.6 | 20.7 |
| [49553511473](https://github.com/weaveplatform/infraweave/actions/runs/49553511473) | `120b6a33` | 9.4 | 10.3 | 13.1 | 13.1 | 27.5 |
| [49563721986](https://github.com/weaveplatform/infraweave/actions/runs/49563721986) | `ded6ca63` | 8.8 | 9.2 | 15.5 | 15.5 | 19.7 |
| [49572716363](https://github.com/weaveplatform/infraweave/actions/runs/49572716363) | `8603fea1` | 11.6 | 6.9 | 15.7 | 15.7 | 13.4 |
| [49761772546](https://github.com/weaveplatform/infraweave/actions/runs/49761772546) | `33c11cbe` | 9.6 | 10.5 | 11.0 | 11.0 | 11.4 |
| [49774566934](https://github.com/weaveplatform/infraweave/actions/runs/49774566934) | `d64e9b68` | 8.6 | 20.3 | 10.3 | 20.3 | 12.5 |

The longest, 20.3 minutes, waited 7 minutes for a macOS runner; the
bound leaves 5 minutes over it. A pull request's run whose plan reaches
the wait `t` minutes after the merge base's publish run started waits at
most `25 - t` minutes. The minutes come from each run's jobs:

```sh
gh api "repos/{owner}/{repo}/actions/runs/<id>/jobs?per_page=100" \
  --jq '.jobs[] | "\(.name) \(.status) \(.conclusion) \(.completed_at)"'
```

and each restoring job's line from its log:

```sh
gh run view <run> --json jobs --jq '.jobs[] | "\(.databaseId) \(.name)"' |
  while read -r job name; do
    printf '%s: ' "$name"
    gh api "repos/{owner}/{repo}/actions/jobs/$job/logs" | grep -o 'Go cache: restored [^"]*' | head -1
  done
```

### Each package that ran

[49553843985](https://github.com/weaveplatform/infraweave/actions/runs/49553843985):

| Package | Ran on | Cause |
|---|---|---|
| `api` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/access/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/adapters/githuboauth` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/adapters/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/adapters/oidc` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/adapters/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/adapters/saml` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/adapters/scimserver` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/core/federation` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/access/internal/core/linking` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/core/oauth` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/core/scim` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/access/internal/core/sso` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/agent/backend` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/agent/bootstrap` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/agent/cli` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/agent/cloudauth` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/agent/config` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/agent/controller` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/agent/exec` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/agent/executor/kubernetes` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/agent/launcher` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/agent/runner` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/agent/source` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/agent/tools` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/agent/vendors` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/agent/workeridentity` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/agent/workspace` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/app` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/app/config` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/cloud/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/cloud/awsfake` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/cloud/gcpfake` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/cloud/internal/aws` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/cloud/internal/azure` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/cloud/internal/gcp` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/cloud/internal/hostidentity` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/cloud/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/configuration/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/configuration/internal/core` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/configuration/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/devtools/dataview` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/docscheck` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/gomoddownload` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/image` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/image/cli` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/devtools/image/runnerimage` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/devtools/lab` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/acceptancerun` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/app` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/lab/baseline` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/bootstrap` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/changed` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/ci` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/ciidentity` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/lab/command` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/lab/deployedserver` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/drift` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/evidence` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/lab/fipsgate` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/gocache` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/lab/hostedvcsproviders` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/hostedvcsproviders/azuredevops` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/hostedvcsproviders/bitbucketcloud` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/hostedvcsproviders/bitbucketdatacenter` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/hostedvcsproviders/github` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/hostedvcsproviders/gitlab` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/issue` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/journal` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/kube` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/localdockerservices` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/localk3scluster` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/localtestcontainers` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/managedcloudplatform` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/managedcloudplatform/inputs` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/managedcloudplatform/provider` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/managedcloudplatform/provider/aws` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/managedcloudplatform/provider/azure` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/managedcloudplatform/provider/fake` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/managedcloudplatform/provider/gcp` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/managedcloudplatform/provider/providertest` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/managedcloudplatform/runstate` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/managedcloudplatform/stages` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/misses` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/onboard` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/password` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/perpackage` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/lab/pki` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/devtools/lab/plan` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/plan/graph` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/plan/maps` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/plan/repo` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/readmap` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/terraform` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/lab/testinfrastructure` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/devtools/lab/trace` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/lab/tunnel` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/devtools/openapibundle` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/pythonallowlist` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/devtools/sigcheck` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/specref` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/stubgen` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/vendorsfixtures` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/devtools/workerchart` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/events/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/events/internal/adapters/metrics` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/events/internal/adapters/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/events/internal/core/delivery` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/expressions/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/expressions/internal/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/features/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/features/internal/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/features/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/iac/iactest` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/iac/opentofu` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/iac/plan` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/iac/sanitize` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/iac/terraform` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/iac/terragrunt` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/platform/audit` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/cron` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/kek/awskms` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/kek/azurekv` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/kek/gcpkms` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/kek/kektest` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/kek/vault` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/signer/awskms` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/signer/azurekv` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/signer/gcpkms` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/crypt/signer/vault` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/expr` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/httpkit/middleware/idempotency` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/httpkit/middleware/ratelimit` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/httpkit/problem` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/platform/objectstore/azureblob` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/objectstore/blobs` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/objectstore/fs` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/objectstore/gcs` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/objectstore/objectstoretest` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/objectstore/s3` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/observe` | macos | Not found: its test binary and its reads (unset `OTEL_*` variables) match the restored cache, and it replayed from that cache in run 49540327969 |
| `internal/platform/outbox` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/queue` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/queue/queuetest` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/rego` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/platform/runnerimages` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/platform/sql` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/sql/integrity` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/sql/migrate` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/sql/notify` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/sql/search` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/sql/search/searchtest` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/sql/sqltest` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/platform/tx` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/policies/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/policies/internal/catalogue` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/policies/internal/combine` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/policies/internal/core` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/policies/internal/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/policies/internal/inputs` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/policies/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/adapters/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/adapters/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/approval` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/changes` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/dependencies` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/external` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/handover` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/initialization` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/logs` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/machine` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/runs/internal/core/policyinput` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/policytrigger` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/read` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/references` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/report` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/schedule` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/surface` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/timers` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/runs/internal/core/trigger` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/schedules/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/schedules/internal/core` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/schedules/internal/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/schedules/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/stacks/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/stacks/internal/core` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/stacks/internal/dependency` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/stacks/internal/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/stacks/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/state/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/state/internal/backend` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/state/internal/core` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/state/internal/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/state/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/state/internal/urls` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/azuredevops` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/bitbucketcloud` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/bitbucketdc` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/github` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/gitlab` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/http` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/rawgit` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/adapters/webhookcheck` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/feedback` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/intake` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/integration` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/lifecycle` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/port` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/port/sourcetest` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/pullrequest` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/push` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vcs/internal/core/source` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vendors/assembly` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vendors/internal/index` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/vendors/internal/index/indextest` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `internal/vendors/internal/pg` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/vendors/internal/surface` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `internal/workers/assembly` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/workers/internal/adapters/http` | ubuntu, macos, windows | Test binary: module code it links changed |
| `internal/workers/internal/adapters/pg` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/workers/internal/adapters/protocol` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `internal/workers/internal/core/worker` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `pkg/sdk` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `test/acceptance` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/acceptance/internal/harness` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/acceptance/internal/steps/api` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/acceptance/internal/steps/auth` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/acceptance/internal/steps/runs` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/acceptance/internal/steps/state` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/acceptance/internal/steps/vcs` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/acceptance/internal/steps/workers` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/deps` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `test/lab/capabilityprofile` | ubuntu, macos, windows | Test binary: module code it links changed |
| `test/lab/deployment` | ubuntu, macos, windows | Test binary: module code and a module version it links changed |
| `test/lab/githubapp` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `test/lab/vcslive` | ubuntu, macos, windows | Test binary: a module it links changed version |
| `test/openapibundle` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `test/repofiles` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |
| `test/specref` | ubuntu, macos, windows | `go.mod`, which `repofiles` stats to find the root, changed |

[49755606411](https://github.com/weaveplatform/infraweave/actions/runs/49755606411):

| Package | Ran on | Cause |
|---|---|---|
| `internal/devtools/jobtimings` | ubuntu, macos, windows | Test binary: its own code changed |
| `internal/devtools/lab/ci` | ubuntu, macos, windows | Test binary: its own code changed |
| `internal/app` | ubuntu, macos, windows | Read: `TestUnitMigrationNames` and `TestUnitDepguardFixtures` list every directory of `internal/`, and files of `internal/devtools/jobtimings` and `internal/devtools/lab/ci` changed |
| `internal/devtools/lab/changed` | ubuntu, macos, windows | Read: it opens `jobtimings_test.go` and `rules_test.go`, which changed |
| `internal/devtools/lab/plan` | ubuntu, macos, windows | Read: it opens `quality-gate.yml`, `selection-maps.yml` and the `go-cache` action, which changed; it also reads `GITHUB_HEAD_REF` |
| `internal/devtools/image/cli` | ubuntu, macos, windows | Variable: `t.Setenv("GITHUB_REF", …)` reads the run's `GITHUB_REF`, `refs/pull/7/merge` here and another pull request's ref in the run that filled the cache |
| `internal/agent/initcommand` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/image` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/image/runnerimage` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/baseline` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/drift` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/hostedvcsproviders` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/managedcloudplatform/provider` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/plan/graph` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/plan/maps` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/plan/repo` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |
| `internal/devtools/lab/tunnel` | windows | Variable: it reads `PATH`, and the Windows runner image differs from the one that filled the cache |

### Replay on a pull request that changes no Go code

A documentation-only pull request runs no unit job: the plan sends it to
the docs check alone. The replay count comes from the first pull request
whose plan runs the unit jobs in mode `all` and that changes no Go code,
such as a release pull request, from each unit job's last line:

```sh
gh run view <run> --json jobs \
  --jq '.jobs[] | select(.name | startswith("go-unit-tests · os=")) | "\(.databaseId) \(.name)"' |
  while read -r job name; do
    printf '%s: ' "$name"
    gh api "repos/{owner}/{repo}/actions/jobs/$job/logs" | grep -o 'unit: [0-9]* packages, [0-9]* replayed from the cache'
  done
```

Its counts per system, the commit whose cache each job restored and the
Windows unit job's time go here once such a run has finished.

## The tool cache

The jobs that only build a tool restore the tools cache, built from
`./tools/...` and published on every push to `main`. The `Docs check` job
keeps `build: 'false'`: it restores the module downloads alone, 6 s in the
one run measured, and the tool cache holds nothing `make docs-check`
builds, which is a test binary of `internal/devtools/docscheck`.
