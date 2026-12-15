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
packages longest (`docscheck` 271 s and 426 s). Packages that read many
repository files are the longest, so the likely cause is that a changed
file they open misses their cache entry; this was not confirmed by a
local run, because a cold local `infraweave-lab unit` had run 38 of 327
packages after 12 minutes and was stopped.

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

## The tool cache

The jobs that only build a tool restore the tools cache, built from
`./tools/...` and published on every push to `main`. The `Docs check` job
keeps `build: 'false'`: it restores the module downloads alone, 6 s in the
one run measured, and the tool cache holds nothing `make docs-check`
builds, which is a test binary of `internal/devtools/docscheck`.
