# Local platforms

Status: target strategy, owned by LAB-02 #1021, LAB-03 #1022, LAB-05 #1024, LAB-06 #1025 and LAB-14 #1033; today the quality gate's `lab-batch` job runs the `policies` and `kubernetes` batches on every pull request through `test/terraform/lab/labctl.py`, against the `test/terraform/lab/services` root. `infraweave-lab run <suite>`, `up`, `down` and `verify` run the `dockerservices` platform (LAB-05 #1024) and the `kubecluster` platform (LAB-06 #1025) in Go against the same root, which `--root` or `run.root` names until LAB-14 moves it, and `infraweave-lab controls kubernetes` runs the cluster's failure controls; a report-only quality-gate job runs the `kubernetes` suite through the binary beside the Python batch and compares their census; the quality gate moves to them in LAB-14.

## What it proves

That the scenarios pass against Terraform-owned services rather than
testcontainers, and that Kubernetes workers run real runs in Pods:

- **`policies`** on the `dockerservices` platform: real Rego V0 and V1,
  approvals, warnings, flags, isolation and limits (`@policies`).
- **`kubernetes`** on the `kubecluster` platform: an owned k3s API, node
  and namespace, the worker CRDs, replicated `infraweave worker-controller`
  processes against two servers, and runs executed in Pods
  (`kubernetes-lab` partition).

**Kind.** `TestE2E`, on the runner: `infraweave-lab` provisions each
platform on the runner's Docker, and nothing outside the runner is
needed. `TestE2EFeatures` runs the suites' feature files against servers
started from the build; a missing lab prerequisite fails it.

## Trigger and cadence

Pull requests when selected, every merge queue run, and locally.

## Selection

| Where | What runs |
|---|---|
| Pull request | a suite `infraweave-lab plan` selects: one whose covered packages, suite file, Terraform root or features change |
| Merge queue | both suites, always |
| Nightly, weekly | nothing |

## Platform and prerequisites

`ubuntu-latest` with Docker, and Terraform at the release
`test/deps/tools.go` pins. `dockerservices` applies the Docker services
root (`test/terraform/dockerservices`, today `test/terraform/lab/services`)
with the `kreuzwerker/docker` provider: PostgreSQL, RustFS and TLS Gitea
on an owned network, each published to a random `127.0.0.1` port.
`kubecluster` adds k3s at the `ImageK3s` digest, privileged, with its
image-pulling add-ons off. Nothing is optional.

## Entry point

```sh
infraweave-lab run policies --platform dockerservices --fips --directory <new dir>
infraweave-lab up policies --directory <new dir>   # provision and write acceptance.json
infraweave-lab down --directory <dir>              # destroy and read back; safe to repeat
infraweave-lab run kubernetes --platform kubecluster --fips --directory <new dir>
infraweave-lab verify --directory <dir>    # readiness, state ownership and owned resources, without provisioning
infraweave-lab controls kubernetes --directory <new dir>   # the cluster's failure controls on two owners
```

`verify` checks a deployment on the platform its manifest names; on
`kubecluster` it adds the cluster control the acceptance suite attaches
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
deployment manifest the platform writes. Run Pods reach the servers
through the scenario's HTTPS front.

## Evidence

The run directory's `result.json`, `readiness.json`, `cleanup.json`, the
reports under `evidence/`, among them a failed `kubecluster` run's
`kubecluster-kubernetes-failure.log` read with `kubectl`, and covered
profiles under `coverage/`. CI
uploads them as `terraform-<suite>-lab-evidence` and the coverage as
`cover-lab-<suite>`. Terraform state, plans, private variables and TLS keys
never leave the runner.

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

- LAB-02 #1021: bounded commands and owned Terraform stages.
- LAB-03 #1022: reading, diagnosing and cleaning a Kubernetes cluster.
- LAB-05 #1024: the `dockerservices` platform.
- LAB-06 #1025: the `kubecluster` platform.
- LAB-14 #1033: the quality gate calls `infraweave-lab`, and the Python
  goes.
