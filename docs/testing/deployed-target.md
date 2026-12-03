# Deployed target on Docker services

Status: the harness's deployed target exists (ACC-02 #1045); no suite file
names `target: deployed` yet, so no lab run uses it until ACC-03 #1046 adds
the `deployed` suite. `TestAccDeployedServerImagePassesTheDeployedFeaturesAndKeepsNothing`,
in `make accept-native`, runs the `@target:deployed` scenarios outside the
labs against a container of the server image the test builds, on a
PostgreSQL of its own behind an HTTPS front, and reads back that they left
nothing.

## The deployed target in the harness

- `TestE2EFeatures` reads the manifest `INFRAWEAVE_LAB_MANIFEST` names and
  runs on the target its suite file names; without the manifest it fails,
  naming it.
- A deployed target is the manifest's `platform` section: the public URL,
  verified against the system roots and the certificate authority
  `platform.caFile` names, and the tenants' key files, each a private
  JSON object of the key's `id` and `secret`, named `accountAdmin`,
  `noRole`, `otherAccount` and `otherOrg`; `accountAdmin` is required.
- Every step that starts servers A and B gets the deployed server. A
  server with the scenario's own settings, another process mode, the admin
  listener, the database and the browser are refused with
  `ErrProcessOnly`.
- Steps registered with `harness.ProcessOnly` (the operator key, SQL
  seeding and reads, server settings and restarts, clocks, launchers) need
  the process target: a deployed run refuses a selected scenario that
  uses one, naming the step, before any scenario starts.
- Before a scenario's first step, `{prefix}` resolves to `acc-<8 hex>-`,
  `{root}` to the accountAdmin account's top space and `{<tenant>.key}` to each
  key's ID, the tenant named as its key file is; on the process target they are empty, `acme` and the seeded
  keys, so tagged scenarios behave there as before.
- Every POST to `/api/v1/{spaces,stacks,worker-pools,contexts,api-key-role-bindings}`
  answered 201 is recorded; after the scenario the target deletes each,
  newest first, with the accountAdmin key's token and reads it back as 404.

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
