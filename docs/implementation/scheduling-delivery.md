# Scheduling delivery verification

Delivery gate: [#977](https://github.com/weaveplatform/infraweave/issues/977).
Epic: [#967](https://github.com/weaveplatform/infraweave/issues/967).
P16's [plan](plan.md#p16-scheduling-drift-detection-and-stack-dependencies)
sets the exit criteria; this audit records the executed evidence that they
hold at one tested revision: every served P16 operation's success, denial and
failure scenarios, the integrated proof on two servers over one database, the
observations each ticket implemented and the registers that follow from them.

## Evidence boundary

Every child implementation of the epic is merged. The audit rests on executed
sources only, none of them a synthetic fixture:

| Source | Revision | Result |
| --- | --- | --- |
| Pull request's quality gate, [#1063](https://github.com/weaveplatform/infraweave/pull/1063) | `92e7a6ab`, [CI 46860058628](https://github.com/weaveplatform/infraweave/actions/runs/46860058628) | All 39 applicable jobs passed and one was skipped as not applicable: eight acceptance partitions with **1,484 scenarios / 35,391 steps**, every one passing, native and capture suites, certified FIPS for every suite, the Terraform policy and Kubernetes batches, parity, and coverage at 95.4% total with every package at 90% or more. The first attempt's `accept-integrations` failed before any step ran, the runner's Docker reporting no `postgres:18.7` image, and its Kubernetes batch failed at `terraform init` of the lab root; `fips-integrations` passed the same scenarios in that attempt, and the rerun of the two jobs passed |
| Local `make accept PARTITION=core`, plain and `FIPS=1` | `92e7a6ab` | Passed: **431 scenarios / 6,925 steps** each |
| Local `make accept PARTITION=runs`, plain and `FIPS=1` | `92e7a6ab` | Passed: **111 scenarios / 4,020 steps** each |
| Local `make test`, `make lint`, `make verify-reference`, `make verify-generate`, `make docs-check`; `make verify-parity` over the pull request's merged partition reports | `92e7a6ab` | Passed |

The local runs used native ARM64 Docker Desktop 29.6.1 and the OpenTofu and
Terraform releases the recorded release-index fixtures name. Each report
counts only scenarios whose every step passed. A scenario with no steps, a
skipped, pending or undefined step, or an empty selection fails the report and
the capability state check alike. No count below includes one.

## Operation matrix

Each operation of the matrix has passing `@case:success`, `@case:denial` (403,
or the not-found answer that hides a stack the caller cannot read) and
`@case:failure` scenarios at the tested revision, through real PostgreSQL and,
where a run executes, a real launcher. The counts are passing scenarios that
name the operation with `@op:`.

| Group | Operation | Success | Denial | Failure |
| --- | --- | ---: | ---: | ---: |
| Drift Detection | `stackIntegrationDriftDetectionCreate` | 12 | 2 | 1 |
| | `stackIntegrationDriftDetectionUpdate` | 1 | 1 | 1 |
| | `stackIntegrationDriftDetectionPatch` | 3 | 1 | 1 |
| | `stackIntegrationDriftDetectionDelete` | 1 | 1 | 1 |
| Scheduled runs | `stackScheduledRun` | 5 | 2 | 1 |
| | `stackScheduledRunCreate` | 6 | 3 | 1 |
| | `stackScheduledRunUpdate` | 1 | 3 | 1 |
| | `stackScheduledRunPatch` | 1 | 3 | 1 |
| | `stackScheduledRunDelete` | 1 | 2 | 1 |
| Scheduled tasks | `stackScheduledTask` | 2 | 2 | 1 |
| | `stackScheduledTaskCreate` | 6 | 2 | 1 |
| | `stackScheduledTaskUpdate` | 1 | 2 | 1 |
| | `stackScheduledTaskPatch` | 1 | 2 | 1 |
| | `stackScheduledTaskDelete` | 1 | 2 | 1 |
| Scheduled deletes | `stackScheduledDelete` | 1 | 2 | 2 |
| | `stackScheduledDeleteCreate` | 4 | 2 | 3 |
| | `stackScheduledDeleteUpdate` | 1 | 2 | 1 |
| | `stackScheduledDeletePatch` | 1 | 2 | 1 |
| | `stackScheduledDeleteDelete` | 1 | 2 | 1 |
| Dependencies | `stackDependency` | 1 | 2 | 1 |
| | `stackDependencyCreate` | 1 | 3 | 1 |
| | `stackDependencyUpdate` | 1 | 3 | 1 |
| | `stackDependencyPatch` | 1 | 2 | 1 |
| | `stackDependencyDelete` | 1 | 3 | 3 |
| | `stackDependenciesCreateInBatch` | 1 | 3 | 1 |
| References | `stackDependenciesAddReference` | 1 | 3 | 1 |
| | `stackDependenciesAddReferences` | 2 | 2 | 1 |
| | `stackDependenciesUpdateReference` | 1 | 2 | 1 |
| | `stackDependenciesUpdateReferences` | 1 | 2 | 1 |
| | `stackDependenciesDeleteReference` | 1 | 2 | 1 |
| | `stackDependenciesDeleteReferences` | 1 | 2 | 1 |
| Runs | `runExternalDependencyMarkAsCompleted` | 2 | 1 | 1 |
| | `runDestroyTrigger` (dependants refused) | 3 | 1 | 3 |
| | `stackDelete` (dependants refused) | 13 | 3 | 6 |
| Drift marks | `stack` | 34 | 8 | 4 |
| | `searchStacks` | 7 | 4 | 1 |
| | `runChangesV2` | 4 | 1 | 1 |
| | `runChangesV3` | 4 | 1 | 1 |

The features that carry them, at the tested revision:

| Feature | Scenarios | Steps |
| --- | ---: | ---: |
| `runs/schedules_delivery.feature` | 2 | 177 |
| `stacks/dependencies.feature` | 1 | 46 |
| `runs/scheduled_runs.feature` | 5 | 184 |
| `runs/missed_firings.feature` | 1 | 29 |
| `runs/drift_detection.feature` | 9 | 347 |
| `stacks/dependency_routes.feature` | 10 | 267 |
| `stacks/schedules.feature` | 7 | 253 |
| `stacks/schedules_public_pool.feature` | 1 | 13 |
| `stacks/drift_detection_routes.feature` | 4 | 111 |
| `stacks/dependant_runs.feature` | 1 | 35 |
| `runs/external_dependencies.feature` | 4 | 95 |
| `runs/destroy_trigger.feature` | 5 | 186 |
| `stacks/destroy.feature` | 5 | 195 |
| `runs/changes.feature` | 3 | 142 |
| **Total** | **58** | **2,080** |

The drift marks of [#976](https://github.com/weaveplatform/infraweave/issues/976)
are read through `stack` and `searchStacks` (`isDrifted`, `driftDetectedBy`)
and through `runChangesV2` and `runChangesV3` (`drifted` on each managed
entity and the `DRIFT` phase), whose success, denial and failure scenarios
the operations above already count.

### Dependency permissions

Creating, changing or deleting a dependency, singly or in a batch, needs
`SPACE_ADMIN` or `STACK_DEPENDENCIES_MANAGE` on the dependant's space, and
adding, changing or deleting its references `SPACE_ADMIN` or
`STACK_DEPENDENCIES_REFERENCES_MANAGE` there; both need `SPACE_READ` on the
upstream's (C166). Deleting a dependency deletes its references with it. The
route's `x-infraweave-action` and the dependency service both decide it.
`stacks/dependency_routes.feature` holds the denials: *A space writer of the
dependant changes no dependency and no reference* refuses all eleven write
operations with 403 naming `SPACE_ADMIN`, and *An admin of one space makes its
stacks depend on stacks it only reads, and no stack it only reads depend on its
own* creates, changes and deletes a dependency on a stack the caller only
reads, while every write whose dependant the caller only reads answers 403.
*A role holding one dependency action manages dependencies or references
alone* admits each action to its own operations.

## Integrated proof

`runs/schedules_delivery.feature` runs on two `infraweave all` servers over one
PostgreSQL database, with a real launcher of a private pool running OpenTofu in
Docker:

- **Chain.** Stacks a, b and c form a -> b -> c. b references a's output
  through an expression that upper-cases it, and c references b's output
  through a `FILE_MOUNT` reference, which reaches c's run as an environment
  variable. A first run on a runs b and c after it, each plan hook printing
  the value received.
- **Schedule.** A cron scheduled run on a, with its own runtime configuration,
  falls due on both servers and fires once, creating one tracked run. b and c
  then run in the chain's workflow and plan with the new values, `TWO` and
  `b-TWO`; the schedule moves to its next cron time.
- **Drift.** c's configuration reads a host file the launcher mounts
  read-only into every run. Rewriting it changes what c finds outside the
  tool: the drift run marks c `isDrifted` by that run, in `stack` and
  `searchStacks`, and `terraform_data.world` drifted in the `DRIFT` phase,
  with one `drift_detected` event. Restoring the file makes the next drift
  run clean, which clears the marks. With reconcile set, a further change is
  found, reconciled by a tracked run that applies it, and the drift run after
  it is clean.
- **Refusals.** Destroying a, and deleting it with its resources, are refused
  naming its dependant b, and a has no run beyond its two.
- **Public pool.** A public-pool stack's cron scheduled run and drift
  detection each fire once and create nothing, and each `nextSchedule` is the
  next time its cron expression gives (DV-143).

The two scenarios ran **2 scenarios / 177 steps** in the `runs` partition of the pull request's quality gate and its certified-FIPS twin, and locally in both.

The acceptance criteria's four features pass at the same revision:
`stacks/dependencies.feature`, `runs/scheduled_runs.feature`,
`runs/missed_firings.feature` and `runs/drift_detection.feature`. Each
scheduled kind fires once per time on two servers: scheduled runs and tasks in
*A cron run, a timestamp run and a task each fire once per scheduled time
across two servers*, scheduled deletes in the scheduled delete scenarios of
the same feature, drift detection in *A drift detection fires once per time
across two servers*, and missed firings once after a restart of both.

## Observation matrix

| Question | Recorded observation or decision | Implemented by | Asserted by |
| --- | --- | --- | --- |
| C60 | `driftDetectionRunLimit` 0 disables drift detection; null or negative is unlimited | [#974](https://github.com/weaveplatform/infraweave/issues/974), on the pool field of [#373](https://github.com/weaveplatform/infraweave/pull/373) | `runs/drift_detection.feature`: *A pool whose drift detection run limit is 0 fails each drift run as it is created*; *A pool at its drift detection run limit holds a further drift run until the first ends* |
| C151 | Maintainer decision 2026-12-02: a refused scheduled delete is kept and postponed 15 minutes at each pass, as observed on the public pool | [#972](https://github.com/weaveplatform/infraweave/issues/972) | `runs/scheduled_runs.feature`: *A scheduled delete of a stack other stacks depend on deletes nothing and fires again once its dependency is deleted*; *A public-pool stack's schedules create nothing until it selects a private pool*; each reads `nextSchedule` postponed 15 minutes |
| C161 | Maintainer decision 2026-12-02: a scheduled delete of a stack with dependants is postponed until they are gone; a failed destroy run leaves the stack, clears its deleting mark and consumes the one-shot schedule | [#972](https://github.com/weaveplatform/infraweave/issues/972), [#828](https://github.com/weaveplatform/infraweave/issues/828) | `runs/scheduled_runs.feature` as for C151; `stacks/destroy.feature`: *A scheduled delete whose destroy run fails leaves the stack, no longer deleting, and fires no more* |
| C163 | `ignoreState` admits every stack state; without it drift detection fires on a FINISHED stack alone | [#974](https://github.com/weaveplatform/infraweave/issues/974) | `runs/drift_detection.feature`: *A drift detection fires once per time across two servers, on a FINISHED stack or one whose state it ignores, and waits for its run* |
| C165 | Capture 2026-12-01: a reference without `type` reads back `ENVIRONMENT_VARIABLE`; `FILE_MOUNT` is stored and reaches the run as an environment variable named by `inputName` | [#970](https://github.com/weaveplatform/infraweave/issues/970), [#975](https://github.com/weaveplatform/infraweave/issues/975) | `stacks/dependency_routes.feature`: *References map outputs to inputs and round-trip their expressions*; `runs/schedules_delivery.feature`, c's `FILE_MOUNT` reference |
| C166 | Maintainer decision 2026-12-02: read on the upstream's space and admin on the dependant's | [#977](https://github.com/weaveplatform/infraweave/issues/977) | `stacks/dependency_routes.feature`, the scenarios under [Dependency permissions](#dependency-permissions) |
| C168 | Capture 2026-12-01: marking an ID no run carries answers `phantom: true`; a finished or failed mark is kept and later marks fail | [#971](https://github.com/weaveplatform/infraweave/issues/971) | `runs/external_dependencies.feature`: *An ID no run carries is marked and keeps its mark* |
| C274 | Capture 2026-12-01: the pool form sends `driftDetectionRunLimit` 0 to disable, the number to limit, -1 with the switch off | [#974](https://github.com/weaveplatform/infraweave/issues/974) | `runs/drift_detection.feature`, the two pool-limit scenarios of C60; `workers/pools.feature` reads the limit back |
| C307 | Maintainer decision 2026-12-02: a drift run marks every address its plan's `resource_changes` would change | [#976](https://github.com/weaveplatform/infraweave/issues/976) | `runs/drift_detection.feature`: *A drift run marks its stack and every resource its plan would change until a tracked run finishes*; `runs/schedules_delivery.feature` |

No observation was accepted as unobtainable, so none names a fallback.

## Registers

- `api/parity-baseline.deploy.json` accepts no P16 operation as missing, and
  `specref parity --states --check` agrees with the merged partition reports.
- `docs/data/capabilities.json`: `tag:Drift Detection` stays `implemented`, and `tag:Stacks` and `tag:Runs` stay `partial` for operations of other phases. The Terraform rows of `scheduling` and `drift-detection`, and the stack dependency rows, now record `partial`: `resource:spacelift_drift_detection`, `resource:spacelift_scheduled_run`, `resource:spacelift_scheduled_task`, `resource:spacelift_scheduled_delete_stack`, `resource:spacelift_stack_dependency`, `resource:spacelift_stack_dependency_reference` and the drift detection and three schedule data sources. The API is complete; the native provider remains P24.
- `docs/data/deviations.json`: DV-090 (cron and timezone input) and DV-107
  (output reference expressions) describe the served behaviour. DV-143
  records that a public-pool stack's drift detection moves `nextSchedule` to
  the next cron time, where Spacelift was observed moving it about three hours
  off the grid (C318).
- `docs/data/open-questions.json`: C60, C163, C165, C168, C274 and C307 carry
  the observations the tickets implemented; C151, C161 and C166 carry the
  maintainer decisions of 2026-12-02, with Spacelift parity unverified. C278
  stays resolved from report 32 (2026-11-17).

## Capture provenance and open gaps

No vendor capture was taken or replayed for this delivery. The remaining exit
captures are pending replays and none is claimed: C38, C153 to C160, C162,
C164, C167, C288 and C290. Where a record among them reads resolved, it is
settled by infraweave's design with Spacelift parity unverified, not by a
replay.

## Remaining boundaries

- The Terraform provider's scheduling, drift detection and dependency
  resources stay with P24; their records claim at most `partial`.
- The epic stays open until the maintainer closes it; child closure and this
  audit do not close it.
