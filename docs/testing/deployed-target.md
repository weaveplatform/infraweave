# Deployed target on Docker services

## What it proves

That the server image a release ships behaves as the process target does,
reached only through its public paths. The `deployed` suite runs the
`@target:deployed` features against a server container from the pull
request's server image, on the `dockerservices` platform, at no cloud
cost.

**Kind.** `TestE2E`, on the runner: `TestE2EFeatures` runs the feature
files against the deployed target the manifest describes.

## Trigger and cadence

Pull requests the plan selects it for, and locally. A push to `main` runs
no tests.

## Selection

| Where | What runs |
|---|---|
| Pull request | the `deployed` suite when `infraweave-lab plan` selects it: a covered package, a `@target:deployed` feature, the suite file, the `dockerservices` root or the server image's definition changes |
| Push to `main`, nightly, weekly | nothing |

## Platform and prerequisites

`ubuntu-latest` with Docker and the pinned Terraform. The `dockerservices`
root, `test/terraform/dockerservices`, applies PostgreSQL, RustFS, TLS
Gitea, Dex, and the server container with the run's PKI and owner labels.
The suite builds a `-cover` variant from the release Dockerfile and passes
its local image ID to Terraform. The lab's loopback TLS ingress gives the
server and Dex's client a stable callback URL while Docker allocates the
server's port. The onboarding browser connects to Dex's loopback binding
at the same HTTPS issuer that the server reaches over the Docker network.
Nothing is optional.

## Entry point

```sh
infraweave-lab run deployed --directory <new dir>
```

`infraweave-lab run` writes the deployment manifest and runs
`TestE2EFeatures` with `INFRAWEAVE_LAB_MANIFEST` naming it. Without the
manifest, `TestE2EFeatures` fails, naming it.

## System under test

One deployed `infraweave` server at its URL, TLS verified, onboarded
through the public API. Onboarding alone signs in through Dex: it signs
the test user in, as a customer would, creates the organization, the
account and one run space, and writes the tenants' key files. Scenarios
authenticate with those key files only, and create everything in the run
space. The tracked run scenario seeds the deployment's Gitea through its
published endpoint. The server clones the repository over the suite's
Docker network.

The manifest's `platform` section is the deployed target:

- the public URL, verified against the system roots and the certificate
  authority `platform.caFile` names;
- the run space, `platform.runSpace`;
- the tenants' key files, each a private JSON object of the key's `id`
  and `secret`, named `accountAdmin`, `noRole`, `otherAccount` and
  `otherOrg`; `accountAdmin` is required.

Every step that starts servers A and B gets the deployed server. A server
with the scenario's own settings, another process mode, the admin
listener, the database and the browser are refused with `ErrProcessOnly`.
Steps registered with `harness.ProcessOnly` (the operator key, SQL
seeding and reads, server settings and restarts, clocks, launchers) need
the process target: a deployed run refuses a selected scenario that uses
one, naming the step, before any scenario starts.

Before a scenario's first step, `{prefix}` resolves to `acc-<8 hex>-`,
`{space}` to the run space and `{<tenant>.key}` to the ID of the key in
that tenant's key file. On the process target they are empty, the top
space `acme` and the seeded keys, so tagged scenarios behave the same on
both targets.

## Evidence

The same as the other Terraform suites: `result.json`, `readiness.json`,
`cleanup.json` and the reports under `evidence/`, uploaded with the
server image's digest, and the organization, account and run space IDs
onboarding created. Each scenario prefixes every name it creates.

Before `down`, the platform copies each server container's `GOCOVERDIR`
into the run's `coverage/`. That coverage merges with the rest of the
pull request's and feeds the coverage gate.

## Cleanup and readback

Every POST to `/api/v1/{spaces,stacks,worker-pools,contexts,api-key-role-bindings}`
answered 201 is recorded. After the scenario the target deletes each,
newest first, with the accountAdmin key's token, and reads it back as
404. Offboarding deletes the tenant keys and organizations and reads them
back as 404. The platform then stops the server, copies its coverage,
destroys the root and reads back no container, volume or network with its
owner label.

## Pass, skip and fail rules

- Pass: at least one scenario ran, every step passed, and cleanup
  readback is clean.
- Fail: a refused process-only step, an empty selection or a failed
  cleanup.
- Nothing skips: a missing prerequisite fails the run.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- #1046: Dex in the `dockerservices` root, onboarding, the server
  container, the `deployed` suite, its coverage and its job.
- #1033: `TestE2EFeatures` as the only manifest entry point, `{space}`,
  the `test/terraform/dockerservices` root and the gate the suite feeds.
