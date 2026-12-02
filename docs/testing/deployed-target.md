# Deployed target on Docker services

Status: target strategy, owned by ACC-01 #1044, ACC-02 #1045 and ACC-03 #1046; today no suite runs against a deployed server: every scenario starts its own servers from the build.

## What it proves

That the server image a release ships behaves as the process target does,
reached only through its public paths. The `deployed` suite runs the
`@target:deployed` features against a server container from the pull
request's or the merge commit's server image, on the `dockerservices`
platform, at no cloud cost.

**Kind.** `TestE2E`, on the runner: `TestE2EFeatures` runs the feature
files against the deployed target on Docker services, the entry point
ACC-02 #1045 adds.

## Trigger and cadence

Every merge queue run, and pull requests the plan selects it for.

## Selection

| Where | What runs |
|---|---|
| Pull request | the `deployed` suite when `infraweave-lab plan` selects it: a covered package, a `@target:deployed` feature, the suite file, the `dockerservices` root or the server image's definition changes |
| Merge queue | always |
| Nightly, weekly | nothing |

## Platform and prerequisites

`ubuntu-latest` with Docker and the pinned Terraform. The `dockerservices`
root adds a server container from the server image beside PostgreSQL,
RustFS and TLS Gitea, configured with the run's PKI and owner labels.
Nothing is optional.

## Entry point

```sh
infraweave-lab run deployed --directory <new dir>
```

## System under test

One deployed `infraweave` server at its URL, TLS verified, onboarded
through the public API (#1032). Steps sign in through the lab's Dex.
Onboarding creates one run space under the root space, named for the
run's owner tag. Steps that address servers A and B both
reach it. Steps that need the operator key, SQL, a restart or a fake
clock are process-only; selection refuses a scenario that uses one on a
deployed target, naming the step, before the run starts.

## Evidence

The same as the other Terraform suites: `result.json`, `readiness.json`,
`cleanup.json` and the reports under `evidence/`, uploaded with the
server image's digest, and the organization, account, root space and
run space IDs onboarding created. Each scenario prefixes every name it
creates.

## Cleanup and readback

Each scenario deletes what it created through the API. The run destroys
the root and reads back no container, volume or network with its owner
label.

## Pass, skip and fail rules

- Pass: at least one scenario ran, every step passed, and cleanup
  readback is clean.
- Fail: a refused process-only step, an empty selection or a failed
  cleanup.
- Nothing skips: a missing prerequisite fails the run.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- ACC-01 #1044: the typed deployment manifest.
- ACC-02 #1045: the deployed target in the harness.
- ACC-03 #1046: the server container, the `deployed` suite and its jobs.
