# Cloud credentials and federation

## What it proves

That real runs reach a real cloud along each path infraweave offers, on
the cloud's managed worker pool through the cloud deployment:

- **OIDC federation:** a run assumes a cloud role that trusts the
  deployment's issuer, with tokens the server signs with its cloud KMS
  key, and a phase that outlives its token federates again with the
  refreshed file;
- **server-assumed credentials:** an integration whose role trusts the
  server's own cloud identity;
- **worker-assumed credentials:** an integration in worker mode, assumed
  by the pool's workload identity.

Every refusal, such as a role whose condition names another space, is
refused by the cloud itself.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Trigger and cadence

Weekly on a schedule, with the cloud suites, each run approved once by a
maintainer, and skipped when nothing the suite covers changed since its
last pass. Before every release and on dispatch, it always runs.

## Selection

| Where | What runs |
|---|---|
| Pull request | never: pull requests run run credentials against `awsfake`, `entrafake` and `gcpfake` in the `run-credentials` partition |
| Push to `main`, nightly | nothing |
| Weekly when changed, release, dispatch | `federation-aws`, `federation-azure` and `federation-google` |

## Platform and prerequisites

The `aws`, `azure` and `google` platforms apply, in the cloud's dedicated
account, under `test/terraform/cloud`: `<cloud>` (the cloud deployment),
`workers/<cloud>` (the pool) and `federation/<cloud>` (the relying
parties: roles, trust and one readable value per role, so each run proves
which role it holds). The one-time roots and their secrets come from
[bootstrap](bootstrap.md). Everything in
[managed-cloud-platform.md](managed-cloud-platform.md#platform-and-prerequisites)
applies. No cloud is optional.

## Entry point

```sh
infraweave-lab run federation-aws
infraweave-lab run federation-azure
infraweave-lab run federation-google
```

## System under test

The cloud deployment, reached at its public URL, and a real OpenTofu run
on the cloud's pool with the cloud's provider from the registry, in
`features/integrations/cloud_federation_<cloud>.feature`. Onboarding
alone signs in through the runner's Dex, over the tunnel, and writes the tenants' key files; scenarios
authenticate with those key files and create everything in the run
space.

## Evidence

The run's journal: exact revisions and image digests, Cucumber counts
with every step passing, the cloud's audit records of each assumed
session (CloudTrail on AWS; the Azure and Google tickets choose their
sources), and the post-destroy inventory. Account and tenant IDs are
redacted.

The coverage the platform copies out of the server's containers and the
workers' Pods before destroying them merges into `main`'s coverage
baseline.

## Cleanup and readback

Copy out coverage, then destroy in reverse: `federation/<cloud>`, the
pool, the cloud deployment. Readback by owner tag or label shows no role,
provider, parameter or key the run owned.

## Pass, skip and fail rules

- Pass: every path succeeds with the expected role per phase, every
  refusal is the cloud's, and cleanup readback is clean.
- Fail: a missing credential or quota, any failed step, or a failed
  cleanup.
- Skip: none; a missing prerequisite fails.

## Cost and approval

Billable: the cloud deployment, a cluster and the relying parties for
the run's length. A maintainer approves each run once in the
`workers-cloud` environment.

## Owning tickets

- FED-13 #870: AWS.
- FED-14 #871: Azure.
- FED-15 #872: Google.
- #1028: the cloud platforms and deployed cloud suites they build on. It
  is frozen until #1033 has landed and `main` is green; its open
  questions are in
  [managed-cloud-platform.md](managed-cloud-platform.md#open-questions-before-1028-starts).
