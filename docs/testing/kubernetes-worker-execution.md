# kubernetes-worker-execution

## What it proves

That Kubernetes workers run real runs in Pods: an owned k3s API, node and
namespace, the worker CRDs, replicated `infraweave worker-controller`
processes against two servers, and runs executed in Pods. It runs the
gherkin feature scenarios of the `kubernetes-worker-execution` tag group
of the gherkin placement (`@kubernetes-worker-execution`).

**Kind.** `TestE2E`, on the runner: `infraweave-lab` provisions the
Docker services and the k3s cluster on the runner's Docker, and nothing
outside the runner is needed. `TestE2EFeatures` runs the feature files
against servers started from the build; a missing prerequisite fails it.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/kubernetes-worker-execution.yaml` | `local-k3s-cluster` | runs |

## Run trigger cadence

`pull-request`, when the test selection selects it, and `developer-machine`.
`main-publish` runs it only as `pull-request` does, in the gate the
Publish workflow runs on a pushed commit no passing pull-request run
tested.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | `local-machine/kubernetes-worker-execution` when `infraweave-lab select-tests` selects it: a package the features' test binary or a shipped binary under `cmd/` links, a `@kubernetes-worker-execution` feature file, the capability profile file, the `test/terraform/local-docker-services` root or the `local-k3s-cluster` package changes |
| `main-publish` | what `pull-request` runs, when the Publish workflow runs the gate on a pushed commit no passing pull-request run tested |
| `nightly-if-changed`, `weekly-if-changed` | nothing |

The `kubernetes-worker-execution` tag group places its
gherkin feature scenarios before the parallel job partitions, so no
parallel job partition of [`product-feature-acceptance`](product-feature-acceptance.md)
runs them.

## Provisioned test infrastructure and prerequisites

[`local-k3s-cluster`](provisioned-test-infrastructure.md#local-k3s-cluster)
on `ubuntu-latest` with Docker, and Terraform at the release
`test/deps/tools.go` pins. It applies `test/terraform/local-docker-services`
with the `kreuzwerker/docker` provider, as
[`local-docker-services`](provisioned-test-infrastructure.md#local-docker-services)
does, and adds k3s at the `ImageK3s` digest, privileged, with its
image-pulling add-ons off. These gherkin feature scenarios use the seeded
tenant keys. Nothing is optional.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile kubernetes-worker-execution --fips --directory <new dir>
infraweave-lab controls kubernetes --directory <new dir>   # the cluster's failure controls on two owners
infraweave-lab up --hosting-environment local-machine --capability-profile kubernetes-worker-execution --directory <new dir>
infraweave-lab down --directory <dir>              # destroy and read back; safe to repeat
infraweave-lab verify --directory <dir>            # readiness, state ownership and owned resources, without provisioning
make accept CAPABILITY_PROFILE=kubernetes-worker-execution
```

In CI, the `quality-gate.yml` job `local-machine · kubernetes-worker-execution`
runs `controls kubernetes`, then the first command, then
`infraweave-lab down` on each directory whatever the outcome, so a
cancelled job leaves nothing. `TestE2EFeatures` runs the features.

`verify` checks a deployment on the infrastructure its manifest names; on
`local-k3s-cluster` it adds the cluster control the acceptance harness
attaches with: each container running, labelled with the owner and
publishing its endpoint's port, and the run's kubeconfig reaching
`/readyz`, one Ready node and the namespace annotated with the owner.
`controls` provisions two owners and requires both to verify, a manifest
naming the other owner to fail attachment, a cleanup journal naming the
other owner to be refused before destroy, a paused cluster to fail
`verify` and the same cluster to verify again once resumed, and
destroying and cleaning the first owner twice to verify absence while the
second still verifies. It destroys both owners on every exit path and
writes `controls.json`.

The directory must be new; an existing one is never adopted. Preflight
fails, naming the prerequisite, before anything is applied: a Docker CLI
that reaches no daemon, a Terraform other than the pinned release, a
missing services root, or a capability profile file that declares a
version control provider optional.

## System under test

Servers A and B, launchers and worker controllers built from the checkout
with `-cover`, started by the harness as host processes against the
deployment manifest `local-k3s-cluster` writes. Gherkin feature scenarios
create everything in the run space; on this process target `{space}` is
the top space. Run Pods reach the servers through the
gherkin feature scenario's HTTPS front.

## Evidence

The run directory's `result.json`, `readiness.json`, `cleanup.json`, the
reports under `evidence/`, among them a failed run's
`local-k3s-cluster-kubernetes-failure.log` read with `kubectl`, the
controls' `controls.json`, and covered profiles under `coverage/`. CI
uploads them as `evidence-local-machine-kubernetes-worker-execution` and
the coverage as `cover-local-machine-kubernetes-worker-execution`, which
merges with the rest of the pull request's coverage for the gate.
Terraform state, plans, private variables and TLS keys never leave the
runner.

## Cleanup and readback

Every exit path destroys the root, then reads back an empty state and no
container, volume or network with the run's `io.infraweave.lab.*` owner
labels. Private keys, the saved plan and the kubeconfig are deleted only
after absence is verified. A second `down` verifies absence again.

## Pass, skip and fail rules

- Pass: at least one gherkin feature scenario and step ran, every step
  passed, the controls passed, and cleanup readback is clean.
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
