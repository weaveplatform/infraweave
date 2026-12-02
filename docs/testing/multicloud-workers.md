# Multicloud workers

Status: target strategy, owned by ACC-04 #1047 and HOST-06 #759; today `workers-multicloud` exists as a `labctl.py` batch on dispatch and has never run.

## What it proves

That one platform scenario serves pools on EKS, AKS and GKE at the same
time. ACC-04 delivers the suite: the same scenario on each cloud,
concurrently, with one cloud's pool unavailable leaving its work queued
while the others complete. HOST-06 adds the product proof on top:

- the operator API grants the test organization four private workers,
  and the unchanged Business default of three refuses a fourth;
- pools on every cloud, two in one cluster: selection, capacity, account
  and space isolation, and signed initialization;
- one cloud disrupted: the others continue, and its work stays queued or
  follows loss and recovery, never rerouted; the pool recovers and its
  queued work completes;
- reruns of the GitHub, GitLab, Bitbucket Cloud and Azure DevOps
  [VCS suites](vcs-providers.md), and the run under certified FIPS.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Trigger and cadence

Weekly on a schedule and before every release, approved once by a
maintainer. On dispatch.

## Selection

| Where | What runs |
|---|---|
| Pull request, merge queue | never |
| Nightly | nothing |
| Weekly, release | `workers-multicloud` |

## Platform and prerequisites

The `cloudplatform` applies the platform scenario in the cloud the suite
file names (`aws` today), then all three clouds' `platform/workers/<cloud>`
stages in parallel: `cluster/`, a TLS check, `deployment/`. Everything in
[managed-cloud-platform.md](managed-cloud-platform.md#platform-and-prerequisites)
applies to each cloud. Bounds: parallelism 3, a 300-minute TTL, pool
capacity 4 and 16 vCPUs of headroom per cloud. No cloud is optional.

## Entry point

```sh
infraweave-lab run workers-multicloud --fips
```

## System under test

The deployed platform scenario at its public URL, with the EKS, AKS and
GKE pools attached concurrently under one owner. Sign-in goes through
the lab's Dex, and each run gets one run space under the root space.

## Evidence

The redacted review, result and cleanup records, each run's pool, worker
and cluster, provider deliveries, cloud resource inventories and the
post-destroy absence checks, at exact revisions and image and chart pins.

## Cleanup and readback

Per cloud, in parallel: `deployment/`, then `cluster/`, then owner
readback; the platform last. A failed cleanup fails the run.

## Pass, skip and fail rules

- Pass: every cloud executes a nonzero number of real scenarios
  concurrently, every step passes, and cleanup readback is clean. Local
  k3s or sequential single-cloud runs never stand in.
- Fail: a missing cloud, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none. An unlicensed Bitbucket Data Center in the VCS reruns is
  reported as skipped and not counted.

## Cost and approval

Billable: the platform scenario and three clusters for up to 300
minutes. The `workers-cloud` environment's required reviewers approve
each run once.

## Owning tickets

- ACC-04 #1047: the suite and its deployed scenarios.
- HOST-06 #759: the product proof, blocked by #1047.
