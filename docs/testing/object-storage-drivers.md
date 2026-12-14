# object-storage-drivers

## What it proves

What the emulators cannot decide, against the real services: decision
0005's object store contract (`objectstoretest`) on Amazon S3, Google
Cloud Storage and Azure Blob Storage, in `TestE2E` go test functions
(`TestE2ES3Cloud`, `TestE2EGCSCloud`, `TestE2EAzureBlobCloud`). It
covers signed URL expiry and tampering on GCS, keyless signing through
IAM `signBlob` and user delegation SAS. It runs as `serve`'s writer
identity, whose delete the cloud must refuse, then as the `scheduler`'s
deleter. `TestUnitObjectstoreGaps` ties each emulator skip to one of the
contract's checks.

**Kind.** `TestE2E`, on outside infrastructure: real buckets.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `aws` | none | `bootstrapped-cloud-resources` | runs, outside `infraweave-lab`: the `aws · object-storage-drivers` job |
| `azure` | none | `bootstrapped-cloud-resources` | runs, outside `infraweave-lab`: the `azure · object-storage-drivers` job |
| `gcp` | none | `bootstrapped-cloud-resources` | runs, outside `infraweave-lab`: the `gcp · object-storage-drivers` job |

## Run trigger cadence

`weekly-if-changed` on `main`, each run approved once by a maintainer,
and skipped when nothing the capability profile covers changed since its
last pass; `pre-release` and `manual-dispatch` always run, and their
pre-release runs post the statuses the release waits for
([before a release](cross-cloud-workers.md#before-a-release)).

Today the workflow runs it every night on `main` (`17 4 * * *`),
whatever changed, and on dispatch.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never: pull requests run the contract on RustFS, fake-gcs-server, Azurite and moto |
| `main-publish`, `nightly-if-changed` | nothing |
| `weekly-if-changed`, `pre-release`, `manual-dispatch` | `object-storage-drivers` on all three clouds, approved |

## Provisioned test infrastructure and prerequisites

[`bootstrapped-cloud-resources`](provisioned-test-infrastructure.md#bootstrapped-cloud-resources):
the one-time root `objectstore/<cloud>` in each cloud's dedicated
account, applied through [bootstrap](bootstrap.md): a bucket that deletes
objects after a day, and the writer and deleter identities. Bootstrap
writes its outputs as the `OBJECTSTORE_*` secrets of the GitHub
environment `object-storage-drivers`.

The run takes its cloud identity from those secrets: GitHub's OIDC
token, issued in that environment, federates to the identities the
secrets name. On AWS it federates through the account's one GitHub OIDC
provider, which `workers-identity/aws` owns; `objectstore/aws` requires
its ARN as `github_oidc_provider_arn` and creates no provider, so the
provider has one owner: `workers-identity/aws` is destroyed after
`objectstore/aws`, never before. No key is stored. The environment admits `main` and
`cloud-run/*` and names the maintainer as required reviewer. No cloud deployment, cluster
or root is applied for a run. No cloud is optional.

## Entry point

```sh
# target, not built: no capability profile file names it yet
infraweave-lab run --hosting-environment aws|azure|gcp --capability-profile object-storage-drivers
# today, per cloud and identity, as the workflow runs it
go test -count=1 -v -run '^TestE2ES3Cloud$' ./internal/platform/objectstore/s3
go test -count=1 -v -run '^TestE2EGCSCloud$' ./internal/platform/objectstore/gcs
go test -count=1 -v -run '^TestE2EAzureBlobCloud$' ./internal/platform/objectstore/azureblob
```

Today the job `<cloud> · object-storage-drivers` of `objectstore-cloud.yml` <!-- vocabulary:allow -->
signs in as the writer, runs the cloud's `go test` with
`INFRAWEAVE_TEST_CLOUD_IDENTITY=writer`, then signs in as the deleter
and runs it again with `deleter`. Its configuration step names every
secret the cloud lacks before any sign-in.

## System under test

The object store drivers (`s3`, `gcs`, `azureblob`) as Go packages,
against the real cloud services. No server runs.

## Evidence

Per cloud: the `go test` log of each identity's run, and the job's
result. Account, subscription and project IDs are masked. The target run
merges its coverage into `main`'s coverage baseline; today's run
collects none.

## Cleanup and readback

Each run writes under its own prefix and deletes it at the end; the
bucket's one-day lifecycle rule clears what a failed run leaves.

## Pass, skip and fail rules

- Pass: every check passes on every cloud, as each identity.
- Fail: a cloud's secret is missing (the configuration step names each
  one, and the test names the variable it reads), a sign-in fails, or any
  check fails. A missing prerequisite never passes and never skips.
- Skip: none.
- A failure opens an issue for that cloud, titled
  `<cloud> · object-storage-drivers failed`, or comments on the open
  one. It never blocks a merge.

## Cost and approval

Billed to the dedicated cloud accounts: object requests, with no standing
resource beyond the one-time roots. A maintainer approves each run once
in its environment.

## Owning tickets

- CLOUD-17a ([#1225](https://github.com/weaveplatform/infraweave/issues/1225)):
  `object-storage-drivers` on each cloud hosting environment, through
  `infraweave-lab`.
- CLOUD-22b ([#1276](https://github.com/weaveplatform/infraweave/issues/1276)):
  one workflow schedules and approves the cloud hosting environments' runs.
- TAXONOMY-08b ([#1185](https://github.com/weaveplatform/infraweave/issues/1185)):
  the cloud GitHub environments' names.
