# Certified FIPS execution budgets

The required `fips-only` job aggregates complete, separately bounded FIPS
jobs of `quality-gate.yml`. Every one builds with `GOFIPS140=certified` and
runs every process with `GODEBUG=fips140=only` (`FIPS=1` in the Makefile, or
`--fips` on `infraweave-lab`). The `plan` job prints their matrix with
`infraweave-lab matrix --fips`, which takes the parallel job partitions from
`test/lab/hosting-environments/gherkin-placement.yaml`, so no workload list or
tag filter is kept in the workflow. A change selects the FIPS jobs only when
it touches `go.mod` or `go.sum`, a package that imports a cryptographic
package, or the build flags ([decision 0016](../research/decisions/0016-testing-and-acceptance.md)
D-N); otherwise the `plan` job emits no FIPS job and `fips-only` has nothing
to require.

| Job | Shard | Capability profile | Parallel job partition | Command | Go package deadline | Actions timeout |
| --- | --- | --- | --- | --- | --- | --- |
| `go-unit-tests · fips=true` | `unit` | | | `make test FIPS=1` | Go's default, 10 minutes | 40 minutes |
| `local-machine · go-acceptance-packages · fips=true` | `go-acceptance-packages` | `go-acceptance-packages` | | `make accept-go-packages FIPS=1` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=terraform-plans` | `terraform-plans` | `product-feature-acceptance` | `terraform-plans` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=terraform-plans` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=terraform-vcs` | `terraform-vcs` | `product-feature-acceptance` | `terraform-vcs` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=terraform-vcs` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=terraform` | `terraform` | `product-feature-acceptance` | `terraform` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=terraform` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=run-credentials` | `run-credentials` | `product-feature-acceptance` | `run-credentials` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=run-credentials` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=runs` | `runs` | `product-feature-acceptance` | `runs` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=runs` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=integrations` | `integrations` | `product-feature-acceptance` | `integrations` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=integrations` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=identity` | `identity` | `product-feature-acceptance` | `identity` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=identity` | 60 minutes | 75 minutes |
| `local-machine · product-feature-acceptance · fips=true · parallel-job-partition=core` | `core` | `product-feature-acceptance` | `core` | `make accept FIPS=1 PARALLEL_JOB_PARTITION=core` | 60 minutes | 75 minutes |
| `fips-only` | | | | `infraweave-lab fips-gate check`: validates complete execution receipts and dependency results | no Go test | 10 minutes, building `infraweave-lab` included |

The shard rows are the output of `infraweave-lab matrix --fips`; each shard's
Actions timeout is `JobBudget` in `internal/devtools/lab/matrix.go`: the
sixty-minute Go package deadline plus setup, compilation and coverage upload,
so the Go deadline, which names the test still running, fires before Actions
cancels the job. The CI jobs run `infraweave-lab run --fips` directly, which
is what the `make` commands do.

`go-acceptance-packages` runs every `TestAcc` family across `./...` except
`TestAccFeatures`; each parallel job partition runs `TestAccFeatures` alone
with its catalogued selector. Capture replay and the reporting of intentional
evidence gaps run in `go-acceptance-packages`. An explicit
parallel job partition always selects the feature-only recipe, so a newly registered
selector cannot fall back to the combined command, and an unknown selector
fails in the harness.

## Complete aggregation and partial reruns

Each FIPS job's `infraweave-lab fips-gate record` retains a small
`result.json` with its status, elapsed command time, source head and base,
actual checkout and tree, run ID and attempt. A successful
parallel job partition's receipt requires nonempty gherkin feature scenarios and every
reported step passed. The `go-acceptance-packages` receipt requires the
application's recorded certified FIPS mode. Receipts retain only counts and
execution and provenance facts, without gherkin feature scenario text,
credentials, Terraform state or handoffs. Sanitized artifacts of failed gherkin feature scenarios
stay separate. The jobs retain bounded progress while Go buffers output; each
command uses `-count=1` and requires real Docker.

`fips-only` runs with `always()` and depends on the `plan` job and on both
FIPS job groups. It requires every dependency result to be `success` and
exactly one selected receipt for `unit`, `go-acceptance-packages` and every
emitted parallel job partition. A missing, unexpected, duplicate, failed,
cancelled or skipped job rejects the aggregate. The `Quality gate` job
requires `fips-only`; the coverage job does not take the FIPS jobs' coverage,
and the 95% total and 90% per package thresholds apply to the other jobs'.

Artifact names include the shard and the run attempt. A GitHub "rerun failed
jobs" may reuse successful jobs from an earlier attempt of the same head and
base, checkout and tree, and run. The aggregate validates all receipts,
rejects duplicates for a shard and attempt, and selects the greatest attempt
per shard, so a newer failure overrides an older success. Different source
trees or runs cannot be combined. The aggregate `summary.json` retains the
selected attempts and per-command timings. GitHub documents that reruns keep
the original SHA and ref and successful prerequisite outputs in its
[rerun contract](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs).
The pinned [artifact downloader](https://github.com/actions/download-artifact/blob/9000827ccba6bdab643e8b6fd33ac0654aef8333/README.md)
collects matching artifacts from the workflow run into separate directories;
attempt-specific names preserve earlier successful receipts.
