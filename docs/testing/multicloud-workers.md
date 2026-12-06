# Multicloud workers

## What it proves

That one cloud deployment serves pools on EKS, AKS and GKE at the same
time. The `workers-multicloud` suite runs the same scenario on each
cloud, concurrently, with one cloud's pool unavailable leaving its work
queued while the others complete. The HOST-06 product proof builds on
it:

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

Weekly on a schedule, approved once by a maintainer, and skipped when
nothing the suite covers changed since its last pass. Before every
release and on dispatch, it always runs; its pre-release run posts a
status the release waits for
([before a release](managed-cloud-platform.md#before-a-release)).

## Selection

| Where | What runs |
|---|---|
| Pull request | never |
| Push to `main`, nightly | nothing |
| Weekly when changed, release, dispatch | `workers-multicloud` |

## Platform and prerequisites

The `multicloud` platform applies the cloud deployment,
`test/terraform/cloud/<cloud>`, in the cloud the suite file's `hostCloud`
names (`aws`), then all three clouds' `cloud/workers/<cloud>` stages in
parallel: `cluster/`, a TLS check, `deployment/`. Everything in
[managed-cloud-platform.md](managed-cloud-platform.md#platform-and-prerequisites)
applies to each cloud. Bounds: parallelism 3, a 300-minute TTL, pool
capacity 4 and 16 vCPUs of headroom per cloud. No cloud is optional.

## Entry point

```sh
infraweave-lab run workers-multicloud --fips
```

## System under test

The cloud deployment at its public URL, with the EKS, AKS and GKE pools
attached concurrently under one owner. Onboarding alone signs in through
the runner's Dex, over the tunnel, and writes the tenants' key files; scenarios authenticate with those
key files and create everything in the run space.

## Evidence

The redacted review, result and cleanup records, each run's pool, worker
and cluster, provider deliveries, cloud resource inventories and the
post-destroy absence checks, at exact revisions and image and chart pins.

The coverage the platform copies out of the server's containers and the
workers' Pods before destroying them merges into `main`'s coverage
baseline.

## Cleanup and readback

Per cloud, in parallel: coverage copied out, `deployment/`, then
`cluster/`, then owner readback; the cloud deployment last. A failed
cleanup fails the run.

## Pass, skip and fail rules

- Pass: every cloud executes a nonzero number of real scenarios
  concurrently, every step passes, and cleanup readback is clean. Local
  k3s or sequential single-cloud runs never stand in.
- Fail: a missing cloud, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none. An unlicensed Bitbucket Data Center in the VCS reruns is
  reported as skipped and not counted.

## Cost and approval

Billable: the cloud deployment and three clusters for up to 300
minutes; the job allows 330, so cleanup finishes after the TTL. The `workers-cloud` environment's required reviewers approve
each run once.

## Owning tickets

- #1028: the `multicloud` platform and the `workers-multicloud` suite on
  the deployed target. It is frozen until #1033 has landed and `main` is
  green.
- HOST-06 #759: the product proof, which builds on #1028.
