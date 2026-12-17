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
| `aws` | `test/lab/hosting-environments/aws/object-storage-drivers.yaml` | `bootstrapped-cloud-resources` | runs: the `aws · object-storage-drivers` job of `cloud-hosting-environments.yml` |
| `azure` | `test/lab/hosting-environments/azure/object-storage-drivers.yaml` | `bootstrapped-cloud-resources` | runs: the `azure · object-storage-drivers` job of `cloud-hosting-environments.yml` |
| `gcp` | `test/lab/hosting-environments/gcp/object-storage-drivers.yaml` | `bootstrapped-cloud-resources` | runs: the `gcp · object-storage-drivers` job of `cloud-hosting-environments.yml` |

## Run trigger cadence

`weekly-if-changed` on `main`, each Monday (`17 4 * * 1`), each run
approved once by a maintainer. Each hosting environment decides apart:
its job runs only when something its capability profile file covers
changed since its last pass, as `infraweave-lab changed` derives it from
the file. A dispatch, which may name one hosting environment and one
capability profile, always runs what it selects. `pre-release` and `manual-dispatch` always
run, and their pre-release runs post the statuses the release waits for
([before a release](cross-cloud-workers.md#before-a-release)).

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

The capability profile file names those secrets as its `inputs` and as
the variables of its `identities`, `writer` then `deleter`; the job
gives each secret under its own name. The run signs in itself: GitHub's
OIDC token, issued in that environment, federates to the identities the
secrets name, and no workflow step logs in to a cloud. On AWS it
federates through the account's one GitHub OIDC provider, which
`workers-identity/aws` owns; `objectstore/aws` requires its ARN as `github_oidc_provider_arn` and creates no provider, so the
provider has one owner: `workers-identity/aws` is destroyed after
`objectstore/aws`, never before. No key is stored. The environment admits `main` and
`cloud-run/*` and names the maintainer as required reviewer. No cloud deployment, cluster
or root is applied for a run. No cloud is optional.

## Entry point

```sh
infraweave-lab run --hosting-environment aws|azure|gcp --capability-profile object-storage-drivers
```

Preflight names, in one error, every secret the capability profile file
reads that is unset or empty, and fails outside a job that may request
GitHub's OIDC token. For `writer` and then `deleter`, the run signs in
through that token, removes every ambient cloud credential from the
environment, and runs each package of the file, such as
`go test -count=1 -v -run '^TestE2ES3Cloud$' ./internal/platform/objectstore/s3`,
with `GOWORK=off`, the file's inputs, the sign-in's variables and
`INFRAWEAVE_TEST_CLOUD_IDENTITY=<identity>`. The job
`<cloud> · object-storage-drivers` of `cloud-hosting-environments.yml`
runs it with the environment's secrets.

## System under test

The object store drivers (`s3`, `gcs`, `azureblob`) as Go packages,
against the real cloud services. No server runs.

## Evidence

Per cloud, the artifact `cloud-<cloud>-object-storage-drivers-evidence`:
`<identity>.log`, the `go test` log of each identity's phase, with the
value of every variable the capability profile file reads replaced by
the variable's name; `result.json`, with one phase per identity; and
`identities.json`, which names each identity's cloud and variables and
never their values. The sign-in's token and credentials files stay on
the runner. The run collects no coverage: the pull request's runs
against the emulators cover the drivers' statements.

## Cleanup and readback

Each run writes under its own prefix and deletes it at the end; the
bucket's one-day lifecycle rule clears what a failed run leaves.

## Pass, skip and fail rules

- Pass: every check passes on every cloud, as each identity.
- Fail: a cloud's secret is missing (preflight names each one before any
  sign-in), a sign-in fails, or any check fails as either identity; a
  failed `writer` phase ends the run before `deleter`. A missing
  prerequisite never passes and never skips.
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
