# policy-workflows

## What it proves

That the `@policy-workflows` gherkin feature scenarios pass against
Terraform-owned services rather than testcontainers: real Rego V0 and V1,
approvals, warnings, flags, isolation and limits. Every
`@policy-workflows` gherkin feature scenario outside the capability
profiles' tag groups runs.

**Kind.** `TestE2E`, on the runner: `infraweave-lab` provisions the
Docker services on the runner's Docker, and nothing outside the runner is
needed. `TestE2EFeatures` runs the feature files against servers started
from the build; a missing prerequisite fails it.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/policy-workflows.yaml` | `local-docker-services` | runs |

## Run trigger cadence

`pull-request`, when the test selection selects it, and `developer-machine`.
`main-publish` runs it only as `pull-request` does, in the gate the
Publish workflow runs on a pushed commit no passing pull-request run
tested.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | `local-machine/policy-workflows` when `infraweave-lab select-tests` selects it: a package the features' test binary or a shipped binary under `cmd/` links, a `@policy-workflows` feature file, the capability profile file, the `test/terraform/local-docker-services` root or the `local-docker-services` package changes |
| `main-publish` | what `pull-request` runs, when the Publish workflow runs the gate on a pushed commit no passing pull-request run tested |
| `nightly-if-changed`, `weekly-if-changed` | nothing |

The capability profile selects its gherkin feature scenarios with the tag
expression `@policy-workflows`, which places nothing: each
gherkin feature scenario keeps its parallel job partition in
[`product-feature-acceptance`](product-feature-acceptance.md) as well.

## Provisioned test infrastructure and prerequisites

[`local-docker-services`](provisioned-test-infrastructure.md#local-docker-services)
on `ubuntu-latest` with Docker, and Terraform at the release
`test/deps/tools.go` pins. The capability profile applies
`test/terraform/local-docker-services` with the `kreuzwerker/docker`
provider: PostgreSQL, RustFS and TLS Gitea on an owned network, each
published to a random `127.0.0.1` port. The root adds Dex and the server
container only for
[`deployed-server-journeys`](deployed-server-journeys.md), whose
onboarding alone signs in through Dex; these gherkin feature scenarios
use the seeded tenant keys. Nothing is optional.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile policy-workflows --fips --directory <new dir>
# provision and write acceptance.json
infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows --directory <new dir>
infraweave-lab down --directory <dir>              # destroy and read back; safe to repeat
infraweave-lab verify --directory <dir>            # readiness, state ownership and owned resources, without provisioning
make accept CAPABILITY_PROFILE=policy-workflows    # the first command without --directory
```

In CI, the `quality-gate.yml` job `local-machine · policy-workflows` runs
the first command, then `infraweave-lab down` on the run's directory
whatever the outcome, so a cancelled job leaves nothing.
`TestE2EFeatures` runs the features.

The directory must be new; an existing one is never adopted. Preflight
fails, naming the prerequisite, before anything is applied: a Docker CLI
that reaches no daemon, a Terraform other than the pinned release, a
missing services root, or a capability profile file that declares a
version control provider optional.

## System under test

Servers A and B, launchers and worker controllers built from the checkout
with `-cover`, started by the harness as host processes against the
deployment manifest `local-docker-services` writes.
Gherkin feature scenarios create everything in the run space; on this process target
`{space}` is the top space.

## Evidence

The run directory's `result.json`, `readiness.json`, `cleanup.json`, the
reports under `evidence/`, and covered profiles under `coverage/`. CI
uploads them as `evidence-local-machine-policy-workflows` and the
coverage as `cover-local-machine-policy-workflows`, which merges with the
rest of the pull request's coverage for the gate. Terraform state, plans,
private variables and TLS keys never leave the runner.

## Cleanup and readback

Every exit path destroys the root, then reads back an empty state and no
container, volume or network with the run's `io.infraweave.lab.*` owner
labels. Private keys and the saved plan are deleted only after absence is
verified. A second `down` verifies absence again.

## Pass, skip and fail rules

- Pass: at least one gherkin feature scenario and step ran, every step
  passed, and cleanup readback is clean.
- Fail: an empty selection, a skipped or undefined step, a failed
  readiness check, which the error names, or a failed cleanup, which keeps
  the private journal.
- Nothing skips: a missing prerequisite fails the run.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- SELECTION-06 ([#1195](https://github.com/weaveplatform/infraweave/issues/1195)):
  the CI matrix generated from the capability profile files.
- SELECTION-05 ([#1194](https://github.com/weaveplatform/infraweave/issues/1194)):
  workflow outputs from the test selection instead of the `jq` blocks.
