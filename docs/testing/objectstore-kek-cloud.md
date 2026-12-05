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
release and on dispatch, both always run.

To verify cleanup after a failure, dispatch either workflow and select a
cloud under `failure-cloud`. Enable `force-failure` on `objectstore-cloud`.
The selected job fails after Terraform provisions its fixture. Cleanup
still runs and publishes its readback alongside the failed result.

To verify missing credentials, select a cloud under `missing-config-cloud`.
The workflow checks only that cloud and fails before installing tooling or
authenticating. Its log names the missing `LAB_FIXTURE_CONFIG_<CLOUD>`.
The check uses the existing environment approval and leaves its stored
secrets in place.

## Selection

| Where | What runs |
|---|---|
| Pull request | never: pull requests run the contracts on RustFS, fake-gcs-server, Azurite, moto and Vault, and the Google and Azure KMS cases on recorded HTTP fixtures |
| Push to `main`, nightly | nothing |
| Weekly when changed, release, dispatch | `objectstore-cloud` and `kek-cloud` on all three clouds, approved |
| Dispatch with a missing-config check | the selected cloud's credential check, approved |

## Platform and prerequisites

Each run provisions a fixture in a dedicated cloud account. The
[bootstrap](bootstrap.md) foundations provide the standing account,
project or subscription and identity federation. Azure also uses a
standing resource group and Google Cloud KMS uses a standing key ring.
The fixture roots grant the test identities access to the specific
resources of the run.

Run with the selected cloud's provisioner credentials. Each test
identity gets its own AWS profile, Google ADC file or Azure CLI
configuration directory. The state profile accesses the existing
management bucket. No cloud is optional when the release calls for all
three.

## Entry point

```sh
infraweave-lab run objectstore-cloud --cloud aws --cloud-inputs aws=/absolute/objectstore-aws.json
infraweave-lab run kek-cloud --cloud google --cloud-inputs google=/absolute/kek-google.json
```

The input file is a mode-0600 JSON object with `identifiers`, `variables`
and `identities`. The fields in `identifiers` select where the fixture is
created and verified. The `variables` identify which standing principals
receive grants. The `identities` values reference credentials already
configured for those principals. Each identity must reference its own
profile, file, or directory. Two paths to the same file or directory fail
preflight.

| Cloud | Identifiers | Object-store variables | KEK and signer variables | Credential reference |
|---|---|---|---|---|
| AWS | `account_id`, `region` | `test_roles` with writer and deleter role ARNs | `tester_role` and `provisioner_role` with their role ARNs | AWS profile name |
| Azure | `tenant_id`, `subscription_id`, `location`, `resource_group_name` | `test_principals` with writer and deleter principal IDs and `test_role_ids` with their ARM role definition IDs | `tester_principal_id` | Absolute path to a private Azure CLI config directory |
| Google | `project_id`, `project_number`, `location` | `test_service_accounts` with writer and deleter emails and `test_roles` with their custom role IDs | `key_ring` resource ID and `tester_service_account` email | Absolute path to a private Google ADC file |

The keys of `identities` are `writer` and `deleter` for
`objectstore-cloud`, and `tester` for `kek-cloud`. The CLI checks that
every selected Go test passed under each of its required identities.

Each protected environment has its own `LAB_FIXTURE_CONFIG_AWS`,
`LAB_FIXTURE_CONFIG_AZURE` and `LAB_FIXTURE_CONFIG_GOOGLE` secrets. Each
contains `identifiers` and `variables` from the table and the
`provisioner` role ARN, client ID or service account email. The Google
config also holds `workload_identity_provider`. The Azure config holds
`test_clients.first` and, for the object-store suite, `test_clients.second`
with the respective client IDs. The workflow authenticates these
identities with GitHub OIDC and writes the private input file for the CLI.
`LAB_FIXTURE_RUN_STATE_ROLE` identifies the role scoped to the fixture
state keys in the management bucket.

The `objectstore-identity` and `kek-identity` bootstrap roots assemble and
write the configuration secrets from their identity outputs.

## System under test

The object store drivers (`s3`, `gcs`, `azureblob`), the KEK providers and
the signers, as Go packages built with `-cover`, against the real cloud
services. No server runs.

## Evidence

Each run writes the scrubbed `go test` log for each identity, the
provider cleanup evidence and the suite result under `evidence/`.
The workflow checks that the result passed on a clean checkout of the
requested commit for that suite and cloud. Coverage profiles live under
`coverage/`. The coverage gate incorporates the latest passing profile for
each suite and cloud and discards blocks from Go files changed since that run.

## Cleanup and readback

The Go lab applies `objectstore/<cloud>/run` or `kek/<cloud>/run` with its
own locked key in the encrypted management bucket. It saves the exact
inputs before apply and the provider resource IDs before destroy. The
local receipt is written before the remote journal so an interrupted
journal write can still be followed up by the workflow's cleanup step.
Terraform must report empty state. Provider reads must confirm deletion
of the buckets and storage accounts and confirm that each key or vault
is gone or scheduled for automatic deletion. Google KMS retains the
logical key metadata when Terraform schedules its versions for
destruction.

The lab retires the private recovery records after that proof. The
workflow stops fixture execution with 30 minutes left in the job for
teardown and evidence upload. It retries teardown after a failure or
cancellation if the run's receipt is still available on the runner.
Recover after runner loss
from the original checkout with `infraweave-lab down
--owner <owner> --directory <new-or-empty-directory>`. Use the original
state bucket and the provisioner identity for the selected cloud. The lab
matches the receipt and journal on checkout, suite, cloud and backend
before using Terraform state.
If the runner left a lock, see the lock recovery procedure under
[`infraweave-lab down`](infraweave-lab.md#infraweave-lab-down).

## Pass, skip and fail rules

- Pass: every case passes on every cloud, as each identity.
- Fail: a cloud's secret is missing, a sign-in fails, or any case fails.
  A missing prerequisite never passes and never skips.
- Skip: none.
- A failure opens an issue for that cloud, or comments on the open one. It
  never blocks a merge.

## Cost and approval

The dedicated cloud account pays for the fixture while it runs and
while provider destruction is pending. A maintainer approves each
protected workflow run in its environment.

## Owning tickets

- #1028: the `objectstore-cloud` and `kek-cloud` suites, the names of
  their `TestE2E` tests and the `--cloud` flag, and the workflow calling
  `infraweave-lab run`. The
  [cloud suite decisions](managed-cloud-platform.md#cloud-suite-decisions)
  describe the `kek-cloud` environment and its inputs.
