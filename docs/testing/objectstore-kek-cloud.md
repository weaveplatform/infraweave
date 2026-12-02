# Object store and KEK in the clouds

Status: target strategy, owned by LAB-14 #1033 LAB-15 #1058 and LAB-16 #1059; today `objectstore-cloud.yml` runs `go test` directly each night and passes a cloud whose secrets are unset, and the KEK and signer `TestAcc*Live` tests run only by hand with a maintainer's credentials.

## What it proves

What the emulators cannot decide, against the real services:

- **`objectstore-cloud`:** decision 0005's object store contract
  (`objectstoretest`) on Amazon S3, Google Cloud Storage and Azure Blob
  Storage, in `TestE2E` tests that LAB-16 #1059 names. It covers signed URL expiry and tampering on
  GCS, keyless signing through IAM `signBlob` and user delegation SAS. It
  runs as `serve`'s writer identity, whose delete the cloud must refuse,
  then as the `scheduler`'s deleter. `TestUnitObjectstoreGaps` ties each
  emulator skip to one of its cases.
- **`kek-cloud`:** the `gcpkms` and `azurekv` KEK providers and the
  `awskms`, `gcpkms` and `azurekv` signers on real keys, RSA included on
  Key Vault, in `TestE2E` tests that LAB-16 #1059 names.

**Kind.** `TestE2E`, on outside infrastructure: real buckets and keys.

## Trigger and cadence

`objectstore-cloud` nightly on `main`; `kek-cloud` weekly on `main` and
before every release, each run approved once by a maintainer. Both on
dispatch.

## Selection

| Where | What runs |
|---|---|
| Pull request, merge queue | never: pull requests and the queue run the contracts on RustFS, fake-gcs-server, Azurite, moto and Vault, and the Google and Azure KMS cases on recorded HTTP fixtures |
| Nightly | `objectstore-cloud` on all three clouds |
| Weekly, release | `kek-cloud` on all three clouds, approved |

## Platform and prerequisites

The one-time roots in each cloud's dedicated account, applied through
[bootstrap](bootstrap.md): `objectstore/<cloud>` (a bucket that deletes
objects after a day, and the writer and deleter identities) and
`kek/<cloud>` (the KEK and signing keys). Their outputs are the
`OBJECTSTORE_*` secrets of the `objectstore-cloud` environment and the
`INFRAWEAVE_TEST_*` variables of the KEK tests. The `cloudplatform`
platform supplies cloud identity through GitHub's OIDC token, federated
to each cloud from the `objectstore-cloud` or `kek-cloud` environment;
no key is stored. No cloud
is optional.

## Entry point

```sh
infraweave-lab run objectstore-cloud [--cloud aws|google|azure]
infraweave-lab run kek-cloud [--cloud aws|google|azure]
```

The suite names the Go tests; `infraweave-lab` signs in as each identity
in turn. The `--cloud` flag is decided in LAB-16 #1059.

## System under test

The object store drivers (`s3`, `gcs`, `azureblob`), the KEK providers and
the signers, as Go packages, against the real cloud services. No server
runs.

## Evidence

Per cloud: the `go test` log of each identity's run and the suite's
result. Account, subscription and project IDs are redacted.

## Cleanup and readback

Each `objectstore-cloud` run writes under its own prefix and deletes it at
the end; the bucket's one-day lifecycle rule clears what a failed run
leaves. `kek-cloud` creates no key; it uses the keys `kek/<cloud>` holds.

## Pass, skip and fail rules

- Pass: every case passes on every cloud, as each identity.
- Fail: a cloud's secret is missing, a sign-in fails, or any case fails.
  A missing prerequisite never passes and never skips.
- Skip: none.
- A failure opens an issue for that cloud, or comments on the open one. It
  never blocks a merge.

## Cost and approval

Billed to the lab accounts: object requests and KMS operations, with no
standing resource beyond the one-time roots. `objectstore-cloud` needs no
approval beyond its environment's `main`-only branch rule. A maintainer
approves each `kek-cloud` run once in its environment, whose name and
secrets are decided in LAB-16 #1059.

## Owning tickets

- LAB-14 #1033: `objectstore-cloud.yml` calls `infraweave-lab`.
- LAB-15 #1058: the one-time roots' remote state and `infraweave-lab bootstrap`,
  which the `kek` state moves with.
- LAB-16 #1059: the `objectstore-cloud` and `kek-cloud` suites, and the
  names of their `TestE2E` tests.
