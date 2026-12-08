# Object store and KEK in the clouds

## What it proves

What the emulators cannot decide, against the real services:

- **`objectstore-cloud`:** decision 0005's object store contract
  (`objectstoretest`) on Amazon S3, Google Cloud Storage and Azure Blob
  Storage, in `TestE2E` tests. It covers signed URL expiry and tampering
  on GCS, keyless signing through IAM `signBlob` and user delegation SAS.
  It runs as `serve`'s writer identity, whose delete the cloud must
  refuse, then as the `scheduler`'s deleter. `TestUnitObjectstoreGaps`
  ties each emulator skip to one of its cases.
- **`kek-cloud`:** the `gcpkms` and `azurekv` KEK providers and the
  `awskms`, `gcpkms` and `azurekv` signers on real keys, RSA included on
  Key Vault, in `TestE2E` tests.

**Kind.** `TestE2E`, on outside infrastructure: real buckets and keys.

## Trigger and cadence

Weekly on `main`, each run approved once by a maintainer, and skipped
when nothing the suite covers changed since its last pass. Before every
release and on dispatch, both always run; their pre-release runs post the
statuses the release waits for
([before a release](managed-cloud-platform.md#before-a-release)).

## Selection

| Where | What runs |
|---|---|
| Pull request | never: pull requests run the contracts on RustFS, fake-gcs-server, Azurite, moto and Vault, and the Google and Azure KMS cases on recorded HTTP fixtures |
| Push to `main`, nightly | nothing |
| Weekly when changed, release, dispatch | `objectstore-cloud` and `kek-cloud` on all three clouds, approved |

## Platform and prerequisites

The one-time roots in each cloud's dedicated account, applied through
[bootstrap](bootstrap.md): `objectstore/<cloud>` (a bucket that deletes
objects after a day, and the writer and deleter identities) and
`kek/<cloud>` (the KEK and signing keys). Bootstrap writes their outputs
as the `OBJECTSTORE_*` secrets of the `objectstore-cloud` environment and
the `INFRAWEAVE_TEST_*` secrets of the `kek-cloud` environment.

The suites take their cloud identity from those environments' secrets:
GitHub's OIDC token, issued in the `objectstore-cloud` or `kek-cloud`
environment, federates to the identities the secrets name. No key is
stored. Both environments admit only `main` and name the maintainer as
required reviewer. No cloud deployment, cluster or root is applied for
these
suites. No cloud is optional.

## Entry point

```sh
infraweave-lab run --hosting-environment aws|azure|gcp --capability-profile object-storage-drivers
infraweave-lab run --hosting-environment aws|azure|gcp --capability-profile key-encryption-keys
```

The capability profile names the Go tests; `infraweave-lab` signs in as each identity
in turn.

## System under test

The object store drivers (`s3`, `gcs`, `azureblob`), the KEK providers and
the signers, as Go packages built with `-cover`, against the real cloud
services. No server runs.

## Evidence

Per cloud: the `go test` log of each identity's run and the suite's
result. Account, subscription and project IDs are redacted. The run's
coverage merges into `main`'s coverage baseline.

## Cleanup and readback

Each `objectstore-cloud` run writes under its own prefix and deletes it at
the end; the bucket's one-day lifecycle rule clears what a failed run
leaves. `kek-cloud` creates no key; it uses the keys `kek/<cloud>` holds.

## Pass, skip and fail rules

- Pass: every case passes on every cloud, as each identity.
- Fail: a cloud's secret is missing (the configuration step names each one,
  and the test names the variable it reads), a sign-in fails, or any case
  fails. A missing prerequisite never passes and never skips.
- Skip: none.
- A failure opens an issue for that cloud, or comments on the open one. It
  never blocks a merge.

## Cost and approval

Billed to the dedicated cloud accounts: object requests and KMS
operations, with no standing resource beyond the one-time roots. A
maintainer approves each run once in its environment.

## Owning tickets

- #1028: the `objectstore-cloud` and `kek-cloud` suites, the names of
  their `TestE2E` tests and the `--cloud` flag, and the workflow calling
  `infraweave-lab run`. It is frozen until #1033 has landed and `main` is
  green.
