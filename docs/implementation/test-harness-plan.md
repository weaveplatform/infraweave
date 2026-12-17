# Test harness plan

This document is the plan for the test tooling: the vocabulary, the catalogue
of runs, the design of the cloud runs, and the backlog that builds them. It was
agreed with the maintainer on 2026-12-07 and is written against `main` at
`6f5a18d5`. [Decision 0016](../research/decisions/0016-testing-and-acceptance.md)
holds the testing rules; where this plan changes one, the
[table of changed decisions](#decisions-this-plan-changes) says so, and the
first tickets of the backlog amend the decision record in place.
[`docs/testing/`](../testing/README.md) describes what runs today; the backlog
brings it to what this plan describes.

The GitHub issues are the tickets. Each one is written so that it can be done
without this document; the [backlog section](#backlog) indexes them.

## What the plan answers

Four findings, measured on 2026-12-07:

- **The cloud runs do not work and are not in Go.** `infraweave-lab` runs the
  unit, local, deployed and version control provider runs. The cloud runs went
  through a Python coordinator of 2,120 lines that passed once in its last 19
  runs, and the Go tool refuses `aws`, `azure` and `google`. Nothing removes a
  leaked cloud resource, nothing alerts on spend, and the bounds a run declares
  are parsed and never enforced.
- **Python remains.** 5,789 lines: the cloud coordinator and its onboarding
  script, the image build scripts, the runner image tooling, and a
  pip-installed SCIM client.
- **Selection over-runs.** 27% of recent pull request runs selected everything,
  because any workflow file forces it. A change to `CHANGELOG.md` alone re-ran
  the work of an earlier merge (44 minutes). The fastest pull request takes 16
  minutes, and a documentation-only pull request is not cheap. Three workflows
  select outside the plan.
- **Words meant several things.** One word named a YAML file, a Gherkin block
  and a deployment shape; another named the product, a cloud and what the tool
  stands up. Documents, diagrams, code and tickets each used a different set,
  and tickets written in those words sent work down the wrong path.

## Taxonomy

One term has one meaning. The terms are deliberately long: a single word on
its own is not accepted where a row of this table applies, and a docs check
enforces it.

![The test taxonomy](../diagrams/test/taxonomy.drawio.svg)

| Term | Meaning | Values |
|---|---|---|
| **test dependency kind** | What a go test function needs, read from its name prefix | `TestUnit` needs nothing. `TestAcc` needs Docker on the machine. `TestE2E` needs provisioned or live infrastructure, and fails when a prerequisite is missing; it never skips. |
| **platform hosting environment** | Where the infraweave under test is hosted | `local-machine`, `aws`, `azure`, `gcp` |
| **platform capability profile** | One capability proven on a hosting environment: one YAML file, one page under `docs/testing/`, one result | the [catalogue](#catalogue) |
| **worker pool cloud** | The cloud a worker pool's cluster runs in | `aws`, `azure`, `gcp` |
| **version control provider** | The provider under test | `github`, `gitlab`, `bitbucket-cloud`, `bitbucket-data-center`, `azure-devops` |
| **credential issuing path** | Whose identity the cloud trusts | `infraweave-issued-oidc-token`, `server-assumed-cloud-role`, `worker-assumed-cloud-role` |
| **run deploys into cloud** | The cloud whose role a run ends up holding | `aws`, `azure`, `gcp` |
| **provisioned test infrastructure** | What `infraweave-lab` stands up before the tests start | `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers`, `managed-cloud-platform`, `bootstrapped-cloud-resources` |
| **run trigger cadence** | What started a run | `developer-machine`, `pull-request`, `main-publish`, `nightly-if-changed`, `weekly-if-changed`, `pre-release`, `manual-dispatch` |
| **parallel job partition** | A split of one platform capability profile across CI jobs; it has no meaning outside CI | the eight pull request partitions of `product-feature-acceptance` |
| **lab** | The tool `infraweave-lab` and its data under `test/lab`; nothing else | |
| **platform** | The infraweave under test; nothing else | |

The cloud identifier for Google Cloud is `gcp` in directories, state keys,
secrets, flags, the worker Terraform module, its contract value and the served
API. Google's own product names (GKE, Cloud Run, Cloud KMS) keep their
spelling, and so do `GOOGLE_OAUTH` and `GOOGLE`, which name Google sign-in.

### Retired words

| Retired | Use instead |
|---|---|
| suite | platform capability profile, or the named thing (contract tests) |
| capability scenario, platform scenario, test scenario | platform capability profile |
| gherkin test scenario; scenario, on its own | gherkin feature scenario |
| cell, case, batch, matrix variant | the named dimension: worker pool cloud, version control provider, credential issuing path, run deploys into cloud |
| substrate, lab platform, platform (of what the tool stands up) | provisioned test infrastructure |
| partition, shard, on their own | parallel job partition |
| `containers`, `dockerservices`, `kubecluster`, `vcs` | `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers` |
| `workers-<cloud>`, `federation-<cloud>`, `objectstore-cloud`, `kek-cloud`, `multicloud` | a cloud platform hosting environment with its platform capability profiles |
| `google`, for the cloud | `gcp` |
| lab (of a run, a cloud account, a cluster) | the named thing; "lab" is the tool |

`@case:*` Gherkin tags keep their spelling and are exempt.

### A single test

One `Scenario:` or `Example:` block of a feature file, or one row of a
Scenario Outline, is a **gherkin feature scenario**. One Go `Test…` function
is a **go test function**. There is no word for both. "Scenario" means only a
gherkin feature scenario: the level above it was renamed to *profile* so that
the word has one meaning, after a comparison with eighteen other projects and
standards found none that keeps it at two levels.

## Catalogue

A run is named by its platform hosting environment and its platform capability
profile. Unit tests have neither: `make test` runs them.

| Platform hosting environment | Platform capability profile | Provisioned test infrastructure | Run trigger cadence |
|---|---|---|---|
| `local-machine` | `go-acceptance-packages` | `local-testcontainers` | `pull-request` |
| `local-machine` | `product-feature-acceptance`, in eight parallel job partitions | `local-testcontainers` | `pull-request` |
| `local-machine` | `policy-workflows` | `local-docker-services` | `pull-request` |
| `local-machine` | `kubernetes-worker-execution` | `local-k3s-cluster` | `pull-request` |
| `local-machine` | `deployed-server-journeys` | `local-docker-services`, with the pull request's coverage-instrumented server image | `pull-request` |
| `local-machine` | `scim-protocol-compliance` | `local-testcontainers` | `pull-request` |
| `local-machine` | `vcs-provider-integration`, on five version control providers | `hosted-vcs-providers` | `nightly-if-changed` |
| `aws`, `azure`, `gcp` | `object-storage-drivers` | `bootstrapped-cloud-resources` | `weekly-if-changed` |
| `aws`, `azure`, `gcp` | `key-encryption-keys` | `bootstrapped-cloud-resources` | `weekly-if-changed` |
| `aws`, `azure`, `gcp` | `deployed-server-journeys` | `managed-cloud-platform` | `weekly-if-changed` |
| `aws`, `azure`, `gcp` | `cross-cloud-workers`, on three worker pool clouds at once | `managed-cloud-platform` | `weekly-if-changed` |
| `aws`, `azure`, `gcp` | `cloud-credential-federation`: three credential issuing paths by three worker pool clouds by three clouds deployed into | `managed-cloud-platform` | `weekly-if-changed` |
| `aws`, `azure`, `gcp` | `vcs-provider-integration`, on four version control providers | `managed-cloud-platform` | `weekly-if-changed` |

Every `weekly-if-changed` platform capability profile also runs at
`pre-release` and on `manual-dispatch`.

Three runs that exist today have no row yet: the acceptance tests on the next
PostgreSQL version, the stress run, and the test that reads the upstream
release indexes. The maintainer wants them placed under two themes kept apart
— tests of database behaviour, and tests of dependencies moving to a newer
version. Until that is designed, the job ids `postgres-next` and `stress` and
`vendors-upstream.yml` stay as they are, and the two nightly jobs are named by
their `postgres=next` and `stress=true` dimensions.

### How a run is named

```text
infraweave-lab run --hosting-environment local-machine
infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration --version-control-provider gitlab
infraweave-lab run --hosting-environment aws
infraweave-lab run --hosting-environment aws --capability-profile cross-cloud-workers --worker-pool-cloud gcp

file    test/lab/hosting-environments/<hosting-environment>/<capability-profile>.yaml
result  <run directory>/profiles/<capability-profile>/result.json
job     aws · cross-cloud-workers · worker-pool-cloud=gcp
```

`run` takes no positional name. Without `--capability-profile` it runs every
platform capability profile of the hosting environment.

### When each run starts

![Scheduling and selection](../diagrams/test/scheduling-and-selection.drawio.svg)

| Run trigger cadence | What starts | What decides the tests |
|---|---|---|
| `developer-machine` | `make test`, `infraweave-lab run` | Go's test cache and the plan, as in CI |
| `pull-request` | the gate workflow; its `Quality gate` job is the gate | Go's cache from `main`, and `infraweave-lab plan` for what the cache cannot see |
| `main-publish` | no test; the landed pull request's maps, coverage baseline and Go caches are published | — |
| `nightly-if-changed` | `vcs-provider-integration` on `local-machine` | a change to its inputs since its last pass |
| `weekly-if-changed` | the three cloud platform hosting environments side by side, each behind its own approval | a change to a platform capability profile's inputs since its last pass |
| `pre-release` | the cloud platform hosting environments, on the release commit | always |
| `manual-dispatch` | whatever is dispatched | the dispatch |

Nothing reruns unchanged code, and no schedule and no retry is an exception.

## The cloud platform hosting environments

A cloud run provisions **one** deployment of infraweave and three worker
clusters, runs every selected platform capability profile against them, and
tears down once. Each platform capability profile writes its own result and
can be dispatched alone.

![One cloud hosting environment run](../diagrams/test/managed-cloud-platform/hosting-environment-run.drawio.svg)

- **Stages.** Dex and the tunnel on the CI machine; the hosting root;
  readiness; onboarding through Dex and the public API; the worker clusters,
  up to the declared parallelism at once; the pool deployments. Teardown runs
  the stages in reverse and reads every resource back as absent.
- **Ownership.** Every resource carries the run's owner, `iw-lab-<32 hex>`,
  and the labels `io.infraweave.lab.*` (owner, hosting environment, managed
  by, workflow run, expiry). A destroy acts only on what the journal and the
  owner label both name.
- **State.** Per-run Terraform state lives in the run-state bucket under
  `runs/<owner>/`, so a cleanup can resume on another machine.
- **Bounds, enforced before anything is created.** Parallelism 3, time to live
  300 minutes, 16 vCPU, pool capacity 4, provisioning 3,600 s, readiness 1,200 s,
  cleanup 1,800 s, job timeout 330 minutes.
- **Sources.** A run's source repositories are private, one per run in the lab
  GitHub organization, cloned through the hosting environment's lab GitHub App, destroyed in
  teardown and read back as absent. GitLab on a cloud run is a group on
  gitlab.com; the GitLab container serves `local-machine` only.
- **Side by side.** Each platform hosting environment has its own lab GitHub
  App, so no webhook is shared: aws, azure and gcp run at the same time, each
  behind its own approval, and a full run lasts one job timeout. Two runs of
  the same hosting environment never overlap. Three deployments and nine
  worker clusters can exist at once, and quotas are requested for that total.
- **Where a run may start.** `main`, and branches named `cloud-run/*`, always
  behind the GitHub environment's approval. A fix to a failing cloud run is
  proved on its branch before it merges. A branch run writes no coverage
  baseline, no selection map and no commit status on `main`, and the release
  check reads runs from `main` only.
- **GitHub environments.** `object-storage-drivers`, `key-encryption-keys` and
  `managed-cloud-platform` are reviewed, each with an identity limited to what
  its tests touch. `hosted-vcs-providers` holds the provider credentials.
  `cloud-cleanup` has no reviewer and serves the reaper.
- **No Python.** The coordinator is deleted by the ticket that moves the
  capability profile files; the Go tickets port from
  `git show 6f5a18d5:<path>`.

The per-cloud shapes are drawn in
[aws](../diagrams/test/managed-cloud-platform/hosting-environment-aws.drawio.svg),
[azure](../diagrams/test/managed-cloud-platform/hosting-environment-azure.drawio.svg) and
[gcp](../diagrams/test/managed-cloud-platform/hosting-environment-gcp.drawio.svg).

### Cost safety comes first

No cloud run starts from new code until the guards exist.

![Cost safety](../diagrams/test/managed-cloud-platform/cost-safety.drawio.svg)

- **Budget alerts.** 50 USD a month on each of aws, azure and gcp, and 15 USD
  a day on aws; alerts at 50%, 80% and 100% of actual spend and 100% of
  forecast.
- **Reaper.** `infraweave-lab reap` runs every second hour from `main` in the
  `cloud-cleanup` environment. It takes a run whose workflow run has ended,
  even inside its time to live; a run started outside a workflow when its time
  to live has passed; never a run whose workflow run is active. It also removes
  a leaked per-run source repository. A webhook left leased by a dead CI
  machine is restored by a person with `infraweave-lab app restore`.
- **Preflight.** `infraweave-lab preflight` refuses a run whose bounds exceed
  the approved ones, whose prerequisites are missing (the hosting environment's lab GitHub App, the
  gitlab.com token), or whose identity is not the expected one.
- **Controls on every pull request.** `infraweave-lab controls
  managed-cloud-platform` runs the whole cloud path against a fake provider in
  the gate workflow.

### Cloud credential federation

All 27 combinations of credential issuing path, worker pool cloud and cloud
deployed into are built and proven; none is excluded. Twenty-one exist in the
product today. Six are built by this backlog: `server-assumed-cloud-role` and
`worker-assumed-cloud-role` into gcp, which reverses, for Google Cloud, the
supersession recorded under decision 0021. For worker-assumed into gcp the
customer owns the workload identity provider and the service account and names
both on the integration. `server-assumed-cloud-role` into azure is the
existing client-secret integration, as in Spacelift. Each combination is
proven twice on each cloud platform hosting environment: a run that is
granted, and a run that is refused.

This epic builds every path and proves all 27 combinations on the fakes and
the process target. The live proofs on the three cloud platform hosting
environments need the installation's cloud identities: the server's and the
launchers', one Entra owner and one Google project for the principals an
installation creates, and their cleanup. The plan's P27 task 1 builds them
([plan](plan.md#p27-reference-deployments-and-packaging), decision 0020 §
"Installation identities"), so the live proofs and the delivery record are
`DEPLOY` tickets in the milestone Reference deployments and packaging,
listed after this epic's tickets below.

![Cloud credential federation](../diagrams/test/managed-cloud-platform/cloud-credential-federation.drawio.svg)

Implementation and proof go hand in hand: a ticket that proves behaviour names
the product code that implements it or is blocked by the ticket that builds
it. If the behaviour is missing, the implementer stops and reports; no test
skips, fakes the product or asserts less.

## Change-based selection

The plan stays at feature grain. The backlog first fixes the measured defects
and then measures whether the feature coverage map earns its keep
(`selection-measurement.md` (new, in `docs/implementation/`)).

| Change | What runs |
|---|---|
| `go.mod`, `go.sum`, the `Makefile`, `.testcoverage.yml`, the selector package, the workflow that holds the `Quality gate` job, or a local action or reusable workflow it uses | everything |
| any other workflow | the workflow lint and the tests that read the workflow |
| a capability profile file | that platform capability profile |
| documentation only, or release-please's files only | the plan, the docs check on Linux and the `Quality gate` job; target three minutes |
| a file that only recorded reads match | the reading packages, on Linux |
| product or test code | what Go's cache and the plan select, as today |

- A pull request diffs from its merge base. The plan finds the landed pull
  request's own run by tree, so a pull request opened seconds after a merge
  inherits nothing from it. A merge base whose tree no run tested widens the
  diff, and the plan says so. `main` has no ruleset, so this is an ordinary
  situation.
- The plan emits the workflow's outputs and matrices itself; no workflow holds
  a literal list of platform capability profiles or a `jq` table of jobs.
  `plan.GateJobs` is the one place a gate job is registered.
- `scim-protocol-compliance` and each container image are selected through the
  plan; the reference and generated checks run only when the plan selects them.
- A scheduled run is due when an input of its platform capability profile
  changed since its last pass. The inputs are derived from the capability
  profile file, the import graph and the Terraform roots, never listed in a
  workflow.

## Container images

![Image build](../diagrams/test/image-build.drawio.svg)

- `deploy/docker-bake.hcl` declares nine targets: `server`, `server-cover`,
  `worker`, `worker-cover` and the five runner images. `docker buildx bake`
  builds them.
- `tools/infraweave-image`, over `internal/devtools/image`, does what bake
  cannot: release binaries, smoke tests, verification, manifests, the worker
  chart, runner image pins, promotion, upstream refresh and the runner
  contract check.
- The publishing workflows `server-image.yml`, `worker-artifacts.yml` and
  `runner-images.yml` keep their file names, which are part of the Sigstore
  certificate identity.
- A dispatch on `main` also publishes the `-cover` server and worker images,
  which a cloud run that collects coverage deploys. A release publishes no
  instrumented image.

### Python removal order

| Python | Removed by | Replaced by |
|---|---|---|
| the cloud coordinator, its onboarding script, their tests and batch files, `managed-cloud-workers.yml` | the ticket that moves the capability profile files | the cloud tickets, ported from `git show 6f5a18d5:<path>` |
| `build.py` and its test | the server and worker image tickets | `infraweave-image bake`, `binaries`, `smoke`, `verify`, `manifest`, `chart` |
| `imagectl.py` and `tools/runnerimages/*` | the runner image tickets | `infraweave-image runner …` and `pull-request` |
| `verify-ansible.py` | the runner contract ticket | `infraweave-image runner contract` |
| pip-installed `scim2-cli` and Dependabot's `pip` block | the SCIM selection ticket | a container pinned by digest |
| `seed.sh` and the module download script (shell) | the last image tickets | `infraweave-lab seed-repository`, `tools/gomoddownload` |

What stays is an explicit allowlist, guarded by a unit test: the Ansible
runner image's contents, the Pulumi image's contract script, recorded Ansible
fixtures and `docs/research/`.

## Decisions this plan changes

Each row is an amendment the first tickets of the backlog write into decision
0016 in place.

| Earlier | Now | Decided by |
|---|---|---|
| A "suite" is one YAML file; "platform" is what the tool provisions (D-J) | platform hosting environment, platform capability profile, provisioned test infrastructure; "platform" is the infraweave under test | maintainer |
| `workers-<cloud>` and `federation-<cloud>` are separate runs with their own deployments | platform capability profiles that share one deployment per run | maintainer |
| `objectstore-cloud` and `kek-cloud` run outside any host cloud | platform capability profiles under each cloud platform hosting environment | maintainer |
| `google` | `gcp`, the shipped product and the served API included; recorded as a deviation | maintainer |
| Server-assumed and worker-assumed credentials into Google Cloud are superseded (decision 0021) | built and proven; for worker-assumed the customer owns the trust. Server-assumed into Azure is the existing client-secret integration | maintainer |
| The Python coordinator stays until the first live cloud run | deleted with the rename | maintainer |
| All image tooling in Go | `docker buildx bake` and a small Go tool | maintainer |
| "Python only baked into images" (D22) | an explicit allowlist, guarded | maintainer |
| Cloud runs start from `main` only | `main` and `cloud-run/*`, behind approval | maintainer |
| One lab GitHub App, so cloud runs one after another | one lab GitHub App per platform hosting environment; the clouds run side by side, each behind its own approval | maintainer |
| "Scenario" names both a YAML file and a Gherkin block | platform capability profile, and gherkin feature scenario | maintainer |
| GitHub environments `objectstore-cloud`, `kek-cloud`, `workers-cloud`, `vcs-lab` | `object-storage-drivers`, `key-encryption-keys`, `managed-cloud-platform`, `hosted-vcs-providers`; `cloud-cleanup` is new | maintainer |
| The ruleset requires an up-to-date branch and blocks a merge on a failed check (D-A, D-L) | The policy stands: merge only on a green `Quality gate`, fix a red `main` first. `main` has no ruleset, so GitHub does not enforce it, and no ticket relies on enforcement or restores a ruleset | maintainer |
| Four migration tickets, one pull request each (D-S) | small tickets, one pull request each, written for hand-over | maintainer |
| The Windows and macOS unit jobs run the same packages as Linux (D-O) | unchanged for code; a change that only recorded reads match runs the reading packages on Linux | plan ruling |
| Coverage, the maps and `fips-only` run on every pull request (D6, D-M, D-K) | skipped when a run records nothing; the docs check always runs; repository-wide assertions leave the unit jobs | plan ruling |
| The SCIM run has its own workflow and path filter | a gate job selected by the plan | plan ruling |

Unchanged: test dependency kinds by prefix; one tool for every acceptance run;
nothing reruns unchanged code; no merge queue; the coverage gate at 95% in
total and 90% per package on `main`'s baseline; cloud runs when changed, behind
approval; the done rule; four version control providers on every cloud
platform hosting environment.

"Plan ruling" rows were settled while the tickets were drafted and are the
maintainer's to overturn.

## Backlog

The backlog is 129 tickets in 8 epics, one pull request each. A ticket's ID is the first word of its GitHub issue title (`[CLOUD-07] …`); issues carry the full text: outcome, files to read first, the exact changes, what is out of scope, acceptance criteria each with its proof, blockers as native GitHub dependencies, and a suggested implementer.

| Epic | Delivery gate | Priority | Tickets |
|---|---|---|---|
| Name every test run by its hosting environment and capability profile | Test taxonomy in code | P0 | 16 |
| Keep today's runs green while the harness is rebuilt | Test taxonomy in code | P0 | 4 |
| Run each test once, and only when the change affects it | Tests run once on affected code | P1 | 12 |
| Build every image from one bake file with a small Go tool | Images from one bake file | P1 | 13 |
| Make it impossible for a cloud run to leave a bill | Cloud cost safety | P0 | 14 |
| Prove infraweave on aws, azure and gcp from one Go entry point | Cloud hosting environments | P1 | 44 |
| Give runs cloud credentials on every path, from every worker pool cloud, into every cloud | Cloud credential federation | P1 | 11 |
| Make the test documentation and diagrams match the code | Test documentation matches the code | P1 | 5 |

### Order

A ticket is ready when every ticket it is blocked by is merged; issue numbers and epic order do not decide readiness. In outline: the taxonomy record and the vocabulary check; today's runs made green; the renames, each leaving `main` green; selection; images; cost safety, which is mostly Terraform and runs beside the others; the cloud run on a fake provider, then live on aws, azure and gcp; federation; and the documentation pass that closes each epic.

Ready at the start: `TAXONOMY-01a`, `SAFETY-01`, `STABILISE-01`, `STABILISE-02`, `STABILISE-03`, `TOOLING-01`, `IMAGES-11b`, `CLOUD-28`, `FEDERATION-09`.

### Delivery gates

| Delivery gate | Exit conditions |
|---|---|
| Test taxonomy in code | Every test run is named by its platform hosting environment and platform capability profile in files, flags, workflows, records and docs; the vocabulary guard runs in `make docs-check`; the hosted version control provider run is green on every provider. |
| Tests run once on affected code | A pull request runs only what its diff from the merge base affects; a documentation-only change runs the plan, the docs check and the gate; every CI matrix is generated from the capability profile files; the feature-map decision is recorded with its measurement. |
| Images from one bake file | Every image is built by `docker buildx bake -f deploy/docker-bake.hcl` through `tools/infraweave-image`; no Python remains outside the allowlist; the allowlist guard runs in the gate. |
| Cloud cost safety | Budget alerts exist on the three lab accounts, the reaper runs every two hours with identities of its own, and preflight enforces every bound, before any cloud run starts from new code. |
| Cloud hosting environments | `infraweave-lab run --hosting-environment aws`, `azure` and `gcp` have each passed live with every platform capability profile reporting its own result, cleanup read back as absent and coverage collected, on the weekly-if-changed cadence, each hosting environment behind its own approval and the three side by side. |
| Cloud credential federation | All 27 combinations of credential issuing path, worker pool cloud and run-deploys-into cloud have a product path and a granting and a refusing proof on the fakes and the process target; their live proofs and the delivery record belong to the milestone Reference deployments and packaging. |
| Test documentation matches the code | `docs/testing`, the tool design document, the diagrams, the definition of done and the repository layout describe the tree as it is, in the taxonomy's words, and the vocabulary guard has no pending list. |

### Name every test run by its hosting environment and capability profile

The words the test tooling uses mean one thing each, everywhere: in `GLOSSARY.md` and decision 0016, in the capability profile files, in `infraweave-lab`'s flags and packages, in Terraform root names, Gherkin tags, workflow and job names, recorded keys and artifacts. A run is selected with `infraweave-lab run --hosting-environment <environment> --capability-profile <scenario>` and its files live at `test/lab/hosting-environments/<environment>/<scenario>.yaml`. A docs check fails on a retired word.

- **TAXONOMY-01a — Record the test taxonomy in GLOSSARY.md, decision 0016's decision table and docs/testing/README.md.** `GLOSSARY.md` defines the test vocabulary, decision 0016's decision table and "Test kinds" section use it, and `docs/testing/README.md` carries the catalogue of platform capability profiles and a today-to-target name table that later tickets shrink. No code changes.
  Blocked by: nothing. Suggested implementer: opus.
- **TAXONOMY-01b — Sweep the remaining sections of decision 0016 to the taxonomy.** Every section of decision 0016 uses the taxonomy's terms and target names, so the vocabulary guard (TAXONOMY-02) scans the decision with no pending entry.
  Blocked by: TAXONOMY-01a. Suggested implementer: opus.
- **TAXONOMY-02 — Guard the test vocabulary with a docs check.** `make docs-check` fails on a banned bare word or a retired term in the test documentation, the capability profile files, the workflows, the Makefile and `infraweave-lab`'s own comments and strings. Files not yet renamed sit in a pending list in code; an entry that no longer matches anything is itself a failure, so the list only shrinks.
  Blocked by: TAXONOMY-01a. Suggested implementer: opus.
- **TAXONOMY-10 — Use the gcp identifier in code, capability profile files and workflows.** `infraweave-lab`, the capability profile files, the workflow matrices and `docs/testing` name the cloud `gcp`. `google` remains only in Terraform (provider, resources, directories and identifiers until CLOUD-27a and CLOUD-27b), in the shipped product until TAXONOMY-13a, TAXONOMY-13b and CLOUD-27b, and in the Python coordinator until TAXONOMY-03 deletes it.
  Blocked by: TAXONOMY-02. Suggested implementer: sonnet.
- **TAXONOMY-03 — Move the capability profile files under test/lab/hosting-environments, rename their schema keys, and select runs by --hosting-environment and --capability-profile.** The catalogue is `test/lab/hosting-environments/<hosting-environment>/<capability-profile>.yaml`, read by `test/lab/capabilityprofile`. `infraweave-lab run`, `up` and `capability-profile list|show` select by `--hosting-environment` and `--capability-profile`; the eight pull-request files are one `product-feature-acceptance` selected with `--parallel-job-partition`. `test/lab/suites`, `test/lab/suite`, `run <suite>`, `up <suite>`, `suite list` and `suite show` no longer exist.
  Blocked by: TAXONOMY-02, TAXONOMY-10. Suggested implementer: opus.
- **TAXONOMY-05a — Rename the provisioned test infrastructure values, type and flag.** Capability profile files, the tool and the records name what `infraweave-lab` stands up `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers` or `managed-cloud-platform`. The Go type is `capabilityprofile.Infrastructure`, the flag `--provisioned-test-infrastructure`. Go package directories are unchanged (TAXONOMY-05b).
  Blocked by: TAXONOMY-03. Suggested implementer: sonnet.
- **TAXONOMY-05b — Rename infraweave-lab's packages to their infrastructure names.** The packages under `internal/devtools/lab` are named for the taxonomy; no package is called `platform`, `scenario`, `dockerservices`, `kubecluster` or `vcsplatform`.
  Blocked by: TAXONOMY-05a. Suggested implementer: sonnet.
- **TAXONOMY-06 — Rename the local Terraform roots to their infrastructure names.** `test/terraform/local-docker-services` and `test/terraform/hosted-vcs-providers/<version-control-provider>` replace `test/terraform/dockerservices` and `test/terraform/vcs/<dir>`; the Makefile's validation targets are named for what they validate.
  Blocked by: TAXONOMY-05b. Suggested implementer: sonnet.
- **TAXONOMY-07 — Rename the Gherkin placement tags, the placement file and the version control provider IDs.** The placement file is `test/lab/hosting-environments/gherkin-placement.yaml` with keys named for what they hold; a capability profile's placement tag is its own name; a provider tag is `@version-control-provider:<provider>`; the provider ID `bitbucket-dc` is `bitbucket-data-center`.
  Blocked by: TAXONOMY-06. Suggested implementer: opus.
- **TAXONOMY-09 — Name live-service tests TestE2E and fail them on a missing prerequisite.** Every go test function that needs a live service is `TestE2E…` and fails, naming what is missing, when a prerequisite is absent. `go-acceptance-packages` (`-run '^TestAcc'`) no longer lists them as skipped. The version control providers' contract tests no longer carry "Lab" in their names.
  Blocked by: TAXONOMY-07. Suggested implementer: sonnet.
- **TAXONOMY-11 — Rename the plan, selection map, coverage baseline, record and artifact keys.** No JSON key, baseline entry, artifact name or coverage directory that `infraweave-lab` reads or writes says suite, partition, native or lab. This PR lands more cheaply after SELECTION-05 (which deletes the workflows' jq blocks) but does not depend on it.
  Blocked by: TAXONOMY-07. Suggested implementer: opus.
- **TAXONOMY-08a — Rename workflows, jobs and the version control provider environment to the taxonomy.** Every test job is named `<hosting-environment> · <capability-profile>[ · <dimension>=<value>]`; workflow files and the version control provider environment carry taxonomy names. The job named `Quality gate` and the file `quality-gate.yml` are unchanged, and so are the three publishing workflow files.
  Blocked by: TAXONOMY-11. Suggested implementer: opus. Needs the maintainer.
- **TAXONOMY-08b — Rename the cloud GitHub environments and admit main and cloud-run branches in the clouds' trust.** The GitHub environments that gate cloud runs are `object-storage-drivers`, `key-encryption-keys` and `managed-cloud-platform`. Each cloud's trust admits a job in those environments that runs from `main` or from a branch named `cloud-run/*`, and from nowhere else, always behind the environment's approval. Google Cloud's trust for the managed cloud platform names the workflow file `cloud-hosting-environments.yml`, not the deleted `managed-cloud-workers.yml`. The reaper's environment `cloud-cleanup` admits `main` only.
  Blocked by: TAXONOMY-03, TAXONOMY-08a, CLOUD-27a. Suggested implementer: opus. Needs the maintainer.
- **TAXONOMY-13a — Name the Google Cloud worker identity GCP_SERVICE_ACCOUNT in the served API.** A worker pool whose workers take their identity from a Google Cloud host declares `identity.provider: GCP_SERVICE_ACCOUNT` — in the REST API, the worker protocol, the `WorkerPool` custom resource and the chart's values schema, the database, and the Go constants. `GOOGLE_SERVICE_ACCOUNT` is refused like any unknown provider; there is no alias. The deviations register records the name.
  Blocked by: TAXONOMY-10. Suggested implementer: sonnet.
- **TAXONOMY-13b — Name Google Cloud gcp in product Go identifiers, fakes and feature files.** No Go identifier, file name, fake's platform value, step placeholder or test name in product or acceptance code calls the cloud `Google` or `google`. The word remains only in vendor-fixed strings, in Spacelift's sign-in enum values, in third-party recorded documents, and in prose as the product name "Google Cloud". The vocabulary guard holds product code to that.
  Blocked by: TAXONOMY-13a. Suggested implementer: sonnet.
- **TAXONOMY-12a — Add the quoted-code list and split the pending entries by tree.** Strings that mirror real code (the `iw-lab-` owner prefix, `io.infraweave.lab.*` labels, `infraweave-workers-lab-rg`, `$(LAB)`, `Lab.<Field>`, `test/acceptance/out/lab`, the `Google 8.8.8.8` resolver label and Terraform `google_*` types) keep their spelling through one exact, closed list whose stale forms are reported; the tree-wide pending entries split per package, root file or second-level directory.
  Blocked by: none. Suggested implementer: opus.
- **TAXONOMY-12b — Reword managedcloudplatform.** `internal/devtools/lab/managedcloudplatform` passes the vocabulary guard with its pending entries deleted.
  Blocked by: TAXONOMY-12a. Suggested implementer: sonnet.
- **TAXONOMY-12c — Reword the infrastructure drivers and relying parties.** The lab's VCS, relying-party, onboarding, local-service, cloud-resource and deployed-server packages pass the guard with their pending entries deleted.
  Blocked by: TAXONOMY-12a. Suggested implementer: opus.
- **TAXONOMY-12d — Reword plan, selection, run and CI rules.** The lab's planning, selection, run, CI-rule and evidence packages pass the guard with their pending entries deleted.
  Blocked by: TAXONOMY-12a. Suggested implementer: opus.
- **TAXONOMY-12e — Reword the command root and the remaining packages.** The lab's root files and its reap, journal, terraform, bootstrap, kube, tunnel, pki, password and ciidentity packages pass the guard with their pending entries deleted.
  Blocked by: TAXONOMY-12a. Suggested implementer: sonnet.
- **TAXONOMY-12f — Reword test/lab.** `test/lab` passes the guard with its pending entries deleted.
  Blocked by: TAXONOMY-12a. Suggested implementer: sonnet.
- **TAXONOMY-12g — Reword test/terraform.** `test/terraform` passes the guard with its pending entries deleted.
  Blocked by: TAXONOMY-12a. Suggested implementer: sonnet.
- **TAXONOMY-12h — Reword Makefile and tools.** The Makefile and `tools/infraweave-lab` pass the guard with their pending entries deleted.
  Blocked by: TAXONOMY-12a. Suggested implementer: sonnet.
- **TAXONOMY-12i — Scan and reword the diagrams.** The vocabulary guard reads each `docs/diagrams/test` diagram's labels as they render, and every diagram passes with no exemption.
  Blocked by: TAXONOMY-12a. Suggested implementer: opus.
- **TAXONOMY-12 — Delete the vocabulary guard's pending list.** `vocabularyPending` and its machinery are gone: every scanned file passes the vocabulary guard with no exception, and a new violation cannot be parked.
  Blocked by: TAXONOMY-12a, TAXONOMY-12b, TAXONOMY-12c, TAXONOMY-12d, TAXONOMY-12e, TAXONOMY-12f, TAXONOMY-12g, TAXONOMY-12h, TAXONOMY-12i. Suggested implementer: sonnet.

### Keep today's runs green while the harness is rebuilt

The runs that exist today pass and their records are true before anything is rebuilt on them: the hosted version control provider run is green on every provider, package and workflow documentation says what the code does, and every unit test can replay from Go's test cache. One tooling follow-up (actionlint in `go.mod`) waits on an upstream release.

- **STABILISE-01 — Fix the GitLab leg of the hosted version control provider run.** A `vcs-lab.yml` run on `main` has the `vcs-lab gitlab` job green, including the step "Remove what an interrupted run left", twice in a row.
  Blocked by: nothing. Suggested implementer: opus. Needs the maintainer.
- **STABILISE-02 — Correct stale package and workflow documentation.** `internal/devtools/lab/doc.go`, the `--config` help text, the header of `quality-gate.yml` and `docs/testing/vcs-provider-integration.md` state what the code does today.
  Blocked by: nothing. Suggested implementer: haiku.
- **STABILISE-03 — Let every unit test replay from Go's test cache.** No test changes into a temporary directory, so `go test` replays `internal/agent/backend` from the cache, and lint refuses a new `Chdir` in test code.
  Blocked by: nothing. Suggested implementer: sonnet.
- **TOOLING-01 — Move actionlint into go.mod once a release builds against yaml v4.0.0.** actionlint is a tool dependency in `go.mod` and runs as `go tool actionlint`; the Makefile's version pin and the dependency-refresh step that moves it are gone.
  Blocked by: nothing. Suggested implementer: haiku.

### Run each test once, and only when the change affects it

A pull request runs what its own diff affects and nothing else. The plan diffs from the merge base only, the run-everything list is as narrow as the evidence allows, a documentation-only or release-only change runs the plan, the docs check and the gate, every workflow reads one plan output instead of re-deriving selection in `jq`, every CI matrix is generated from the capability profile files, and scheduled runs decide "changed since the last pass" from those same files. The feature-grain coverage map is measured, and the maintainer decides from the numbers whether it stays.

- **SELECTION-02 — Diff a pull request from its merge base only.** A pull request's plan diffs from its merge base whenever a pull-request run recorded the merge base's tree, whether or not the publish workflow has finished: the plan finds the landed pull request's own run by tree. A CHANGELOG-only pull request opened seconds after a merge selects nothing the merged commit touched. Only a merge base whose tree no run ever tested still widens the diff, and the plan says so in words. `main` is unprotected, so such a merge base is an ordinary situation and not a bypass; the plan handles it with no help from GitHub.
  Blocked by: TAXONOMY-08a. Suggested implementer: opus.
- **SELECTION-05 — Emit workflow outputs from the plan and delete the jq blocks.** `infraweave-lab plan --read plan.json --format github-output` writes every output the gate workflow's jobs read, and `--format github-summary` writes the plan's summary table. The `plan` step holds no `jq`, the literal list of capability profiles on line 134 moves into Go, and the `gate` job decides from one generated expression instead of a `jq` table.
  Blocked by: TAXONOMY-08a, SELECTION-02. Suggested implementer: sonnet.
- **SELECTION-06 — Generate CI matrices from the capability profile files.** Every matrix of capability profiles, parallel job partitions and version control providers in a workflow is printed by `infraweave-lab` from the capability profile files; no workflow names one in a literal list. One go test function, `ci.TestUnitWorkflowsRunTheCatalogue`, checks the workflows against the catalogue by structure, and the five `*_ci_test.go` files leave the package that holds the features' test binary.
  Blocked by: SELECTION-05. Suggested implementer: opus.
- **SELECTION-09 — Derive scheduled-run change detection from the capability profile file.** `infraweave-lab changed --hosting-environment <name> --capability-profile <name>` decides whether a scheduled run is due from the capability profile file, the import graph and what `main` recorded, not from package and path lists written into a workflow. The vcs workflow uses it. The derivation covers every hosting environment, the three clouds included, so `cloud-hosting-environments.yml` (CLOUD-17a, CLOUD-17b, CLOUD-22b) calls the same command and lists no input by hand.
  Blocked by: SELECTION-06, CLOUD-01. Suggested implementer: opus.
- **SELECTION-03a — Keep every test binary's recorded reads in the read map.** `reads.json` keeps, for every package, what each recording job last recorded: a job whose tests replayed from Go's cache, or did not run, no longer erases the package's reads, and the files that step code reads while gherkin feature scenarios run are recorded too. The read map then names every repository file a test opens, which SELECTION-03b and SELECTION-04 rely on.
  Blocked by: SELECTION-06. Suggested implementer: opus.
- **SELECTION-07 — Select scim-protocol-compliance through the plan and run scim2-cli from a pinned container.** The capability profile `scim-protocol-compliance` (today `scim-compliance`) is a job of the gate workflow, selected by the plan like any feature: when the packages its feature covers, its steps or its feature file change. scim2-cli runs from an image pinned by digest in `test/deps/images.go`. The SCIM workflow, its `paths:` filter, `pip`, Dependabot's `pip` block and `test/scim-compliance/` are gone.
  Blocked by: SELECTION-03a, SELECTION-06. Suggested implementer: sonnet.
- **SELECTION-01 — Measure what the feature coverage map selects on product changes.** `infraweave-lab plan measure` replays the last 30 product commits of `main` against the current import graph and one recorded set of maps, and the resulting table is committed as `selection-measurement.md` (new, in `docs/implementation/`). The table says, per commit, how many features and capability profiles the plan selects out of all of them, at feature grain and at parallel-job-partition grain, and states whether the feature coverage map passes the threshold below.
  Blocked by: TAXONOMY-03, TAXONOMY-07. Suggested implementer: sonnet.
- **SELECTION-03b — Narrow the run-everything list.** A change runs everything only when it touches `go.mod`, `go.sum`, the `Makefile`, `.testcoverage.yml`, the selector package, the workflow that holds the `Quality gate` job, or a local action or reusable workflow that workflow uses. Any other workflow selects the workflow lint and the tests that read it; a capability profile file selects its own capability profile.
  Blocked by: SELECTION-02, SELECTION-03a, SELECTION-06. Suggested implementer: opus.
- **SELECTION-10 — Run the reference and generated checks only when the plan selects them.** The jobs `Spacelift reference up to date` (`make verify-reference`) and `Generated code up to date` (`make verify-generate`) run only when the plan selects them: when a file they read or write, or a package their generators link, changes. On other pull requests they are skipped and the gate accepts the skip.
  Blocked by: SELECTION-03b. Suggested implementer: sonnet.
- **SELECTION-04 — Run only the docs check for documentation-only and release-only changes.** A pull request that changes only documentation, or only release-please's files, runs three jobs: `plan`, `Docs check` and `Quality gate`. This follows from the existing rule that a file selects what reads it, not from a path filter: the repository-wide assertions over documentation and names live in one package that only the docs check runs, the docs check runs on every pull request on Linux, and jobs with nothing to do are skipped with the plan's leave. The diagram `docs/diagrams/test/artifact-versions.drawio` shows, for each artifact kind, the action, the workflow and the version or pin that results; release-please writes no chart file, because publishing stamps the chart's version when it packages it.
  Blocked by: SELECTION-03b, SELECTION-10. Suggested implementer: opus. Needs the maintainer.
- **SELECTION-08 — Select each container image through the plan.** The plan's images section has one entry per image a gate job builds — `server`, `worker` and each runner image (`runner-terraform`, `runner-opentofu`, `runner-pulumi`, `runner-ansible`, `runner-test-support` today) — selected when that image's own inputs change. A pull request builds only the selected images, and the plan prints the runner image matrix itself. Publishing on `main` is unchanged.
  Blocked by: SELECTION-04, IMAGES-03, IMAGES-05, IMAGES-07. Suggested implementer: opus.
- **SELECTION-11 — Measure the Go cache transfer time and stop restoring the whole cache in jobs that only build a tool.** The timing summary of every run lists, per job, the seconds spent restoring the Go cache, downloading modules, running tests and packing the cache. Jobs that only build `infraweave-lab` or another tool restore a small tool cache instead of the whole one. A documentation-only pull request's run finishes in ≤ 3 minutes, shown on three consecutive runs. The table for the unit jobs is committed with a recommendation, and the unit jobs themselves are not changed here.
  Blocked by: SELECTION-04. Suggested implementer: sonnet. Needs the maintainer.

### Build every image from one bake file with a small Go tool

`deploy/docker-bake.hcl` declares the server, worker and runner images, with `-cover` variants of the server and worker. `tools/infraweave-image` (over `internal/devtools/image`) does what bake cannot: release binaries, pins, recipes, smoke tests, registry verification, manifests, the chart, promotion and the upstream refresh. `build.py`, `imagectl.py` and `tools/runnerimages/*` are deleted, each by the ticket that replaces it, and a guard fails the gate when Python appears outside the allowlist.

- **IMAGES-01 — Declare the server and worker images in deploy/docker-bake.hcl and build them with tools/infraweave-image.** `deploy/docker-bake.hcl` declares `server`, `server-cover`, `worker` and `worker-cover`, and `infraweave-image bake` is the only thing that builds them in the quality gate and in both publishing workflows. `build.py` no longer has a `build` subcommand.
  Blocked by: TAXONOMY-08a. Suggested implementer: opus. Needs the maintainer.
- **IMAGES-02 — Build the release binaries without Python.** `infraweave-image binaries` writes `infraweave-linux-amd64`, `infraweave-linux-arm64` and `SHA256SUMS` with the bytes `build.py binaries` writes at the same commit, and with `--cover` writes the coverage-instrumented build the `-cover` bake targets take. `build.py` no longer has a `binaries` subcommand.
  Blocked by: IMAGES-01. Suggested implementer: sonnet.
- **IMAGES-04 — Package the worker Helm chart from the Go tool.** `infraweave-image chart` writes `infraweave-workers-<version>.tgz` with `controller.image` pinned to a digest, as `build.py chart` does; `build.py` no longer has `chart` or `pin_values`. `helm push`, `helm lint` and `helm template` stay direct `helm` calls in the workflows.
  Blocked by: IMAGES-02. Suggested implementer: sonnet.
- **IMAGES-03 — Smoke-test, verify and describe the server and worker images in Go; delete build.py.** `infraweave-image smoke`, `verify` and `manifest` replace the last `build.py` subcommands; `deploy/infraweave-image/build.py` and `test_build.py` are deleted; `server-image.json` and `worker-artifacts.json` keep their bytes.
  Blocked by: IMAGES-02, IMAGES-04. Suggested implementer: opus. Needs the maintainer.
- **IMAGES-05 — Build the deployed-server-journeys platform capability profile's server image from the bake file.** The `deployed-server-journeys` platform capability profile runs the image the bake file's `server-cover` target declares, built by the same `image.Binaries` and `image.Bake` the release uses; `infraweave-lab`'s private `go build` and `docker build` command lines are gone, and `GOCOVERDIR` is set in one place, the image.
  Blocked by: IMAGES-02. Suggested implementer: sonnet.
- **IMAGES-06 — Declare the runner images in the bake file and generate their pins in Go.** The five runner images are bake targets; the quality gate builds them through `infraweave-image bake`, and `make generate`, the plan job's image matrix and the revision check run Go. The recipe hash, the rendered Dockerfiles and `internal/platform/runnerimages/images.gen.go` do not change by one byte, so no image is republished. `imagectl.py` itself stays until IMAGES-07, because it is a recipe input and three Python files still import it (0.5, 0.6).
  Blocked by: IMAGES-01, SELECTION-05. Suggested implementer: opus.
- **IMAGES-08 — Refresh upstream runner tool versions and open the App's pull requests in Go.** `infraweave-image runner refresh` replaces `tools/runnerimages/refresh.py`, and `infraweave-image pull-request` replaces `tools/runnerimages/pr.sh`; both files and their tests `test_refresh.py` and `test_pr.py` are deleted. (`accept_promotion.py` moves in IMAGES-07, with the promotion it drives.)
  Blocked by: IMAGES-06. Suggested implementer: opus. Needs the maintainer.
- **IMAGES-09 — Drive the runner image contract tests from Go and port the Ansible record checks.** `infraweave-image runner contract KIND REFERENCE` starts each runner image's in-image contract scripts and checks the Ansible callback's JSONL record in Go; the `images` job of the quality gate and `runner-images.yml` run it on the image they have just built. It is a command of the image tool, as `smoke` is for the server and worker images, and no go test function: a check whose input is an image another step built has nothing to run on anywhere else, and a go test function that skips there is not allowed. `deploy/images/tests/verify-ansible.py` is deleted, `tests/ansible.sh` no longer starts Python, and `imagectl.py` loses `smoke`. The scripts under `deploy/images/tests/` and `deploy/images/contract.sh` stay shell, run inside the image.
  Blocked by: IMAGES-06. Suggested implementer: opus. Needs the maintainer.
- **IMAGES-07 — Build, record, verify and promote runner images in Go; delete imagectl.py.** `runner-images.yml` builds each runner image with `infraweave-image bake --push`, and records, verifies, canaries and promotes with `infraweave-image runner record | lock-reusable | verify-candidate | accept-promotion | promote`. `deploy/images/imagectl.py`, `tools/runnerimages/accept_promotion.py` and `tools/runnerimages/test_catalog.py` are deleted, so `tools/runnerimages/` no longer exists. The recipe stops hashing `imagectl.py` and starts hashing the bake file's runner blocks; `versions.json`'s `revision` advances by one, once.
  Blocked by: IMAGES-03, IMAGES-06, IMAGES-08, IMAGES-09. Suggested implementer: opus. Needs the maintainer.
- **IMAGES-10 — Guard the Python allowlist.** A unit test fails the `Quality gate` job when a tracked file is Python, is a `requirements*.txt` or `requirements*.in`, or starts Python or pip, outside an explicit allowlist; and fails when an allowlist entry no longer matches anything, so a ticket that removes the last use must remove its entry.
  Blocked by: IMAGES-03, IMAGES-07, IMAGES-08, IMAGES-09, TAXONOMY-03. Suggested implementer: sonnet. Needs the maintainer.
- **IMAGES-11a — Port seed.sh to Go in the hosted-vcs-providers package.** The fixed history each `hosted-vcs-providers` repository starts with is pushed by `infraweave-lab seed-repository`, implemented in `internal/devtools/lab/hostedvcsproviders`; `test/terraform/hosted-vcs-providers/seed.sh` is deleted. The commits keep the hashes `internal/vcs/labrepo` names.
  Blocked by: TAXONOMY-05b, TAXONOMY-06, TAXONOMY-08a. Suggested implementer: opus. Needs the maintainer.
- **IMAGES-11b — Port the Go module download script to Go.** `make mod-download` runs `go run ./tools/gomoddownload`, whose logic is in the existing package `internal/devtools/gomoddownload`; the shell script under `.github/actions/go-mod-download` is deleted. Attempts, delays, annotations and exit status are unchanged.
  Blocked by: nothing. Suggested implementer: haiku.
- **IMAGES-12 — Publish the -cover server and worker images through a callable preview publication and hand them on in images.json.** A publication of `server-image.yml` or `worker-artifacts.yml` without a release version — a dispatch, or a call from another workflow of this repository for the commit that workflow runs on — also builds, pushes, smoke-tests, verifies and signs the bake target `server-cover` or `worker-cover` as a second tag of the same repository (`ghcr.io/weaveplatform/infraweave:<version>-cover`, `ghcr.io/weaveplatform/infraweave-worker:<version>-cover`), uploads `images.json` (0.4) beside the contract in the run's artifact, and returns the references as workflow outputs. It runs on `main` and on `cloud-run/*` branches. A cloud hosting environment that collects coverage (CLOUD-21a, CLOUD-21b, CLOUD-21c, CLOUD-21d, CLOUD-21e) deploys those references; CLOUD-22b's workflow makes the call. A release publishes no instrumented image and only from `main`, and the contracts a `main` publication writes keep their bytes.
  Blocked by: IMAGES-03, IMAGES-05. Suggested implementer: opus. Needs the maintainer.

### Make it impossible for a cloud run to leave a bill

Before any cloud run starts from new code, three independent guards exist. Budget alerts on the aws, azure and gcp lab accounts tell the maintainer when spend passes a threshold. A reaper with an identity of its own on each cloud runs every two hours, destroys what an ended run left behind and reads each cloud back. Preflight refuses a run that asks for more than its hosting environment's bounds, and a run that grows past them fails and cleans up.

- **SAFETY-01 — Alert on the aws lab account's spend with a budget root.** The aws lab account has a monthly and a daily cost budget that e-mail the maintainer at fixed thresholds, applied by `infraweave-lab bootstrap budget-alerts/aws`, and `infraweave-lab bootstrap --check` reports any one-time root whose state is missing, so an unapplied budget root is visible.
  Blocked by: nothing. Suggested implementer: sonnet. Needs the maintainer.
- **SAFETY-02 — Alert on the azure lab subscription's spend with a budget root.** The azure lab subscription has a monthly budget that e-mails the maintainer at 50, 80 and 100 percent of actual spend and at 100 percent of forecast spend.
  Blocked by: SAFETY-01. Suggested implementer: haiku. Needs the maintainer.
- **SAFETY-03 — Alert on the gcp lab project's spend with a budget root.** The gcp lab project has a monthly budget on its billing account, filtered to the project, that e-mails the maintainer at 50, 80 and 100 percent of actual spend and at 100 percent of forecast spend.
  Blocked by: SAFETY-01. Suggested implementer: haiku. Needs the maintainer.
- **SAFETY-04 — Create the aws reaper identity limited to lab-tagged resources.** A role in the aws lab account, `infraweave-lab-reaper`, can be assumed only by a job of this repository in the `cloud-cleanup` environment, can read the lab account's inventory, can delete only resources that carry `io.infraweave.lab.owner` (plus the few actions AWS cannot condition on a tag, each scoped another way), and can assume the run-state role to read and delete run state under `runs/`. Its ARN, region, identifiers and the run-state role's ARN are secrets of `cloud-cleanup`.
  Blocked by: CLOUD-08a, CLOUD-09a. Suggested implementer: opus. Needs the maintainer.
- **SAFETY-05 — Create the azure reaper identity limited to the lab resource groups.** A user-assigned identity, `infraweave-lab-reaper`, that only a job in the `cloud-cleanup` environment can sign in as, reads the lab subscription and can delete only inside the resource groups that hold run resources and the record sets of the lab DNS zone. Its client, tenant and subscription IDs and its identifiers are secrets of `cloud-cleanup`.
  Blocked by: CLOUD-08a, TAXONOMY-08b. Suggested implementer: sonnet. Needs the maintainer.
- **SAFETY-06 — Create the gcp reaper identity limited to the lab project's run resources.** A service account, `infraweave-lab-reaper`, that only the workflow `.github/workflows/cloud-resource-reaper.yml` on `main` in the `cloud-cleanup` environment can impersonate, reads the lab project and can delete only the resource types a run creates, excluding the one-time roots' keys, bucket and identities wherever IAM can express the exclusion. Its provider, account and identifiers are secrets of `cloud-cleanup`.
  Blocked by: CLOUD-08a, TAXONOMY-08b. Suggested implementer: opus. Needs the maintainer.
- **SAFETY-07a — Add infraweave-lab reap on the fake provider.** `infraweave-lab reap` finds every lab run that left resources or run state on any cloud, never touches a run whose workflow run is still active, takes a run whose workflow run has ended even inside its TTL, takes a run started outside a workflow once its TTL has passed, destroys what it takes through the remote Terraform state and then by direct deletion, reads every cloud back, writes `reap.json` and `result.json`, and exits non-zero when anything remains. It is proved entirely on the fake provider.
  Blocked by: CLOUD-03, CLOUD-09b, CLOUD-13. Suggested implementer: opus.
- **SAFETY-07b — Delete orphaned aws lab resources directly in infraweave-lab reap.** The aws adapter implements `provider.Reaper`: it lists every resource carrying the owner label for any owner, and deletes each kind a run creates with a fixed command in a fixed order, so `reap` removes aws leftovers that no Terraform state covers.
  Blocked by: SAFETY-07a, CLOUD-04. Suggested implementer: sonnet.
- **SAFETY-07c — Delete orphaned azure lab resources directly in infraweave-lab reap.** The azure adapter implements `provider.Reaper`: it lists every resource and resource group tagged with the owner label, deletes owned resource groups whole, then the remaining tagged resources by type order, then the owner's record sets in the lab zone.
  Blocked by: SAFETY-07a, CLOUD-05. Suggested implementer: sonnet.
- **SAFETY-07d — Delete orphaned gcp lab resources directly in infraweave-lab reap.** The gcp adapter implements `provider.Reaper`: it lists every resource labelled with the owner label, attributes the kinds Google cannot label through the remote journal or the owner-derived name, and deletes each kind a run creates in dependency order.
  Blocked by: SAFETY-07a, CLOUD-06. Suggested implementer: sonnet.
- **SAFETY-11 — Reap a leaked per-run source repository in the lab organization.** `infraweave-lab reap` also finds, in the lab GitHub organization, every repository named for a run (`infraweave-lab-<owner>-sources`), applies to it the timing rule it applies to cloud resources (never while the run's workflow run is active; as soon as it has ended; after the TTL for a run started outside a workflow), deletes the repository of a run it takes, reads it back as absent, and reports one it could not delete as remaining. The reaper's core still names no vendor: what lives outside the clouds arrives through `reap.Sweeper`.
  Blocked by: SAFETY-07a. Suggested implementer: sonnet. Needs the maintainer.
- **SAFETY-08 — Run the cloud resource reaper every two hours.** `.github/workflows/cloud-resource-reaper.yml` runs `infraweave-lab reap` against all three clouds and the lab GitHub organization at minute 17 of every second hour and on dispatch, from `main` only, in the reviewer-free `cloud-cleanup` environment, and opens or comments on one issue when anything remains.
  Blocked by: SAFETY-04, SAFETY-05, SAFETY-06, SAFETY-07a, SAFETY-07b, SAFETY-07c, SAFETY-07d, SAFETY-11. Suggested implementer: sonnet. Needs the maintainer.
- **SAFETY-09 — Enforce a hosting environment's bounds in preflight and during the run.** A cloud run that asks for more than its hosting environment's bounds allow — parallelism, TTL minutes, vCPUs, pool capacity, provision, readiness or cleanup seconds — is refused by preflight before anything is applied, and a run whose clusters grow past the vCPU bound afterwards fails and cleans up. Every field of `Bounds` has a reader. The review file and the docs also state the concurrent total of the three cloud hosting environments, which run at the same time, so that each cloud's quotas are requested for three runs.
  Blocked by: CLOUD-01, CLOUD-07. Suggested implementer: sonnet.
- **SAFETY-10 — Give each key-encryption root a CI identity trusted only by its environment.** Each of `kek/aws`, `kek/azure` and `kek/gcp` creates one identity that only a job in the `key-encryption-keys` GitHub environment can assume, with rights on that root's own keys and nothing else, and writes what a workflow needs to sign in as secrets of that environment. The key-encryption-keys capability profile (CLOUD-17b) can then run in CI without a maintainer's credentials.
  Blocked by: TAXONOMY-08b. Suggested implementer: sonnet. Needs the maintainer.
- **SAFETY-13 — Tear each run organization down stacks first and the organization last.** Offboarding deletes each run organization's scenario stacks, then its scenario integrations, through the API's existing atomic calls, reads each back as a `404`, and deletes the run space, keys and organization last; each stack deletion removes its Google Cloud service account and each Azure integration deletion its Entra application, so the organization's purge has no cloud principal left. What it deletes is first recorded in `leftovers.json`, so a scenario that leaks still fails the run.
  Blocked by: none. Blocks: CLOUD-23. Suggested implementer: opus.

### Prove infraweave on aws, azure and gcp from one Go entry point

`infraweave-lab run --hosting-environment aws|azure|gcp` provisions one infraweave on that cloud's managed services and one worker cluster on each of the three clouds, runs every platform capability profile of the environment against that one deployment, each writing its own result, and tears down once with readback. The capability profiles are `object-storage-drivers` and `key-encryption-keys` (that cloud's own services, no deployment), `deployed-server-journeys`, `cross-cloud-workers` (worker pool clouds aws, azure and gcp at once), `vcs-provider-integration` (github, gitlab, bitbucket-cloud, azure-devops) and `cloud-credential-federation` (its own epic). Each cloud has passed live, on the weekly-if-changed cadence, each hosting environment behind its own approval and the three side by side.

- **CLOUD-27a — Move the Google Cloud roots, their state keys and their secrets to gcp.** Every Terraform root for Google Cloud under `test/terraform/cloud` lives in a directory named `gcp`, its remote state key is `<root>/gcp/terraform.tfstate`, `bootstrap.yaml` names the roots `<root>/gcp`, and the GitHub secrets are `WORKERS_GCP_*` and `OBJECTSTORE_GCP_*`. No state is orphaned: at every moment either the old key or the new key holds the state the checked-out tree reads, and `infraweave-lab bootstrap <root>/gcp --check` is clean at the end.
  Blocked by: TAXONOMY-08a, TAXONOMY-10. Suggested implementer: sonnet. Needs the maintainer.
- **CLOUD-01 — Describe the cloud hosting environments in environment and capability profile files.** Each of `test/lab/hosting-environments/{aws,azure,gcp}/environment.yaml` states, for the managed cloud platform, its Terraform roots in the order they are applied, its worker pool clouds, its bounds, the capability profiles that run on its one deployment and what a run needs outside the clouds before it starts; `cross-cloud-workers.yaml` beside it states only what to test. The capability profile file package loads and validates both, and the three readers of roots, clouds and bounds keep working.
  Blocked by: TAXONOMY-03, TAXONOMY-05a, TAXONOMY-10, CLOUD-27a, SELECTION-06. Suggested implementer: sonnet.
- **CLOUD-08a — Align the cloud roots' ownership object with the Go journal and tag every resource with its expiry and workflow run.** Every run root and worker module takes `ownership = { owner, hosting_environment, expires_at, labels }` and prints `hosting_environment` where it printed `batch`; the Go journal produces exactly that object, with the labels of section 2.1 including `io.infraweave.lab.workflow-run`; and the aws hosting root tags its resources with `io.infraweave.lab.expires-at` like every other root.
  Blocked by: TAXONOMY-11, CLOUD-27a. Suggested implementer: sonnet.
- **CLOUD-09a — Admit run state in the state bucket through one run-state role.** One role, `infraweave-lab-run-state`, can read, write and delete objects under `runs/` in `infraweave-lab-tfstate` and nothing else in the bucket; the cloud run's CI role and the reaper role can assume it; old versions under `runs/` expire after 14 days and abandoned uploads after one; and `state/aws` is a bootstrap target for its later applies.
  Blocked by: TAXONOMY-08b. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-03 — Define the cloud provider interface with a fake and a contract test.** `managedcloudplatform/provider` defines what the managed cloud platform needs from a cloud; `provider/fake` implements it over a directory of resource files, with a Terraform runner and fixture roots that create and remove those files; `provider/providertest` is the contract every adapter and the fake pass; and `ciidentity` reads GitHub's token endpoint. The core packages can be written and tested without naming a cloud.
  Blocked by: TAXONOMY-05b. Suggested implementer: opus.
- **CLOUD-08b — Run Terraform stages across clouds with bounded parallelism.** Package `managedcloudplatform/stages` applies one root as a journalled, owner-labelled Terraform stage and runs per-cloud work with at most the bound's parallelism, renewing credentials, reporting long commands, and stopping every child process group when the run is cancelled. Nothing calls it yet.
  Blocked by: CLOUD-03, CLOUD-08a. Suggested implementer: opus.
- **CLOUD-09b — Keep per-run Terraform state remotely and resume cleanup from a fresh process.** Package `managedcloudplatform/runstate` stores a run's journal, each stage's variables and (for a local backend) its state under `runs/<owner>/`, gives each stage its S3 backend configuration, and lets a process that has only the owner and the store rebuild a run directory it can destroy from. Terraform children never run with `fips140=only`.
  Blocked by: CLOUD-08b, CLOUD-09a. Suggested implementer: opus.
- **CLOUD-02 — Read cloud run inputs and release pins in Go.** Package `internal/devtools/lab/managedcloudplatform/inputs` reads each cloud's private inputs file and the run's release pins with every refusal the Python coordinator made, derives the cluster and domain names from the owner, and gives the rest of the Go code typed values. Nothing uses it yet.
  Blocked by: CLOUD-01. Suggested implementer: sonnet.
- **CLOUD-10a — Run Dex on the runner behind the run's tunnel.** The managed cloud platform can start the runner's Docker services root with Dex alone (no server container), with Dex's issuer set to the public URL of a cloudflared quick tunnel that reaches it, so a server deployed in a cloud and onboarding on the runner use the same issuer. It is proved locally with a stand-in tunnel.
  Blocked by: TAXONOMY-06. Suggested implementer: opus.
- **CLOUD-10b — Bring up the hosting deployment and onboard it through the runner's Dex.** `managedcloudplatform` generates a run's secrets, applies the hosting deployment root with the derived domain and the hashed operator key, validates its output, waits for the deployment within the readiness bound, and onboards it with the existing Go `onboard` package, signing in through the runner's Dex over the tunnel and journalling the onboarding record as it grows.
  Blocked by: CLOUD-02, CLOUD-08b, CLOUD-09b, CLOUD-10a. Suggested implementer: opus.
- **CLOUD-11 — Attach worker pools to the deployment.** For each worker pool cloud, `managedcloudplatform` applies the worker cluster root, proves the cluster output is this run's and that its API presents the certificate the output names, creates the namespace and Secrets the pool deployment needs, applies the worker pool deployment root with the server endpoint, the release pins and the onboarded account, and validates the hosting output — at most `parallelism` clouds at once.
  Blocked by: CLOUD-10b, TAXONOMY-13a. Suggested implementer: opus.
- **CLOUD-13 — Tear down with owner-verified destroy and readback.** `managedcloudplatform`'s `Down` destroys a run in the order of section 2.4 — from the run's own directory, or from a fresh process with only the owner and the run state — refuses another owner's journal or state, reads every cloud back through its services until nothing the run owned remains, reads the run's private source repository in the lab organization back as absent, records `cleanup.json`, and fails whenever anything remains or cannot be read. A resumed cleanup skips offboarding.
  Blocked by: CLOUD-09b, CLOUD-11. Suggested implementer: opus.
- **CLOUD-04 — Add the AWS provider adapter.** `provider/aws` implements `provider.Provider` with the AWS CLI calls the Python coordinator made, including the per-service readback that corrects AWS's lagging tag search, and passes the provider contract on recorded CLI output.
  Blocked by: CLOUD-03. Suggested implementer: sonnet.
- **CLOUD-05 — Add the Azure provider adapter.** `provider/azure` implements `provider.Provider` with the `az` calls the Python coordinator made, reaches AKS through an Entra ID token from kubelogin, renews the `az` sign-in during a long run, and passes the provider contract on recorded output.
  Blocked by: CLOUD-03. Suggested implementer: sonnet.
- **CLOUD-06 — Add the GCP provider adapter.** `provider/gcp` implements `provider.Provider` with the `gcloud` calls the Python coordinator made, describes by ID the kinds Google cannot label, authenticates to GKE through the GKE plugin without a stored token, and passes the provider contract on recorded output. It is the one place the Go code says `google`.
  Blocked by: CLOUD-03, CLOUD-27a. Suggested implementer: sonnet.
- **CLOUD-07 — Preflight a cloud run and write the review file.** `infraweave-lab preflight --hosting-environment <cloud>` checks everything a cloud run needs before a reviewer approves it — roots, inputs, release pins, credentials, quota, clusters, tools, run-state access, the lab zone, and what the run needs outside the clouds: the lab GitHub App of its hosting environment, installed with its webhook parked, and the gitlab.com token where a selected capability profile uses it — reports every problem at once, never skips a cloud, writes `review.json`, and exits non-zero on any problem. The same function is the managed cloud platform's `Preflight`.
  Blocked by: CLOUD-02, CLOUD-03. Suggested implementer: sonnet.
- **CLOUD-17a — Run object-storage-drivers on each cloud hosting environment.** `infraweave-lab run --hosting-environment <aws|azure|gcp> --capability-profile object-storage-drivers` runs that cloud's object store driver contract twice, first signed in as the writer identity and then as the deleter identity, from one capability profile file. The workflow `cloud-hosting-environments.yml` runs it weekly when what it covers changed, and is the only workflow that runs the drivers against the clouds.
  Blocked by: TAXONOMY-03, TAXONOMY-05a, TAXONOMY-05b, TAXONOMY-08a, TAXONOMY-08b, TAXONOMY-09, SELECTION-06, SELECTION-09, SAFETY-01, SAFETY-02, SAFETY-03, SAFETY-04, SAFETY-05, SAFETY-06, SAFETY-07a, SAFETY-07b, SAFETY-07c, SAFETY-07d, SAFETY-08, SAFETY-09, SAFETY-11, CLOUD-01, CLOUD-03, CLOUD-27a. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-27b — Name Google Cloud gcp inside the Terraform roots, and rename the product worker module and its provider contract value.** Inside the Terraform roots and modules, `google` remains only where Terraform's provider requires it (`provider "google"`, `google = { source = "hashicorp/google" }`, `google_*` resource types) and in vendor-fixed strings (`accounts.google.com`, `googleapis.com`, `cloud.google.com/…` node labels). Variables, outputs, locals, resource labels and file names say `gcp`. The shipped product follows (owner decision of 2026-12-07): the worker module is `deploy/terraform/modules/workers/gcp`, and the worker-hosting contract's value is `provider: gcp` in what the module requires, what it outputs and what every reader compares.
  Blocked by: CLOUD-27a. Suggested implementer: sonnet. Needs the maintainer.
- **CLOUD-10c — Remove Dex from the cloud roots and move the run roots to the S3 backend.** No cloud root runs Dex: the three hosting deployment roots have no `idp.tf`, no `idp` or `idp_image` variable and no `idp` key in their `platform` output. The nine run roots declare `backend "s3" {}`, so a run's state is written to the bucket by Terraform itself. Nothing applies these roots between TAXONOMY-03 and CLOUD-23, so no run is interrupted.
  Blocked by: CLOUD-09b, CLOUD-10a. Suggested implementer: sonnet.
- **CLOUD-12 — Write and verify the deployment manifest for a cloud deployment.** `managedcloudplatform`'s `Attach` builds the deployment manifest (`acceptance.json`, at `deployment.Schema`) from the journal — the runner's services, one `workers` entry per worker pool cloud and the `platform` section with the onboarded organization, account, key files and run space — and refuses to hand over a manifest that does not match the journal, so `TestE2EFeatures` never starts against something else.
  Blocked by: CLOUD-11. Suggested implementer: sonnet.
- **CLOUD-14 — Collect diagnostics and redacted evidence from a cloud run.** After a failed cloud run, `managedcloudplatform`'s `Diagnostics` leaves in `<run>/evidence/` a redacted journal, review and manifest, every stage's scrubbed Terraform log and redacted outputs, each reachable cluster's Kubernetes evidence, the runner services' logs and the tunnel's result — and nothing that names an account, subscription, project, secret, token or key.
  Blocked by: CLOUD-13. Suggested implementer: sonnet.
- **CLOUD-15 — Register managed-cloud-platform and run it on the fake provider in the pull-request gate.** `infraweave-lab up`, `verify` and `down` work for `--hosting-environment aws|azure|gcp` on the provisioned test infrastructure `managed-cloud-platform`, with the three adapters registered in one file; and every pull request whose plan selects the check `cloud-controls` — a change to the managed cloud platform code, to the lab tool's command package, to a cloud hosting environment's files or to a Terraform root the controls apply — runs `infraweave-lab controls managed-cloud-platform`, a complete provision, verify, failure and teardown of all three hosting environments on the fake provider with real Terraform, inside the `Quality gate`.
  Blocked by: CLOUD-07, CLOUD-10c, CLOUD-12, CLOUD-13, CLOUD-14, SAFETY-09, SELECTION-10. Suggested implementer: opus.
- **CLOUD-16 — Run a whole hosting environment on one deployment.** `infraweave-lab run --hosting-environment <cloud>` provisions once, runs every capability profile the environment lists against that one deployment, each writing its own result, and tears down once; `--capability-profile <name>` runs one alone on a deployment of its own. A failing capability profile does not stop the others unless it left the deployment unhealthy, and nothing stops the teardown.
  Blocked by: CLOUD-15. Suggested implementer: opus.
- **CLOUD-17b — Run key-encryption-keys on each cloud hosting environment.** `infraweave-lab run --hosting-environment <he> --capability-profile key-encryption-keys` runs that cloud's key-encryption-key provider and signer go test functions against the keys of the `kek/<cloud>` root, signed in as the CI identity SAFETY-10 added, and fails when a key variable is missing. All three clouds prove both halves: `kek/aws` gains the symmetric key the `awskms` key-encryption-key provider wraps data keys with, and `internal/platform/crypt/kek/awskms` gains the live go test function `TestE2EAWSKMSLive` beside the emulator's `TestAccAWSKMS`.
  Blocked by: CLOUD-17a, SAFETY-10, TAXONOMY-08b, TAXONOMY-09. Suggested implementer: sonnet. Needs the maintainer.
- **CLOUD-18a — Grant the private-workers limit in onboarding and address attached pools from the steps.** Onboarding on a managed-cloud-platform deployment puts the lab organization on the Business tier with billing on and a `private-workers` grant equal to the capability profile's pool capacity, and puts the second organization on the Business tier with billing on and no grant. A gherkin step binds a name to an attached worker pool of a named worker pool cloud, with the cluster's kubeconfig beside it, and fails when the manifest holds none.
  Blocked by: TAXONOMY-07, CLOUD-10b, CLOUD-11, CLOUD-12, CLOUD-15. Suggested implementer: opus.
- **CLOUD-18b — Serve a run's source repositories to a cloud deployment from a private per-run GitHub repository cloned through its hosting environment's lab GitHub App.** On a cloud hosting environment, each run creates one private GitHub repository in the lab organization with Terraform. The gherkin step `a Git repository "<name>" with the files:` pushes a branch of it for the gherkin feature scenario and registers the lab GitHub App of the run's hosting environment as a version control integration of the gherkin feature scenario's space, so stacks track that branch through the App and the worker clones with the installation token the product mints. Teardown destroys the repository and reads back its absence (CLOUD-13's reader). Nothing public is created. Each of `aws`, `azure` and `gcp` has its own lab GitHub App, so no two hosting environments share a webhook and the three run in parallel. Every cloud run depends on its hosting environment's App: preflight (CLOUD-07's `github-app` prerequisite) fails naming the App when its credentials are missing, its installation does not cover the organization's repositories, or its webhook is leased by another run of the same hosting environment. On the local machine the same step is served by Gitea, as today.
  Blocked by: CLOUD-01, CLOUD-07, CLOUD-08a, CLOUD-08b, CLOUD-09b, CLOUD-10c, CLOUD-12, CLOUD-13, CLOUD-16, SAFETY-11. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-18c — Prove the worker grant, two pools in one cluster and concurrent runs on three clouds.** `cross-cloud-workers` holds gherkin feature scenarios for the owner's list of 2026-12-07 except disruption and certified FIPS: four private workers admitted under a grant of four with a fifth refused, two pools in one cluster each taking only its own space's runs, and runs finishing concurrently on pools A and B (EKS), C (AKS) and D (GKE). The capability profile file selects them and `--worker-pool-cloud` narrows them.
  Blocked by: CLOUD-18a, CLOUD-18b. Suggested implementer: opus.
- **CLOUD-28 — Log the server's commit and FIPS 140-3 mode and module as it starts.** Every server process mode (`all`, `serve`, `scheduler`) writes one log line as it starts, `server starting`, with the attributes `commit`, `fips140` (`off`, `on` or `only`) and `fips140_module` (the Go Cryptographic Module's version), the same three attributes the worker controller logs. A running server's FIPS 140-3 mode and module can then be read from its log on any runtime, which CLOUD-18d needs: today only `infraweave version` reports them, and a cloud task cannot be asked to run it.
  Blocked by: nothing. Suggested implementer: sonnet.
- **CLOUD-18d — Prove that a disrupted cloud's work is never rerouted, and run under certified FIPS.** A gherkin feature scenario stops one worker pool cloud's controller, shows that its queued run waits while the other clouds' runs finish and that no other pool's worker ever takes it, restores the controller and sees the run finish on its own pool. With `--fips`, the server tasks, the worker controllers and the test binary all run with `fips140=only` on the certified Go Cryptographic Module, and the run records each process's reported mode and module and fails when any differs.
  Blocked by: CLOUD-03, CLOUD-18c, CLOUD-28. Suggested implementer: opus.
- **CLOUD-19a — Run the hosted version control provider steps against a deployed target.** The gherkin feature scenarios of `vcs-provider-integration` (today's `@vcs-lab` tag) run unchanged on the local machine and can also run with `target: deployed`: their steps reach the server only through its public URL and the provider only through the provider's API, take their worker from an attached pool when one is attached, and create every name with `{prefix}`. A step that cannot be made target-neutral stays process-only, and its gherkin feature scenario carries a tag that keeps it off a deployed target.
  Blocked by: TAXONOMY-07, STABILISE-01, CLOUD-18a. Suggested implementer: opus.
- **CLOUD-19b — Run vcs-provider-integration on a cloud deployment for github, bitbucket-cloud and azure-devops.** On a cloud hosting environment, `vcs-provider-integration` runs each selected version control provider's source contract and its `@target:deployed` gherkin feature scenarios against the run's one cloud deployment: the provider's repositories are created by its Terraform root for the run and destroyed after it, webhooks go straight to the deployment's public URL, and no tunnel and no Docker services deployment is started. `--version-control-provider` selects one provider.
  Blocked by: CLOUD-16, CLOUD-18a, CLOUD-18b, CLOUD-19a, IMAGES-11a. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-19c — Run the gitlab provider of vcs-provider-integration on a cloud deployment against a gitlab.com lab group.** `vcs-provider-integration` on a cloud hosting environment covers four version control providers: `github`, `gitlab`, `bitbucket-cloud` and `azure-devops`. On a cloud the `gitlab` provider creates the run's repositories in a subgroup of the lab group on gitlab.com with the stored token; on the local machine it keeps starting GitLab Community Edition in a container, unchanged.
  Blocked by: CLOUD-01, CLOUD-07, CLOUD-19b. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-20 — Run deployed-server-journeys on a cloud deployment.** Each cloud hosting environment has a `deployed-server-journeys` capability profile that runs every `@target:deployed` gherkin feature scenario outside the other cloud capability profiles against the deployment's public URL, with the same feature text the local machine runs.
  Blocked by: CLOUD-16, CLOUD-18b. Suggested implementer: sonnet.
- **CLOUD-21a — Collect a cloud deployment's coverage per capability profile on the fake provider.** `infraweave-lab run --hosting-environment <he> --coverage` deploys the `-cover` server and worker images, and after each capability profile makes the server and the worker controllers write their coverage, copies it into `<run directory>/profiles/<capability-profile>/coverage/`, and names it so `infraweave-lab baseline merge` records one entry per hosting environment and capability profile. The mechanism is one Go tool, `infraweave-coverflush`, shipped only in the `-cover` images. The run on the fake provider in the pull-request gate proves the flow; CLOUD-21b, CLOUD-21c, CLOUD-21d, CLOUD-21e wire each runtime.
  Blocked by: IMAGES-01, IMAGES-05, IMAGES-12, CLOUD-02, CLOUD-03, CLOUD-15, CLOUD-16. Suggested implementer: opus.
- **CLOUD-21b — Write the worker controllers' coverage from EKS, AKS and GKE.** With the chart value `coverage.enabled: true`, a worker controller Pod writes its coverage to a volume a `coverage` sidecar shares, and the lab copies it out with one `kubectl exec` per Pod. The value is false by default and the rendered chart is unchanged when it is false.
  Blocked by: CLOUD-21a, IMAGES-04. Suggested implementer: sonnet.
- **CLOUD-21c — Write the server's coverage from Amazon ECS on Fargate.** With `coverage = true`, each server task on ECS Fargate writes its coverage to a task volume and a sidecar uploads it to the deployment's bucket under `coverage/` when the task stops; the AWS adapter restarts the tasks on `FlushCoverage` and downloads the objects on `FetchCoverage`.
  Blocked by: CLOUD-21a, CLOUD-04. Suggested implementer: sonnet. Needs the maintainer.
- **CLOUD-21d — Write the server's coverage from Azure Container Apps.** With `coverage = true`, each replica of the container app writes its coverage to an `EmptyDir` volume and a sidecar uploads it to the deployment's blob container under `coverage/`; the Azure adapter restarts the revision on `FlushCoverage` and downloads the blobs on `FetchCoverage`.
  Blocked by: CLOUD-21a, CLOUD-05. Suggested implementer: sonnet.
- **CLOUD-21e — Write the server's coverage from Cloud Run.** With `coverage = true`, each Cloud Run instance writes its coverage to an in-memory volume and a sidecar uploads it to the deployment's bucket under `coverage/` inside Cloud Run's ten-second shutdown window; the GCP adapter replaces the revision on `FlushCoverage` and downloads the objects on `FetchCoverage`.
  Blocked by: CLOUD-21a, CLOUD-06, CLOUD-27a. Suggested implementer: opus.
- **CLOUD-22a — Report each capability profile as a commit status and decide scheduled runs from it.** `infraweave-lab status` posts one commit status `cloud/<hosting-environment>/<capability-profile>` per result and refuses a narrowed result, and `infraweave-lab changed` can take a capability profile's last pass from that status.
  Blocked by: SELECTION-09, CLOUD-16, CLOUD-17a. Suggested implementer: sonnet.
- **CLOUD-22b — Schedule and approve the cloud hosting environment runs in one workflow.** `.github/workflows/cloud-hosting-environments.yml` is the one workflow that runs every cloud capability profile: weekly when a capability profile's inputs changed since its last successful status, always on dispatch and before a release; started only from `main` or a branch named `cloud-run/*`, always behind the environment's approval. The three cloud hosting environments run at the same time, each on its own lab GitHub App and each behind its own approval: the three `platform` jobs start waiting together, so the reviewer approves all three in one dialog or each alone, and a full run lasts one job timeout (330 minutes), not three. Concurrency is per hosting environment: two runs of the same hosting environment never overlap, and no group is shared with the hosted version control provider workflow. Each job has an `always()` cleanup step and, from `main` only, posts per capability profile commit statuses and merges its coverage into main's baseline. A run from a `cloud-run/*` branch writes no baseline, no selection map and no commit status.
  Blocked by: SAFETY-01, SAFETY-02, SAFETY-03, SAFETY-04, SAFETY-05, SAFETY-06, SAFETY-07a, SAFETY-07b, SAFETY-07c, SAFETY-07d, SAFETY-08, SAFETY-09, SAFETY-10, SAFETY-11, TAXONOMY-08b, SELECTION-02, SELECTION-06, SELECTION-09, IMAGES-12, CLOUD-09a, CLOUD-17b, CLOUD-18d, CLOUD-19c, CLOUD-20, CLOUD-21a, CLOUD-22a. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-23 — Run the aws hosting environment live.** A dispatched run of `cloud-hosting-environments.yml` for the `aws` hosting environment is green from Go alone: one deployment on ECS Fargate, pools A and B on EKS, C on AKS and D on GKE, the capability profiles `deployed-server-journeys`, `cross-cloud-workers` and `vcs-provider-integration` passed under certified FIPS, run sources cloned from a private repository through the `aws` hosting environment's lab GitHub App, coverage collected, teardown read back clean. It is the first live managed-cloud-platform run since TAXONOMY-03 deleted the Python coordinator; this ticket deletes nothing.
  Blocked by: SAFETY-01, SAFETY-02, SAFETY-03, SAFETY-04, SAFETY-05, SAFETY-06, SAFETY-07a, SAFETY-07b, SAFETY-07c, SAFETY-07d, SAFETY-08, SAFETY-09, SAFETY-10, SAFETY-11, CLOUD-09a, CLOUD-10c, CLOUD-13, CLOUD-14, CLOUD-18d, CLOUD-19c, CLOUD-20, CLOUD-21b, CLOUD-21c, CLOUD-22b. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-24 — Run the azure hosting environment live.** A dispatched run for the `azure` hosting environment is green: the deployment on Azure Container Apps, the same three capability profiles under certified FIPS, coverage collected from the container app's replicas, teardown read back clean.
  Blocked by: CLOUD-21d, CLOUD-23. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-25 — Run the gcp hosting environment live.** A dispatched run for the `gcp` hosting environment is green: the deployment on Cloud Run, the same three capability profiles under certified FIPS, coverage collected from Cloud Run's instances, teardown read back clean.
  Blocked by: CLOUD-21e, CLOUD-23, CLOUD-24, CLOUD-27b. Suggested implementer: opus. Needs the maintainer.
- **CLOUD-26 — Read the cloud results in the release check.** On release-please's pull request the job `Release check` passes only when the diff touches only release-please's files and the base commit carries `success` in `cloud/<hosting-environment>/<capability-profile>` for every cloud capability profile file; otherwise it fails naming each missing or failed status and the dispatch command that produces them. Those statuses are posted only by runs on `main` (CLOUD-22b), so the check reads runs from `main` only: a `cloud-run/*` branch run can never satisfy it. On any other pull request the job does not run (the plan output `release-pull-request` is false). The job named `Quality gate` needs it, so a release pull request whose cloud statuses are missing shows a failed `Quality gate`. GitHub does not block the merge on it (`main` has no ruleset or branch protection); the maintainer reads the job before merging a release.
  Blocked by: SELECTION-04, SELECTION-05, SELECTION-06, CLOUD-22a, CLOUD-22b, CLOUD-23, CLOUD-24, CLOUD-25. Suggested implementer: sonnet. Needs the maintainer.

### Give runs cloud credentials on every path, from every worker pool cloud, into every cloud

A run can obtain credentials for aws, azure and gcp by each of the three credential issuing paths — `infraweave-issued-oidc-token`, `server-assumed-cloud-role` and `worker-assumed-cloud-role` — from a worker pool on any of the three clouds: 27 combinations, each built in the product and each proved live on every cloud hosting environment by the `cloud-credential-federation` capability profile.

- **FEDERATION-01 — Add the aws relying-party root for credential federation.** The per-run root `test/terraform/cloud/credential-federation/aws` creates, in the lab's AWS account, the relying parties a run deploys into: an IAM OIDC provider for the deployment's issuer and roles that trust (a) the issuer, (b) the hosting environment's server identity and (c) each worker pool's identity, each role able to read exactly one SSM parameter, plus one refusing role per path. Its `relying_parties` output is what the manifest carries. The reaper can delete everything it creates.
  Blocked by: SAFETY-04, SAFETY-07b, CLOUD-04, CLOUD-08a, CLOUD-10c, CLOUD-27b. Suggested implementer: opus. Needs the maintainer.
- **FEDERATION-02 — Add the azure relying-party root for credential federation.** The per-run root `test/terraform/cloud/credential-federation/azure` creates, in the lab's Azure subscription, one storage account with one private container and one blob per relying party. For the token path it also creates the user-assigned identities that trust the deployment's issuer by exact subject. For the server-assumed and worker-assumed paths the principal is the Entra application the product creates for an Azure integration, so the root outputs the container's scope and a gherkin step grants it at run time. Its `relying_parties` output has the shape FEDERATION-01 defined.
  Blocked by: FEDERATION-01, SAFETY-05, SAFETY-07c, CLOUD-05, CLOUD-08a, CLOUD-10c. Suggested implementer: opus. Needs the maintainer.
- **FEDERATION-03 — Add the gcp relying-party root for credential federation.** The per-run root `test/terraform/cloud/credential-federation/gcp` creates, in the lab's Google Cloud project: a workload identity pool with providers that trust the deployment's issuer (token path) and each attached worker pool's identity (worker-assumed path); the service accounts a run or a worker impersonates; and one bucket with one object per relying party, including the buckets a stack's dedicated service account is granted at run time (server-assumed path). Its `relying_parties` output has FEDERATION-01's shape.
  Blocked by: FEDERATION-01, SAFETY-06, SAFETY-07d, CLOUD-06, CLOUD-08a, CLOUD-10c, CLOUD-27a, CLOUD-27b. Suggested implementer: opus. Needs the maintainer.
- **FEDERATION-09 — Record the Google Cloud integration and the three credential issuing paths in the decisions, the registers and the glossary.** The decision records say what FEDERATION-10 and FEDERATION-11 build, before they build it: the per-stack Google Cloud integration is served and marked deprecated, as Spacelift serves it, with a worker-generated mode infraweave adds; the three credential issuing paths are glossary terms with one meaning per target cloud; `server-assumed-cloud-role` into Azure is defined as the client secret integration that already exists. The records are amended in place: none is superseded and none says what it said before.
  Blocked by: nothing. Suggested implementer: opus. Needs the maintainer.
- **FEDERATION-10 — Serve the per-stack Google Cloud integration whose token the server mints.** A stack can be given a Google Cloud integration: the installation creates a dedicated service account for the stack in its own Google Cloud project, shows its email, and hands every run and task of the stack a one-hour OAuth access token for that account as `GOOGLE_OAUTH_ACCESS_TOKEN`. The customer grants the account roles in their own projects. This is `server-assumed-cloud-role` into Google Cloud, as Spacelift's GCP integration behaves (report 12 §5), proven by unit tests and gherkin feature scenarios on `gcpfake`.
  Blocked by: FEDERATION-09, TAXONOMY-13a, TAXONOMY-13b. Suggested implementer: opus.
- **FEDERATION-12 — Give the server on every hosting environment a stable identity that the other two clouds trust.** On each of `aws`, `azure` and `gcp` the deployed server runs as an identity that outlives a run, made by that cloud's one-time `workers-identity` root, as the Google Cloud deployment's service accounts are today. The other two clouds' one-time roots trust it, and each hosting root writes `cloud.aws`, `cloud.azure` and `cloud.gcp` into the server's configuration. The server can therefore assume AWS roles, create Entra applications and mint Google tokens from any hosting environment with no stored secret, which is what the `server-assumed-cloud-role` rows of the grid need.
  Blocked by: FEDERATION-10, TAXONOMY-08b, SAFETY-04, SAFETY-07b, CLOUD-01, CLOUD-02, CLOUD-03, CLOUD-04, CLOUD-05, CLOUD-06, CLOUD-07, CLOUD-08a, CLOUD-10b, CLOUD-10c, CLOUD-15, CLOUD-27a, CLOUD-27b. Suggested implementer: opus. Needs the maintainer.
- **FEDERATION-11 — Let a stack's private worker generate its Google Cloud credentials.** A stack's Google Cloud integration can say `generateCredentialsInWorker`: the server then holds no Google credential for the stack. Before each phase the stack's private worker presents its pool identity's token to the customer's workload identity provider, impersonates the customer's service account and hands the run `GOOGLE_OAUTH_ACCESS_TOKEN`. This is `worker-assumed-cloud-role` into Google Cloud, proven by unit tests and gherkin feature scenarios on `gcpfake` and `identityfake` for pools on all three clouds.
  Blocked by: FEDERATION-10. Suggested implementer: opus.
- **FEDERATION-13 — Give each worker pool's launchers a cloud identity through the product worker module.** The product worker modules `deploy/terraform/modules/workers/{aws,azure,gcp}` take the launcher's cloud identity as the input `launcher_identity` and render it into the chart: `cloud.aws`, `serviceAccount.annotations`, the chart's new `controller.podLabels` and the pool's declared `identity`. Null renders what the modules render without it. A run on the fake provider records each attached pool's declared identity in the manifest, the inputs carry `launcherIdentity`, and the prerequisite `launcher-cloud-identity` names a missing one. The cloud runs' stable launcher identities are DEPLOY-07's.
  Blocked by: FEDERATION-11, FEDERATION-12, SAFETY-05, SAFETY-07c, CLOUD-01, CLOUD-02, CLOUD-03, CLOUD-05, CLOUD-07, CLOUD-11, CLOUD-12, CLOUD-15, CLOUD-27a, CLOUD-27b. Suggested implementer: opus.
- **FEDERATION-04a — Declare cloud-credential-federation, its dimensions and its relying parties in a run.** Each cloud hosting environment has a `cloud-credential-federation` capability profile file that declares the three dimensions; all 27 combinations are in scope. A run applies the relying-party roots of the selected run-deploys-into clouds after onboarding and worker attach, carries their outputs and each attached pool's declared identity in the manifest, narrows by `--credential-issuing-path`, `--worker-pool-cloud` and `--run-deploys-into-cloud`, writes one evidence record per combination, and in teardown deletes and reads back the cloud principals that integrations created while the tests ran. The run on the fake provider proves the wiring.
  Blocked by: FEDERATION-01, FEDERATION-02, FEDERATION-03, FEDERATION-12, FEDERATION-13, SELECTION-06, CLOUD-01, CLOUD-03, CLOUD-08b, CLOUD-09b, CLOUD-11, CLOUD-12, CLOUD-13, CLOUD-15, CLOUD-16, CLOUD-18a, CLOUD-22a. Suggested implementer: opus.
- **FEDERATION-04b — Prove the infraweave-issued-oidc-token path on fakes and on clouds with one feature file.** `test/acceptance/features/cloud/cloud_credential_federation.feature` holds the nine combinations of `infraweave-issued-oidc-token` (three worker pool clouds × three run-deploys-into clouds) and their refusals. The same text runs in the pull request's `run-credentials` parallel job partition against the fake token services and on a cloud hosting environment against the relying-party roots.
  Blocked by: FEDERATION-04a, CLOUD-18b. Suggested implementer: opus.
- **FEDERATION-04c — Prove the server-assumed and worker-assumed paths into all three clouds on the fakes and the process target.** The feature file also holds the eighteen combinations of `server-assumed-cloud-role` and `worker-assumed-cloud-role`: into `aws`, `azure` and `gcp`, each on three worker pool clouds, each with its refusal, and their grant steps on the process target. `combinations.json` of the run on the fake provider then reports 27 `proven` and no `missing` record. The grant steps' deployed form is DEPLOY-08's.
  Blocked by: TAXONOMY-13a, FEDERATION-04b, FEDERATION-10, FEDERATION-11, FEDERATION-12, FEDERATION-13. Suggested implementer: opus.

The live proofs wait for the installation identities of the plan's P27 task 1. Their tickets carry the prefix `DEPLOY` and the milestone Reference deployments and packaging:

- **DEPLOY-01 — Give the server a cloud identity per process mode, and the AWS role a server on another cloud assumes.** `deploy/terraform/modules/{aws,azure,gcp}/server-identity` create or take one identity per process mode, grant the integration grants and output the issuer and subject the other clouds trust; `deploy/terraform/modules/aws/cross-cloud-role` creates the role a foreign identity assumes. `tofu test` proves each.
  Blocked by: none. Suggested implementer: opus.
- **DEPLOY-02 — Make the installation's one operator application the owner of every integration application, and sign the Azure-hosted server in as it.** `deploy/terraform/modules/azure/operator-application` creates or takes the operator application with one federated credential per server identity; `cloud.azure.identity: azure` signs an Azure-hosted server in as it with its managed identity's token.
  Blocked by: DEPLOY-01. Suggested implementer: opus.
- **DEPLOY-03 — Create the Google Cloud integration project that holds only the integrations' service accounts.** `deploy/terraform/modules/gcp/integration-project` creates or takes the project, grants the server's Service Account Admin and Token Creator there only, and for a server hosted elsewhere creates the installation service account and its workload identity pool outside it.
  Blocked by: DEPLOY-01. Suggested implementer: opus.
- **DEPLOY-04 — Remove an installation's organizations and the cloud principals it created with `infraweave uninstall`.** Organization by organization, the command deletes the stacks, then the Azure, Google Cloud and AWS integrations, reads each back as a `404` and deletes the organization, all through the API's existing calls, each of which deletes its cloud principal; then it deletes any Entra application the operator application still owns and any `iw-` service account left in `cloud.gcp.project`. `deploy/uninstall.feature` proves it on the fakes.
  Blocked by: none. Suggested implementer: opus.
- **DEPLOY-05 — Give each cloud an example launcher identity around the product worker module.** `deploy/terraform/examples/{aws,azure,gcp}/worker-pool-launcher-identity` create a launcher identity, its cross-cloud role where it reaches AWS from elsewhere, and pass it as `launcher_identity`.
  Blocked by: FEDERATION-13, DEPLOY-01. Suggested implementer: opus.
- **DEPLOY-06 — Build the lab's server identities from the product modules.** The hosting roots and the server parts of `workers-identity` call `server-identity`, `cross-cloud-role`, `operator-application` and `integration-project`; the operator application owns every integration application on every hosting environment, a dedicated lab project holds the `iw-` accounts, and the GitHub job no longer signs in as an owner of the product's applications. The run's teardown is SAFETY-13's, run on these identities with no step signing in as an owner of an integration's principal.
  Blocked by: DEPLOY-01, DEPLOY-02, DEPLOY-03. Suggested implementer: opus. Needs the maintainer.
- **DEPLOY-07 — Give each worker pool cloud's lab launchers a stable identity built like the product's example.** Each worker pool cloud's launchers run as a stable identity, built as DEPLOY-05's example builds it, which the other clouds trust and each attached pool declares; the run's inputs secrets carry it into the deployment roots, and the reaper removes a dead run's federated credential on it. Whether the aws launcher sits under the stage permissions boundary is an open question for the maintainer on the ticket.
  Blocked by: FEDERATION-13, DEPLOY-05, DEPLOY-06. Suggested implementer: opus. Needs the maintainer.
- **DEPLOY-08 — Grant the server-assumed and worker-assumed relying parties on a cloud deployment.** The grant steps of FEDERATION-04c act on a deployed target, signed in as a lab principal that holds only consent and role assignment.
  Blocked by: FEDERATION-04c, DEPLOY-06, DEPLOY-07. Suggested implementer: opus. Needs the maintainer.
- **DEPLOY-09 — Prove cloud-credential-federation live on the aws hosting environment.** A dispatched run of `cloud-credential-federation` on the `aws` hosting environment is green: all 27 combinations are `proven` with their value hashes, each refusal refused, the relying parties destroyed and read back absent, the stacks and integrations the run created deleted through the API and read back as `404`s, which deletes the principals they created, and audit records collected for the AWS and GCP targets.
  Blocked by: DEPLOY-08, CLOUD-22b, CLOUD-23. Suggested implementer: opus. Needs the maintainer.
- **DEPLOY-10 — Prove cloud-credential-federation live on the azure hosting environment.** As DEPLOY-09 on the `azure` hosting environment. The server reaches AWS from its managed identity through its cross-cloud role, Google Cloud through the integration project's workload identity provider, and Entra ID as the operator application, which owns the applications its Azure integrations create.
  Blocked by: DEPLOY-08, CLOUD-22b, CLOUD-24. Suggested implementer: opus. Needs the maintainer.
- **DEPLOY-11 — Prove cloud-credential-federation live on the gcp hosting environment.** As DEPLOY-09 on the `gcp` hosting environment: the server reaches AWS from its service account through its cross-cloud role, Entra ID as the operator application through the federated credential that names the account's unique ID, and Google Cloud as itself.
  Blocked by: DEPLOY-08, CLOUD-22b, CLOUD-25. Suggested implementer: opus. Needs the maintainer.
- **DEPLOY-12 — Record the federation delivery proof.** `cloud-integrations-delivery.md` (new, in `docs/implementation/`) records, from executed runs only, that cloud integrations and OIDC federation are delivered: every operation with the gherkin feature scenarios that execute it, the 27-combination grid on each of the three hosting environments with its run links, the refusals, the certified FIPS runs, and what remains open.
  Blocked by: DEPLOY-09, DEPLOY-10, DEPLOY-11, FEDERATION-09. Suggested implementer: sonnet.

### Make the test documentation and diagrams match the code

After the renames and the cloud work have landed, `docs/testing` has one page per platform capability profile, the tool design document matches the command tree, every diagram under `docs/diagrams/test` shows the tree as it is, the definition of done and the FIPS budget text are true, and `docs/implementation/repo-layout.md` has no pending move.

- **DOCS-01 — One docs/testing page per platform capability profile.** `docs/testing/` has one page per platform capability profile, named after it, each with the same sections; the README's index, Today table and "What runs where" match the catalogue and the workflows as they are on `main`.
  Blocked by: TAXONOMY-08a, TAXONOMY-09. Suggested implementer: opus. Needs the maintainer.
- **DOCS-02 — Rewrite the tool design document to the command tree.** `docs/testing/infraweave-lab.md` explains the tool in the taxonomy's model and documents exactly the commands, flags and settings the binary has.
  Blocked by: TAXONOMY-11. Suggested implementer: opus.
- **DOCS-03 — Check every test diagram against the code after the renames.** Every label in every diagram under `docs/diagrams/test` names something that exists in the tree under that exact name, or the diagram's title and its README index line say "target". Each diagram is a single-page `.drawio` with one `.drawio.svg` export.
  Blocked by: TAXONOMY-05b, TAXONOMY-06, TAXONOMY-07, TAXONOMY-08a, TAXONOMY-08b, TAXONOMY-11, TAXONOMY-13b, DOCS-01, DOCS-02. Suggested implementer: opus. Needs the maintainer.
- **DOCS-04 — Correct the definition of done and the FIPS budget document.** `docs/implementation/definition-of-done.md` and `docs/implementation/fips-ci-budgets.md` describe the jobs, commands, cadences and budgets that `.github/workflows` and the Makefile have.
  Blocked by: TAXONOMY-08a. Suggested implementer: sonnet.
- **DOCS-05 — Final repository layout pass.** `docs/implementation/repo-layout.md` shows the tree, the test kinds table and the depguard rules as they are after the TAXONOMY and DOCS tickets.
  Blocked by: TAXONOMY-08a, TAXONOMY-13b, DOCS-01, DOCS-03. Suggested implementer: sonnet.

## What needs the maintainer

Repository settings, GitHub environments, secrets and variables, the one-time cloud roots and every billable cloud run are the maintainer's. Account, subscription and project identifiers enter as uncommitted variables or secrets, never as committed text.

| Ticket | What the maintainer does |
|---|---|
| TAXONOMY-08a | create the GitHub environment `hosted-vcs-providers` before the merge (deployment branch rule: `main` only, no reviewers — as `vcs-lab` has today), enter its secrets and variables (list in "Changes" step 6), dispatch the renamed workflow once after the merge, then delete the environment `vcs-lab` |
| CLOUD-27a | the state copy, five bootstrap runs, the manual secret, and the deletions, in the order of "Maintainer runbook" below (no billable resources change; every plan must show no changes) |
| TAXONOMY-08b | (1) before the merge: create the environments `object-storage-drivers`, `key-encryption-keys` and `managed-cloud-platform`, each with required reviewers as its predecessor has today and the deployment branch rule "selected branches": `main` and `cloud-run/*`; (2) after the merge, in the same session as CLOUD-27a's state moves: `infraweave-lab bootstrap <root>` for `objectstore/{aws,azure,gcp}`, `workers-identity/{aws,azure,gcp}` and `kek/{aws,azure,gcp}`, each followed by `--check`; (3) re-enter the manual secrets the old environments hold (`gh secret list --env workers-cloud`, compared with `bootstrap.yaml`); (4) dispatch and approve the three proof runs of the acceptance criteria; (5) delete the environments `objectstore-cloud`, `kek-cloud` and `workers-cloud` |
| DOCS-01 | the published issue numbers of this backlog, for the pages' "Owning tickets" sections (the backlog is published before this ticket starts) |
| DOCS-03 | review of any diagram this ticket changes (the owner's style: dark icon tiles, `adaptiveColors="none"`) |
| SAFETY-01 | yes. Writes `test/terraform/cloud/budget-alerts/aws/terraform.tfvars` (the notification addresses, never committed), runs `infraweave-lab bootstrap budget-alerts/aws` with the `infraweave-lab` profile (a billable-account change) |
| SAFETY-02 | yes. Writes the root's `terraform.tfvars` (subscription ID from `landing-zone/azure`'s `subscription_id` output, notification addresses) and runs `infraweave-lab bootstrap budget-alerts/azure` signed in to the lab subscription with Cost Management Contributor |
| SAFETY-03 | yes. Writes the root's `terraform.tfvars` (`billing_account`, `project_id`, `project_number` from `landing-zone/google`, notification addresses) and runs `infraweave-lab bootstrap budget-alerts/google` with `roles/billing.costsManager` on the billing account |
| CLOUD-09a | yes. Runs `infraweave-lab bootstrap workers-identity/aws` (IAM change in the lab account), then `infraweave-lab bootstrap state/aws` with `run_state_role_arn` in its `terraform.tfvars` (bucket policy and lifecycle change), with the operator profile |
| SAFETY-04 | yes. Creates the GitHub environment `cloud-cleanup` (no reviewers, deployment branch `main` only; command below), runs `infraweave-lab bootstrap reaper-identity/aws`, and runs the two `aws iam simulate-principal-policy` proofs |
| SAFETY-05 | yes. The `cloud-cleanup` environment exists (SAFETY-04); runs `infraweave-lab bootstrap reaper-identity/azure` signed in to the lab subscription as an Owner (the root creates role assignments) |
| SAFETY-06 | yes. Runs `infraweave-lab bootstrap reaper-identity/gcp` as a project owner |
| SAFETY-11 | yes. Creates the reaper's GitHub credential and stores it in the `cloud-cleanup` environment as the manual secrets `REAPER_GITHUB_ORGANIZATION` (the lab organization's login) and `REAPER_GITHUB_TOKEN` (settled: a fine-grained personal access token whose resource owner is the lab organization, all repositories, with the repository permissions Administration: read and write and Metadata: read, and nothing else) |
| SAFETY-08 | yes. The `cloud-cleanup` environment and its secrets exist (SAFETY-04, SAFETY-05, SAFETY-06, and SAFETY-11's `REAPER_GITHUB_ORGANIZATION` and `REAPER_GITHUB_TOKEN`); after the merge, dispatches the workflow once with `dry-run: true` and once without, and confirms both are green |
| CLOUD-17a | (1) after merge, only if step 8 changed the provider's workflow default: run `infraweave-lab bootstrap objectstore/gcp` so the workload identity provider trusts `.github/workflows/cloud-hosting-environments.yml`, then `infraweave-lab bootstrap objectstore/gcp --check`; (2) approve one dispatched run of `cloud-hosting-environments.yml` in the `object-storage-drivers` environment (billable: three buckets' requests, cents) |
| CLOUD-27b | before merge, from the PR's branch: rename two keys in the untracked `terraform.tfvars` of `workers-identity/aws` and one in `workers-identity/azure`, run the three `terraform state mv` commands of the runbook below, then `infraweave-lab bootstrap workers-identity/aws` and `workers-identity/azure` (each plan must show no changes) and `--check` |
| STABILISE-01 | (1) create five **variables** in the `vcs-lab` environment — `VCS_GITHUB_ORGANIZATION`, `VCS_BITBUCKET_CLOUD_WORKSPACE`, `VCS_BITBUCKET_CLOUD_PROJECT_KEY`, `VCS_AZURE_DEVOPS_ORGANIZATION_URL`, `VCS_AZURE_DEVOPS_PROJECT` — with the values the same-named secrets hold, then delete those five secrets; (2) dispatch `vcs-lab.yml` on `main` when asked |
| SELECTION-04 | after merge, one documentation-only pull request to prove the floor. The amendments this ticket makes to decision 0016 are accepted (round 3): D-O (a change that matches only recorded reads runs the reading packages on Linux), and D6, D-M and D-K (a run that records nothing skips coverage, the maps and `fips-only`; the docs check always runs; repository-wide tests leave the unit jobs). |
| IMAGES-01 | after merge, approval to dispatch `server-image.yml` and `worker-artifacts.yml` once each on `main` (each publishes a signed preview `0.0.0-main.<sha12>` to GHCR); the run links are the proof of the push path |
| IMAGES-03 | after merge, approval to dispatch `server-image.yml` and `worker-artifacts.yml` once each on `main`; the two green runs are the only proof of `verify` and the manifests against real GHCR |
| IMAGES-08 | after merge, dispatch `images \| Refresh upstreams` once on `main` with `rebuild` off; the run link is the proof (it either prints `No new stable upstream releases; no PR or image rebuild.` or opens `deps/runner-image-inputs`) |
| IMAGES-09 | (1) merge when no `deps/runner-image-*` pull request is open; (2) after merge, watch the `images \| Publish runners` run (it publishes `r<N+1>`, still built by `imagectl.py`, contract-tested by `infraweave-image runner contract`) and merge its pin pull request |
| IMAGES-07 | (1) merge when no `deps/runner-image-pins` or `deps/runner-image-inputs` pull request is open; (2) after merge, watch the `images \| Publish runners` run the merge starts (it publishes `r<N+1>` of all five images, signs them and opens the pin pull request) and merge that pin pull request once its CI is green; (3) if the run fails, decide between a fix-forward pull request and reverting this one — no tag is promoted before every check passes, so a failed run leaves only `preview-*` tags |
| SELECTION-11 | a decision on the unit jobs once the table exists (the one open owner question). |
| IMAGES-10 | confirm the allowlist of step 3 before work starts (it is wider than the brief's two paths; see "Facts that contradict the brief") |
| IMAGES-11a | dispatch `vcs-provider-integration.yml` (jobs `local-machine · vcs-provider-integration · version-control-provider=<provider>`, GitHub environment `hosted-vcs-providers`) on `main` straight after the merge and read the run; the environment deploys from `main` only, so the live proof cannot run on the pull request's branch |
| IMAGES-12 | after merge, dispatch `server-image.yml` and `worker-artifacts.yml` once each on `main` and read the runs: they publish the first `-cover` tags, into the two packages that are already public, so no visibility change is needed |
| SAFETY-10 | yes. Re-runs `infraweave-lab bootstrap kek/aws`, `kek/azure` and `kek/gcp` (each changes IAM in a billable account and writes new environment secrets) |
| CLOUD-17b | after merge run `infraweave-lab bootstrap kek/aws` (creates one symmetric KMS key, about 1 USD a month, widens the CI role to it and writes the secret `INFRAWEAVE_TEST_AWSKMS_KEY`), then `infraweave-lab bootstrap --check`; approve one dispatched run of `cloud-hosting-environments.yml` in the `key-encryption-keys` environment (billable: a few KMS operations per cloud) |
| CLOUD-18b | once, before this ticket's live criterion and before CLOUD-23, create one lab GitHub App for each of `aws`, `azure` and `gcp` by the five steps of the sibling draft's section 2.6, which CLOUD-07 writes into `docs/testing/bootstrap.md` (the existing App stays the `local-machine` one, and the `hosted-vcs-providers` environment keeps its `VCS_GITHUB_*` values untouched; nothing is copied from it). For each of the three: (1) in the lab organization's settings (Developer settings → GitHub Apps → New GitHub App) register an App owned by the organization, named for its hosting environment (for example `infraweave-lab-aws`; no code reads the name), with exactly the permissions, the event subscriptions and the parked webhook URL of the App that exists (read them on that App's settings page and paste the permissions and events into this ticket), and generate a private key; (2) on a trusted machine, with the new App's ID in `INFRAWEAVE_TEST_VCS_USER` and its private key in `INFRAWEAVE_TEST_VCS_TOKEN`, run `infraweave-lab app secret --secret-file <a file that does not exist>` and keep the readiness value it prints; (3) set the App's webhook secret to the file's content, then delete the file; (4) install the App on the lab organization with access to all repositories; (5) in the GitHub environment `managed-cloud-platform` write the secrets `LAB_GITHUB_APP_ID_<CLOUD>`, `LAB_GITHUB_APP_PRIVATE_KEY_<CLOUD>`, `LAB_GITHUB_HOOK_READY_<CLOUD>` (the readiness value) and `LAB_GITHUB_HOOK_PARKED_URL_<CLOUD>`, where `<CLOUD>` is `AWS`, `AZURE` or `GCP` (twelve secrets in all), then, with the four values exported as `LAB_GITHUB_APP_ID`, `LAB_GITHUB_APP_PRIVATE_KEY`, `LAB_GITHUB_HOOK_READY` and `LAB_GITHUB_HOOK_PARKED_URL`, check that `infraweave-lab app check` exits 0 and `infraweave-lab app restore --parked` reads the hook back as parked. Once, for all three: write the shared secrets `LAB_GITHUB_ORGANIZATION` (the lab organization's login) and `LAB_GITHUB_ADMIN_TOKEN` (the token that creates and deletes run repositories) into `managed-cloud-platform`; all are secrets, never variables. Last, `infraweave-lab bootstrap --check` is clean |
| CLOUD-19b | write into the `managed-cloud-platform` environment, all as secrets (that environment holds no variables: a public repository's logs print them) and each under the name of the tool variable it fills: `LAB_BITBUCKET_CLOUD_WORKSPACE`, `LAB_BITBUCKET_CLOUD_PROJECT_KEY`, `LAB_BITBUCKET_CLOUD_EMAIL`, `LAB_BITBUCKET_CLOUD_API_TOKEN`, `LAB_AZURE_DEVOPS_ORGANIZATION_URL`, `LAB_AZURE_DEVOPS_PROJECT`, `LAB_AZURE_DEVOPS_PAT`, with the values the `hosted-vcs-providers` environment holds under its `VCS_…` names (the GitHub secrets are already there from CLOUD-18b: the shared organization and admin token, and each cloud hosting environment's own App); then `infraweave-lab bootstrap --check` |
| CLOUD-19c | once: create a group for the lab on gitlab.com and a user that is an Owner of it (GitLab.com offers group access tokens only on paid tiers, so the token is a personal access token of that user, scope `api`); store the group's full path as the secret `LAB_GITLAB_GROUP` and the token as the secret `LAB_GITLAB_TOKEN` in the `managed-cloud-platform` environment (both secrets; one group and one token serve the three cloud hosting environments); renew the token before it expires (gitlab.com caps a personal access token's life at one year) |
| CLOUD-21c | if step 4 changes the CI role's policy: `infraweave-lab bootstrap workers-identity/aws`, then `--check` |
| CLOUD-22b | (1) confirm each of the environments `managed-cloud-platform`, `object-storage-drivers` and `key-encryption-keys` has a required reviewer and the deployment branches `main` and `cloud-run/*` (set in TAXONOMY-08b's bootstrap round); (2) confirm `infraweave-lab bootstrap --check` is clean, so the secrets of CLOUD-18b, CLOUD-19b and CLOUD-19c are in `managed-cloud-platform`; (3) approve one dispatched run on `main` and one on a `cloud-run/*` branch (the last two acceptance criteria) |
| CLOUD-23 | before the first dispatch: (1) rewrite the secrets `WORKERS_AWS_INPUTS`, `WORKERS_AZURE_INPUTS` and `WORKERS_GCP_INPUTS` in the `managed-cloud-platform` environment to CLOUD-02's format (no cluster name, no domain; the `hosting` key; `zone_name`): a run hosted on aws attaches worker clusters on all three clouds and reads all three; (2) confirm the three lab GitHub Apps exist and their secrets are written (CLOUD-18b's maintainer step: `infraweave-lab bootstrap --check` is clean); (3) confirm each cloud's quotas cover the concurrent total `review.json` and `docs/testing/cross-cloud-workers.md` state, because the three cloud hosting environments can run at the same time: three deployments and nine worker clusters in all, and on each cloud one deployment, 3 worker clusters, 48 vCPUs and pool capacity 12 at today's per-run bounds; request an increase where a quota is lower; then (4) approve each run dispatched from this ticket's branch, which is named `cloud-run/aws-live` (billable: one ECS deployment, one RDS instance, EKS, AKS and GKE clusters for up to 330 minutes; expect two to four runs); (5) confirm the reaper's next run reports nothing owned by these runs |
| CLOUD-24 | confirm the secret `WORKERS_AZURE_INPUTS` holds the `hosting` key in CLOUD-02's format (CLOUD-23 rewrote the three inputs secrets); approve each run dispatched from the branch `cloud-run/azure-live` (billable: Azure Container Apps, Azure Database for PostgreSQL, EKS, AKS and GKE clusters; expect two to four runs); the runs must use the infraweave lab subscription only |
| CLOUD-25 | confirm the secret `WORKERS_GCP_INPUTS` holds the `hosting` key in CLOUD-02's format (CLOUD-23 rewrote the three inputs secrets); approve each run dispatched from the branch `cloud-run/gcp-live` (billable: Cloud Run, Cloud SQL, a global load balancer, EKS, AKS and GKE clusters; expect two to four runs); after the merge, approve the three `platform` jobs of one run of all three hosting environments on `main` (step 6; billable: three deployments and nine worker clusters at once for up to 330 minutes) |
| CLOUD-26 | before each release: dispatch `cloud-hosting-environments.yml` on `main` with `cadence=pre-release`, approve it, and re-run the `Release check` job on release-please's pull request once the statuses are green |
| FEDERATION-01 | after merge: `infraweave-lab bootstrap reaper-identity/aws` (the reaper may now delete the kinds this root creates) and, if step 6 widened the CI role, `infraweave-lab bootstrap workers-identity/aws`; each followed by `--check` |
| FEDERATION-02 | after merge: `infraweave-lab bootstrap reaper-identity/azure` and, if step 6 widened the CI identity, `infraweave-lab bootstrap workers-identity/azure`; each followed by `--check`. The roots must use the infraweave lab subscription only |
| FEDERATION-03 | after merge: `infraweave-lab bootstrap reaper-identity/gcp`, and `infraweave-lab bootstrap landing-zone/gcp` (step 6 turns on Data Access audit logs for three services, which the owner accepted), each followed by `--check` |
| FEDERATION-09 | review the amended decision text before merge (it changes what infraweave serves) |
| FEDERATION-12 | after merge, in this order, each followed by `--check`: `infraweave-lab bootstrap workers-identity/aws` (creates the server role, turns on outbound identity federation, outputs the issuer); `infraweave-lab bootstrap workers-identity/azure` (creates the server identity; needs a tenant administrator's consent for its Microsoft Graph permission, step 2); `infraweave-lab bootstrap workers-identity/gcp`; then `workers-identity/aws` once more (it can now name the Azure identity); then `infraweave-lab bootstrap reaper-identity/aws`. Between passes, write each root's cross-cloud variables into its `terraform.tfvars` from the other roots' `terraform output`, by hand, as `docs/testing/bootstrap.md` describes for every one-time root. Last, add the keys `serverIdentity` and `serverTrust` to each of the secrets `WORKERS_AWS_INPUTS`, `WORKERS_AZURE_INPUTS` and `WORKERS_GCP_INPUTS` from that cloud's root (`terraform output -json server_inputs`) and set each with `gh secret set WORKERS_<CLOUD>_INPUTS --env managed-cloud-platform < inputs.json`: those secrets are `manual:` in `bootstrap.yaml`, so the bootstrap never writes them |
| DEPLOY-06 | after merge, each followed by `--check`: create the lab's Google Cloud integration project, which holds nothing else, and name it in `workers-identity/gcp`'s `terraform.tfvars`; then `infraweave-lab bootstrap workers-identity/aws`, `workers-identity/azure` (as a tenant administrator: the operator application's federated credentials and its consent), `workers-identity/gcp`, then `workers-identity/aws` once more, with the cross-cloud variables written into each root's `terraform.tfvars` by hand between passes; last, set the three inputs secrets from each root's `server_inputs` output |
| DEPLOY-07 | after merge, each followed by `--check`: `infraweave-lab bootstrap workers-identity/aws`, `workers-identity/azure`, `workers-identity/gcp`, then `workers-identity/aws` once more (it can now name the Azure and Google launcher identities), then `infraweave-lab bootstrap reaper-identity/azure` with `launcher_identity_id` in its `terraform.tfvars` (from `workers-identity/azure`'s `terraform output`); between passes, the cross-cloud variables go into each root's `terraform.tfvars` by hand, as in FEDERATION-12. Last, add the key `launcherIdentity` and the two host role ARNs to each of the secrets `WORKERS_AWS_INPUTS`, `WORKERS_AZURE_INPUTS` and `WORKERS_GCP_INPUTS` from that cloud's root (`terraform output -json launcher_inputs`) and set each with `gh secret set`: the secrets are `manual:`, so the bootstrap never writes them |
| DEPLOY-08 | after merge: `infraweave-lab bootstrap workers-identity/azure` and `workers-identity/gcp` as a tenant administrator and a project owner, creating the lab grant principal, which may only consent to applications and assign the relying parties' reader roles, each followed by `--check` |
| DEPLOY-09 | approve each run dispatched from this ticket's branch, `cloud-run/federation-aws` (billable: the aws deployment and three worker clusters for the length of 54 runs, about three hours; expect two to four runs); approve the one run on `main` after the merge |
| DEPLOY-10 | approve each run dispatched from `cloud-run/federation-azure` (billable, as DEPLOY-09 for the azure deployment) and the one run on `main` after the merge |
| DEPLOY-11 | approve each run dispatched from `cloud-run/federation-gcp` (billable, as DEPLOY-09 for the gcp deployment) and the one run on `main` after the merge |

