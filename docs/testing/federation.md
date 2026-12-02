# Cloud credentials and federation

Status: target strategy, owned by FED-13 #870, FED-14 #871 and FED-15 #872, all blocked by ACC-04 #1047; today no suite exercises run credentials or OIDC federation on a real cloud, and the `test/terraform/platform/federation/<cloud>` roots do not exist.

## What it proves

That real runs reach a real cloud along each path infraweave offers, on
the cloud's managed worker pool through the deployed platform:

- **OIDC federation:** a run assumes a cloud role that trusts the
  platform's issuer, with tokens the platform signs with its cloud KMS
  key, and a phase that outlives its token federates again with the
  refreshed file;
- **server-assumed credentials:** an integration whose role trusts the
  platform's own cloud identity;
- **worker-assumed credentials:** an integration in worker mode, assumed
  by the pool's workload identity.

Every refusal, such as a role whose condition names another space, is
refused by the cloud itself.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Trigger and cadence

Weekly on a schedule and before every release, with the cloud suites.
Both on dispatch.

## Selection

| Where | What runs |
|---|---|
| Pull request, merge queue | never: pull requests and the queue run run credentials against `awsfake`, `entrafake` and `gcpfake` in the `run-credentials` partition |
| Nightly | nothing |
| Weekly, release | `federation-aws`, `federation-azure` and `federation-google` |

## Platform and prerequisites

The `cloudplatform` applies, in the cloud's dedicated account:
`platform/<cloud>` (the platform scenario), `platform/workers/<cloud>`
(the pool) and `platform/federation/<cloud>` (the relying parties: roles,
trust and one readable value per role, so each run proves which role it
holds). The one-time roots and their secrets come from
[bootstrap](bootstrap.md). No cloud is optional.

## Entry point

```sh
infraweave-lab run federation-aws
infraweave-lab run federation-azure
infraweave-lab run federation-google
```

## System under test

The deployed platform scenario on the cloud, reached at its public URL,
and a real OpenTofu run on the cloud's pool with the cloud's provider
from the registry, in `features/integrations/cloud_federation_<cloud>.feature`.
Sign-in goes through the lab's Dex, and each run gets one run space under
the root space.

## Evidence

The run's journal: exact revisions and image digests, Cucumber counts
with every step passing, the cloud's audit records of each assumed
session (CloudTrail on AWS; the Azure and Google sources are decided in
#871 and #872), and the post-destroy inventory. Account and tenant IDs
are redacted.

## Cleanup and readback

Destroy in reverse: `platform/federation/<cloud>`, the pool, the
platform. Readback by owner tag or label shows no role, provider,
parameter or key the run owned.

## Pass, skip and fail rules

- Pass: every path succeeds with the expected role per phase, every
  refusal is the cloud's, and cleanup readback is clean.
- Fail: a missing credential or quota, any failed step, or a failed
  cleanup.
- Skip: none; a missing prerequisite fails.

## Cost and approval

Billable: the platform scenario, a cluster and the relying parties for
the run's length. A maintainer approves each run once in the
`workers-cloud` environment.

## Owning tickets

- FED-13 #870: AWS.
- FED-14 #871: Azure.
- FED-15 #872: Google.
- ACC-04 #1047: the deployed cloud suites they build on.
