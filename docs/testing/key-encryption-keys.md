# key-encryption-keys

## What it proves

That the key providers work on real keys: the `gcpkms` and `azurekv` KEK
providers and the `awskms`, `gcpkms` and `azurekv` signers, RSA
included on Key Vault, in the `TestE2E…Live` go test functions
(`TestE2EGCPKMSLive` and `TestE2EAzureKVLive` of the KEK providers;
`TestE2EAWSKMSLive`, `TestE2EGCPKMSLive`, `TestE2EAzureKVLive` and
`TestE2EAzureKVLiveRSA` of the signers).

**Kind.** `TestE2E`, on outside infrastructure: real keys.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `aws` | none | `bootstrapped-cloud-resources` | not built |
| `azure` | none | `bootstrapped-cloud-resources` | not built |
| `gcp` | none | `bootstrapped-cloud-resources` | not built |

No workflow runs the `TestE2E…Live` go test functions today.

## Run trigger cadence

`weekly-if-changed` on `main`, each run approved once by a maintainer,
and skipped when nothing the capability profile covers changed since its
last pass; `pre-release` and `manual-dispatch` always run, and their
pre-release runs post the statuses the release waits for
([before a release](cross-cloud-workers.md#before-a-release)).

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never: pull requests run the KEK and signer contracts on Vault, and the Google and Azure KMS checks on recorded HTTP fixtures |
| `main-publish`, `nightly-if-changed` | nothing |
| `weekly-if-changed`, `pre-release`, `manual-dispatch` | `key-encryption-keys` on all three clouds, approved |

## Provisioned test infrastructure and prerequisites

[`bootstrapped-cloud-resources`](provisioned-test-infrastructure.md#bootstrapped-cloud-resources):
the one-time root `kek/<cloud>` in each cloud's dedicated account,
applied through [bootstrap](bootstrap.md), which holds the KEK and
signing keys. Bootstrap writes its outputs as the `INFRAWEAVE_TEST_*`
secrets of the GitHub environment `kek-cloud`. <!-- vocabulary:allow -->

The run takes its cloud identity from that environment: GitHub's OIDC
token, issued in it, federates to the identity the secrets name. No key
is stored. The environment admits only `main` and names the maintainer
as required reviewer. No cloud deployment, cluster or root is applied for
a run. No cloud is optional.

## Entry point

```sh
# target, not built: no capability profile file names it yet
infraweave-lab run --hosting-environment aws|azure|gcp --capability-profile key-encryption-keys
```

No Make target or CI job calls it yet.

## System under test

The KEK providers and the signers, as Go packages built with `-cover`,
against the real cloud key services. No server runs.

## Evidence

Per cloud: the `go test` log and the run's result. Account,
subscription and project IDs are redacted. The run's coverage merges into
`main`'s coverage baseline.

## Cleanup and readback

None: a run creates no key; it uses the keys `kek/<cloud>` holds.

## Pass, skip and fail rules

- Pass: every check passes on every cloud.
- Fail: a cloud's secret is missing (the test names the variable it
  reads), a sign-in fails, or any check fails. A missing prerequisite
  never passes and never skips.
- Skip: none.
- A failure opens an issue for that cloud, or comments on the open one.
  It never blocks a merge.

## Cost and approval

Billed to the dedicated cloud accounts: KMS operations, with no standing
resource beyond the one-time roots. A maintainer approves each run once
in its environment.

## Owning tickets

- SAFETY-10 ([#1254](https://github.com/weaveplatform/infraweave/issues/1254)):
  a CI identity for each key-encryption root, trusted only by its
  environment.
- CLOUD-17b ([#1260](https://github.com/weaveplatform/infraweave/issues/1260)):
  `key-encryption-keys` on each cloud hosting environment.
- TAXONOMY-08b ([#1185](https://github.com/weaveplatform/infraweave/issues/1185)):
  the cloud GitHub environments' names.
