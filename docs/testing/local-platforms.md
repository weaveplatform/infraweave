# Local platforms

## What it proves

That the scenarios pass against Terraform-owned services rather than
testcontainers, and that Kubernetes workers run real runs in Pods:

- **`policies`** on `local-docker-services`: real Rego V0 and V1,
  approvals, warnings, flags, isolation and limits (`@policy-workflows`).
- **`kubernetes`** on `local-k3s-cluster`: an owned k3s API, node
  and namespace, the worker CRDs, replicated `infraweave worker-controller`
  processes against two servers, and runs executed in Pods
  (the `kubernetes-worker-execution` placement tag group).

**Kind.** `TestE2E`, on the runner: `infraweave-lab` provisions each
platform on the runner's Docker, and nothing outside the runner is
needed. `TestE2EFeatures` runs the suites' feature files against servers
started from the build; a missing prerequisite fails it.

## Trigger and cadence

Pull requests when selected, and locally. A push to `main` runs no tests.

## Selection

| Where | What runs |
|---|---|
| Pull request | a suite `infraweave-lab plan` selects: one whose covered packages, suite file, Terraform root or features change |
| Push to `main`, nightly, weekly | nothing |

## Platform and prerequisites

`ubuntu-latest` with Docker, and Terraform at the release
`test/deps/tools.go` pins. `local-docker-services` applies the Docker services
root, `test/terraform/local-docker-services`, with the `kreuzwerker/docker`
provider: PostgreSQL, RustFS and TLS Gitea on an owned network, each
published to a random `127.0.0.1` port. The root adds Dex and the server
container only for the `deployed` suite, whose onboarding alone signs in
through Dex ([deployed-target.md](deployed-target.md)); these suites'
scenarios use the seeded tenant keys. `local-k3s-cluster` adds k3s at the `ImageK3s` digest, privileged,
with its image-pulling add-ons off. Nothing is optional.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile policy-workflows --provisioned-test-infrastructure local-docker-services --fips --directory <new dir>
infraweave-lab run --hosting-environment local-machine --capability-profile kubernetes-worker-execution --provisioned-test-infrastructure local-k3s-cluster --fips --directory <new dir>
# provision and write acceptance.json
infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows --directory <new dir>
infraweave-lab down --directory <dir>              # destroy and read back; safe to repeat
infraweave-lab verify --directory <dir>    # readiness, state ownership and owned resources, without provisioning
infraweave-lab controls kubernetes --directory <new dir>   # the cluster's failure controls on two owners
```

The quality gate and `make accept` call `infraweave-lab run`;
`TestE2EFeatures` runs the features.

`verify` checks a deployment on the infrastructure its manifest names; on
`local-k3s-cluster` it adds the cluster control the acceptance suite attaches
with: each container running, labelled with the owner and publishing its
endpoint's port, and the run's kubeconfig reaching `/readyz`, one Ready
node and the namespace annotated with the owner. `controls` provisions
two owners and requires both to verify, a manifest naming the other owner
to fail attachment, a cleanup journal naming the other owner to be
refused before destroy, a paused cluster to fail `verify` and the same
cluster to verify again once resumed, and destroying and cleaning the
first owner twice to verify absence while the second still verifies. It
destroys both owners on every exit path and writes `controls.json`.

The directory must be new; an existing one is never adopted. Preflight
fails, naming the prerequisite, before anything is applied: a Docker CLI
that reaches no daemon, a Terraform other than the pinned release, a
missing services root, or a suite file that declares a provider optional.

## System under test

Servers A and B, launchers and worker controllers built from the checkout
with `-cover`, started by the harness as host processes against the
deployment manifest the platform writes. Scenarios create everything in
the run space; on this process target `{space}` is the top space. Run
Pods reach the servers through the scenario's HTTPS front.

## Evidence

The run directory's `result.json`, `readiness.json`, `cleanup.json`, the
reports under `evidence/`, among them a failed `local-k3s-cluster` run's
`local-k3s-cluster-kubernetes-failure.log` read with `kubectl`, and covered
profiles under `coverage/`. CI uploads them as
`evidence-local-machine-<capability-profile>` and the coverage as
`cover-local-machine-<capability-profile>`,
which merges with the rest of the pull request's coverage for the gate.
The run, with `--record-features`, also writes the suite's entry in the
feature map, which CI uploads as
`features-local-machine-<capability-profile>` for the `maps`
job.
Terraform state, plans, private variables and TLS keys never leave the
runner.

## Cleanup and readback

Every exit path destroys the root, then reads back an empty state and no
container, volume or network with the run's `io.infraweave.lab.*` owner
labels. Private keys, the saved plan and the kubeconfig are deleted only
after absence is verified. A second `down` verifies absence again.

## Pass, skip and fail rules

- Pass: at least one scenario and step ran, every step passed, and
  cleanup readback is clean.
- Fail: an empty selection, a skipped or undefined step, a failed
  readiness check, which the error names, or a failed cleanup, which keeps
  the private journal.
- Nothing skips: a missing prerequisite fails the run.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- #1033: the quality gate and `make accept` call `infraweave-lab run`,
  the `test/terraform/local-docker-services` root, `{space}`, and the old helper
  and Python go.
- #1046: Dex in the `local-docker-services` root.
