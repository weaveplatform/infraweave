# Selection measurement

Head: `f28cb440aa3a90bdb96ce769229e3e35f3a119ee`
Maps recorded at: `308b3c989161d576737c7b0e70a5a3ef4d41c7e7`
Command: `infraweave-lab plan measure --commits 30`
Produced by: the `infraweave-lab` of commit `3f0941a8ecf17afeb328a312a3c56c203cd5a887`, the last that has `plan measure`

Each row replays one product commit of the first-parent history of `Head`
against the import graph and the one set of maps above, not the commit's own
tree. A product commit changes a source of a package in `api`, or under `cmd`,
`pkg` or `internal` outside `internal/devtools`. The table's counts are of
the commit's product paths alone; `whole diff` is the selection for every path
the commit changed. The maps are the `selection-maps-<commit>` artifact of the
commit above, kept 90 days, so the table reproduces exactly only while it
exists. There are 237 features with a pull request parallel job partition, 8
parallel job partitions and 6 capability profiles to select from.

| commit | date | subject | product paths | features selected / all (%) | parallel job partitions / all | features at parallel-job-partition grain (%) | capability profiles / all | FIPS | whole diff |
|---|---|---|---|---|---|---|---|---|---|
| 308b3c98 | 2026-12-08 | refactor(lab): place gherkin feature scenarios by capability profile tag and parallel job partition (#1354) | 2 | 133 / 237 (56.1%) | 8 / 8 | 237 (100.0%) | 3 / 6 | no | everything (path: changed .github/workflows/nightly.yml) |
| 0633dec3 | 2026-12-08 | feat(lab): keep GitLab's error for each failed lab webhook delivery (#1353) | 1 | 133 / 237 (56.1%) | 8 / 8 | 237 (100.0%) | 3 / 6 | no | 133 features |
| 8cc7ce70 | 2026-12-08 | feat(cloud): generate a stack's Google Cloud token in its worker (#1352) | 30 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | yes | everything (path: changed .golangci.yml) |
| c30136c7 | 2026-12-08 | refactor(lab): name the local Terraform roots for the infrastructure they provision (#1346) | 1 | 133 / 237 (56.1%) | 8 / 8 | 237 (100.0%) | 3 / 6 | no | everything (path: changed .github/workflows/quality-gate.yml) |
| 978bf351 | 2026-12-08 | feat(cloud): serve the per-stack Google Cloud integration with server-minted tokens (#1345) | 33 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | yes | 237 features |
| e6f51940 | 2026-12-08 | chore(images): update verified runner digest pins (#1338) | 1 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| 86c66e83 | 2026-12-08 | refactor: name Google Cloud gcp in product identifiers, fakes and features (#1340) | 18 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| 595dc940 | 2026-12-08 | refactor(lab): select runs by hosting environment and capability profile (#1339) | 1 | 0 / 237 (0.0%) | 0 / 8 | 0 (0.0%) | 0 / 6 | yes | everything (path: changed .github/workflows/managed-cloud-workers.yml) |
| 8743e8ff | 2026-12-08 | feat(reference): update the Spacelift OpenAPI specifications from upstream (#1228) | 1 | 214 / 237 (90.3%) | 8 / 8 | 237 (100.0%) | 3 / 6 | no | 214 features |
| 1041f4b3 | 2026-12-08 | feat(workers): name the Google Cloud worker identity provider GCP_SERVICE_ACCOUNT (#1336) | 11 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | yes | 237 features |
| e82d1777 | 2026-12-08 | feat(server): log the commit and FIPS 140-3 mode and module at start (#1311) | 4 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| 81558081 | 2026-12-08 | fix(agent): keep the backend's relative-path test replayable from Go's test cache (#1301) | 1 | 24 / 237 (10.1%) | 6 / 8 | 191 (80.6%) | 2 / 6 | no | everything (path: changed .golangci.yml) |
| e4a42295 | 2026-12-07 | feat(lab): run the VCS providers through the Go vcs platform (#1148) | 2 | 0 / 237 (0.0%) | 0 / 8 | 0 (0.0%) | 0 / 6 | yes | everything (path: changed .github/workflows/vcs-lab.yml) |
| b1f7c4f7 | 2026-12-05 | chore(lab): restore the test lab to the agreed design before rebuilding it (#1128) | 2 | 0 / 237 (0.0%) | 0 / 8 | 0 (0.0%) | 0 / 6 | yes | everything (path: changed .github/workflows/infraweave-lab.yml) |
| 42ac0b7a | 2026-12-04 | feat(lab): run the VCS providers through the Go vcs platform (#1123) | 2 | 0 / 237 (0.0%) | 0 / 8 | 0 (0.0%) | 0 / 6 | yes | everything (path: changed .github/workflows/quality-gate.yml) |
| 3e733b04 | 2026-12-04 | chore(images): update verified runner digest pins (#1121) | 1 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| b3cc041f | 2026-12-03 | chore(images): update verified runner digest pins (#1100) | 1 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| 82315658 | 2026-12-03 | test: read repository files in test-support code through internal/platform/testkit/repofiles (#1086) | 8 | 0 / 237 (0.0%) | 0 / 8 | 0 (0.0%) | 0 / 6 | yes | everything (path: changed .golangci.yml) |
| 908e9f08 | 2026-12-03 | fix(test): make the azure, objectstore/fs and entrafake timing tests deterministic (#1094) | 2 | 21 / 237 (8.9%) | 3 / 8 | 159 (67.1%) | 2 / 6 | yes | 21 features |
| ddc1fb0a | 2026-12-03 | refactor(lab): serve tunnel, GitHub App, TLS and password commands from infraweave-lab (#1082) | 4 | 133 / 237 (56.1%) | 8 / 8 | 237 (100.0%) | 3 / 6 | yes | everything (path: changed .golangci.yml) |
| 5ae5ec66 | 2026-12-02 | test(schedules): prove scheduling, drift detection and stack dependency delivery (#1063) | 4 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | no | 237 features |
| 40572e34 | 2026-12-02 | fix(runs): raise drift events and reconcile from the drift-marked set (#1051) | 6 | 232 / 237 (97.9%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| 9560725e | 2026-12-02 | feat(runs): mark stacks and resources drifted from drift detection (#1039) | 25 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | yes | 237 features |
| 8f0efbc9 | 2026-12-02 | feat(runs): hand upstream outputs to dependant runs (#1017) | 21 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| 4c86d361 | 2026-12-02 | feat(schedules): detect drift on a schedule and reconcile it (#1015) | 37 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | yes | 237 features |
| 2d43417c | 2026-12-02 | fix(auth): start a server whose public URL is an IP address, without security keys (#1016) | 10 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | yes | 237 features |
| d1f33829 | 2026-12-02 | feat(runs): refuse destroy runs for stacks with dependants (#1014) | 4 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| 32ce0d0f | 2026-12-02 | feat(runs): hold runs on external dependencies until marked complete (#1012) | 22 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 5 / 6 | yes | 237 features |
| cebdc063 | 2026-12-02 | feat(runs): queue dependant runs with their upstream run (#1013) | 23 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |
| dea6125e | 2026-12-01 | feat(schedules): fire scheduled runs, tasks and deletes once across replicas (#1011) | 21 | 237 / 237 (100.0%) | 8 / 8 | 237 (100.0%) | 4 / 6 | yes | 237 features |

## Summary

Share of all features selected, in percent, over 30 commits:

| grain | median | lower quartile | upper quartile | maximum |
|---|---|---|---|---|
| feature | 100.0 | 56.1 | 100.0 | 100.0 |
| parallel job partition | 100.0 | 100.0 | 100.0 | 100.0 |

Commits at feature grain: 7 at or below 25% of the features, 0 at or below 50% and above 25%, 23 above 50%.
Product paths that no longer exist and belong to no package: 3.

Threshold: the result is PASS when the median at feature grain is at most 50% and the median at
parallel-job-partition grain is at least 15 points above it. The product-feature-acceptance
jobs cost 56.7 job-minutes and the nine FIPS shards 64.5 on run 47821509729; each job
spends about 2.5 minutes before its first test, so the time selection can remove inside
a job is about 35 job-minutes. Below a 50% median the map removes at least half of that on
the typical product pull request. A gain under 15 points over parallel-job-partition grain
means the import graph and the placement tags, which need no recorded map, already give the
same saving.

Medians: feature grain 100.0%, parallel-job-partition grain 100.0%, gain 0.0 points.

Result: FAIL
