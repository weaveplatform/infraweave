# Cloud bootstrap

Status: target strategy, owned by the new LAB-15 ticket, blocked by LAB-02 #1021; today a maintainer applies the one-time roots by hand with local state on one machine, and copies their outputs into GitHub environment secrets by hand.

## What it proves

That the cloud suites' foundations exist, match the committed roots, and
feed the suites' secrets. The one-time roots under
`test/terraform/platform` are:

| Root | Creates | Feeds |
|---|---|---|
| `landing-zone/<cloud>` | the dedicated AWS account in the Organization, Azure subscription or Google project | every other root's account input |
| `dns/<cloud>` | the lab zones under `infraweave-lab.weaveplatform.run` | the platform roots' zone inputs |
| `workers-identity/<cloud>` | the CI identity the `workers-cloud` environment federates to | the `WORKERS_*` secrets |
| `objectstore/<cloud>` | the bucket and the writer and deleter identities | the `OBJECTSTORE_*` secrets of `objectstore-cloud` |
| `kek/<cloud>` | the KEK and signing keys | the `kek-cloud` suite's `INFRAWEAVE_TEST_*` values |

## Trigger and cadence

By a maintainer: once per root, and again when a root's configuration
changes. The weekly and pre-release cloud suites depend on it.

## Selection

| Where | What runs |
|---|---|
| Pull request, merge queue | `make labs-cloud`: `terraform validate` of every root against its committed lock file |
| Nightly, weekly | nothing applies; the cloud suites' preflight fails when a root's output or secret is missing |

## Platform and prerequisites

- **State.** Each root's state lives in one remote, versioned, locked
  state bucket in the AWS lab management account, under a key per root.
  The bucket's name and its locking are decided in the LAB-15 ticket.
- **Order.** `landing-zone` first; then `dns/azure` and `dns/google`,
  then `dns/aws` with their name servers; then `workers-identity`,
  `objectstore` and `kek` in the account the landing zone creates.
- **Credentials.** The maintainer's own: the management account's
  credentials for `landing-zone/aws`, then the `infraweave-lab` profile of
  the `infraweave-lab-operator` user for the other AWS roots; `az login`;
  `gcloud auth application-default login`.
- **Inputs.** Each root's `terraform.tfvars`, which stays out of the
  repository.

## Entry point

```sh
infraweave-lab bootstrap <root>     # such as landing-zone/aws or objectstore/google
```

It runs preflight (credentials resolve to the expected account, the
backend is reachable, the lock file is unchanged), writes a saved plan,
applies it only after the maintainer confirms, then writes the GitHub
environment secrets from the root's outputs with `gh secret set --env`.

### Runbook

These steps stay manual, and the runbook in `test/terraform/platform`
lists them:

- the organization's registrar delegates `infraweave-lab.weaveplatform.run`
  to `dns/aws`'s name servers, once;
- the `infraweave-lab-operator` IAM user in the management account, with
  only `sts:AssumeRole` and `sts:TagSession` on the lab account's
  `OrganizationAccountAccessRole`, and its one access key in the
  maintainer's local profile;
- the GitHub App of the VCS lab organization.

## System under test

The committed Terraform roots and the cloud accounts they configure. No
infraweave runs.

## Evidence

The saved plan's summary and the list of secrets written, with no value
printed. The state bucket's versions keep each apply's state.

## Cleanup and readback

None: the one-time roots outlive every suite. How a root is destroyed is
decided in the LAB-15 ticket.

## Pass, skip and fail rules

- Pass: the apply succeeds and every secret the root feeds is written.
- Fail: preflight fails, the plan changes the lock file, the apply fails,
  or a secret cannot be written.
- Skip: none.

## Cost and approval

The standing resources: the lab zones, the buckets and the keys. The
maintainer confirms every apply.

## Owning tickets

- LAB-02 #1021: bounded commands and owned Terraform stages.
- LAB-15: remote state, `infraweave-lab bootstrap <root>`, secrets from
  outputs, and the runbook.
