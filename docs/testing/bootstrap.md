# Cloud bootstrap

## What it proves

That the cloud suites' foundations exist, match the committed roots, and
feed the suites' secrets. The one-time roots under
`test/terraform/cloud` are:

| Root | Creates | Feeds |
|---|---|---|
| `state/aws` | the state bucket every other root keeps its state in | every root's backend |
| `landing-zone/<cloud>` | the dedicated AWS account in the Organization, Azure subscription or Google project | every other root's account input |
| `dns/<cloud>` | the DNS zones under `infraweave-lab.weaveplatform.run` | the cloud deployments' zone inputs |
| `workers-identity/<cloud>` | the CI identity the `workers-cloud` environment federates to | the `WORKERS_*` secrets |
| `objectstore-identity/<cloud>` | the fixture provisioner and the writer and deleter identities | the `LAB_FIXTURE_CONFIG_*` secrets of `objectstore-cloud` |
| `kek-identity/<cloud>` | the provisioner and tester identities and their scoped permissions | the `LAB_FIXTURE_CONFIG_*` secrets of `kek-cloud` |
| `objectstore/<cloud>` | the original bucket and writer and deleter identities | the inventory for legacy resource retirement |
| `kek/<cloud>` | the original KEK and signing keys | the inventory for legacy resource retirement |

## Trigger and cadence

By a maintainer: once per root, and again when a root's configuration
changes. The weekly and pre-release cloud suites depend on it.

## Selection

| Where | What runs |
|---|---|
| Pull request | `make labs-cloud`: `terraform validate` of every root against its committed lock file, without its backend; `TestUnit` tests of `internal/devtools/lab/bootstrap` with a fake runner, a fixture root and fake AWS and GitHub APIs on chi |
| Push to `main`, nightly, weekly | nothing applies; the cloud suites' preflight fails when a root's output or secret is missing |

## Platform and prerequisites

- **State.** `state/aws` creates the S3 bucket `infraweave-lab-tfstate`
  in `eu-north-1`, in the AWS management account: versioned,
  encrypted, with public access blocked. The `infraweave-lab-operator`
  user and the `admin_principal_arns` named in `terraform.tfvars` can
  access standing state over TLS. Each one-time root's `s3` backend names
  that bucket, the key
  `<root>/<cloud>/terraform.tfstate`, S3-native locking (`use_lockfile`),
  encryption and the profile `infraweave-lab`, so the backend signs in
  as the operator whatever credentials the root's provider uses. The
  Azure and Google roots keep their state in the same bucket.
- **Run state.** Setting `run_state_github_oidc_provider_arn` in
  `state/aws` enables the `infraweave-lab-run-state` role. The ARN must
  name the management account's GitHub Actions OIDC provider. The role
  trusts the immutable repository subject for `workers-cloud` by default.
  Add `objectstore-cloud` and `kek-cloud` to `run_state_environments` as their
  main-only rules and required reviewers are put in place. The role's
  S3 permissions cover only `runs/`, including Terraform lockfiles and
  private recovery data. Superseded versions under `runs/` expire after
  seven days. Current recovery objects remain available until verified
  teardown retires them.
- **Order.** `state/aws` first; then `landing-zone`; then `dns/azure` and
  `dns/google`, then `dns/aws` with their name servers; then
  `workers-identity`, `objectstore` and `kek` in the account the landing
  zone creates. `test/terraform/cloud/bootstrap.yaml` lists each
  root's prerequisites, and preflight checks their state is in the
  bucket.
- **Credentials.** The maintainer's own: the management account's
  credentials for `state/aws` and `landing-zone/aws`, then the
  `infraweave-lab` profile of the `infraweave-lab-operator` user for the
  other AWS roots; `az login`; `gcloud auth application-default login`.
  The backend always uses the `infraweave-lab` profile.
- **Inputs.** Each root's `terraform.tfvars`, which stays out of the
  repository.
- **GitHub.** The maintainer's `gh` login, with the right to write the
  repository's environment secrets, and the environments
  `workers-cloud`, `objectstore-cloud` and `kek-cloud`.

## Entry point

```sh
infraweave-lab bootstrap <root>/<cloud>     # such as landing-zone/aws or objectstore/google
infraweave-lab bootstrap --check [<root>/<cloud>]
```

`bootstrap` refuses to run when `CI` or `GITHUB_ACTIONS` is set. Its
preflight names the check that fails: the root's `terraform.tfvars` sets
every variable without a default, the `infraweave-lab` profile signs in
as `user/infraweave-lab-operator` (STS `GetCallerIdentity`), the state
bucket answers `HeadBucket`, each prerequisite's state key answers
`HeadObject`, and the root's GitHub environment exists. Terraform
initializes without changing the lock file and writes a saved plan;
`bootstrap` prints its redacted summary and applies it only after the
maintainer types the root's name at `Type <root>/<cloud> to apply this
plan:`. Anything else, or the end of the input, applies nothing, and no
flag skips the prompt. An empty plan skips the prompt. Then each output
`bootstrap.yaml` maps is read from `terraform output -json`, sealed to
the environment's public key and written through the GitHub API with the
token of `gh auth token`; no value is printed, logged or passed as an
argument.

`bootstrap.yaml` maps every value to an environment secret, never a
variable, because the public repository's logs print variables and the
values name the dedicated cloud accounts. `landing-zone` and `dns` write no
secret; their outputs are the next roots' `terraform.tfvars`, read with
`terraform output` by hand. `WORKERS_<CLOUD>_INPUTS` is assembled by
hand from `workers-identity`'s bounds (see
`test/terraform/cloud/README.md`): `--check`
checks it, and `bootstrap` never writes it.

The `workers-cloud` environment's `WORKERS_RUN_STATE_ROLE` secret is the
`run_state_role_arn` output from `state/aws`. Set it after applying the
run-state role. The workflow uses it through the separate
`worker-run-state` AWS profile.

`--check` applies nothing. It lists, per environment, the mapped and
manual secrets the environment lacks, and exits 1 when any is missing.

### Runbook

These steps stay manual:

- the organization's registrar delegates `infraweave-lab.weaveplatform.run`
  to `dns/aws`'s name servers, once;
- the `infraweave-lab-operator` IAM user in the management account, with
  only `sts:AssumeRole` and `sts:TagSession` on the dedicated AWS account's
  `OrganizationAccountAccessRole`, and its one access key in the
  maintainer's local profile;
- the GitHub App of the VCS test organization;
- the GitHub environments.

**1. The operator.** In the management account, as its administrator,
create the user and its key before the state bucket, whose policy names
it:

```sh
aws iam create-user --user-name infraweave-lab-operator
aws iam create-access-key --user-name infraweave-lab-operator   # into the profile:
aws configure --profile infraweave-lab
```

Once `landing-zone/aws` exists, give it `assume-lab`, with the dedicated
account's ID from `terraform output account_id`:

```sh
aws iam put-user-policy --user-name infraweave-lab-operator --policy-name assume-lab \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["sts:AssumeRole","sts:TagSession"],"Resource":"arn:aws:iam::<dedicated account>:role/OrganizationAccountAccessRole"}]}'
```

**2. The state bucket.** `state/aws` applies on a local backend first,
then moves its state into the bucket it created. `admin_principal_arns`
names the management account's administrators, wildcards allowed, such
as `arn:aws:iam::<management account>:role/aws-reserved/sso.amazonaws.com/*/AWSReservedSSO_AdministratorAccess_*`:

```sh
cd test/terraform/cloud/state/aws
printf 'admin_principal_arns = ["<administrator ARN>"]\n' > terraform.tfvars
printf 'terraform {\n  backend "local" {}\n}\n' > backend_override.tf
AWS_PROFILE=<management administrator> terraform init
AWS_PROFILE=<management administrator> terraform plan -out=state.tfplan
AWS_PROFILE=<management administrator> terraform apply state.tfplan
rm backend_override.tf state.tfplan
AWS_PROFILE=<management administrator> terraform init -migrate-state   # answer yes: the state moves into the bucket
AWS_PROFILE=<management administrator> terraform plan                  # No changes.
rm terraform.tfstate terraform.tfstate.backup
```

**3. Moving a root's local state into the bucket.** A root applied on a
local backend moves its state on the machine that holds its
`terraform.tfstate`, in the order above. The root's
backend block makes `init` offer to copy the local state; then the plan
must show no changes before the local copy goes:

```sh
cd test/terraform/cloud/<root>/<cloud>
terraform init -migrate-state        # answer yes; the backend signs in as the infraweave-lab profile
terraform plan -detailed-exitcode    # exit 0: no changes
rm terraform.tfstate terraform.tfstate.backup
```

with the provider's credentials of each root:

| Root | Run as |
|---|---|
| `landing-zone/aws` | `AWS_PROFILE=<management administrator>` |
| `dns/aws`, `workers-identity/aws`, `objectstore/aws`, `kek/aws` | `AWS_PROFILE=infraweave-lab` |
| `landing-zone/azure`, `dns/azure`, `workers-identity/azure`, `objectstore/azure`, `kek/azure` | `az login` |
| `landing-zone/google`, `dns/google`, `workers-identity/google`, `objectstore/google`, `kek/google` | `gcloud auth application-default login` |

**4. The environments.** `workers-cloud`, `objectstore-cloud` and
`kek-cloud` each admit only `main`. A maintainer creates each one that is
missing:

```sh
gh api -X PUT repos/weaveplatform/infraweave/environments/<environment> \
  -F 'deployment_branch_policy[protected_branches]=false' \
  -F 'deployment_branch_policy[custom_branch_policies]=true'
gh api -X POST repos/weaveplatform/infraweave/environments/<environment>/deployment-branch-policies \
  -f name=main -f type=branch
```

**5. Applying and writing the secrets.** For each root, in order, with
its credentials above:

```sh
infraweave-lab bootstrap landing-zone/aws --directory ~/infraweave-lab-bootstrap/landing-zone-aws
infraweave-lab bootstrap objectstore/aws  --directory ~/infraweave-lab-bootstrap/objectstore-aws
infraweave-lab bootstrap --check
```

A root already applied plans no change, skips the prompt and writes the
same secrets again. `--check` lists what is still missing, such as
`WORKERS_<CLOUD>_INPUTS`, which is set by hand with `gh secret set
WORKERS_AWS_INPUTS --env workers-cloud < inputs.json`.

**Destroying a root.** There is no destroy command. A maintainer
destroys a root by hand, in the reverse of the order above:

```sh
cd test/terraform/cloud/<root>/<cloud>
terraform plan -destroy -out=destroy.tfplan
terraform apply destroy.tfplan
```

`state/aws` refuses to destroy its bucket (`prevent_destroy`), which
holds every root's state and its versions.

## System under test

The committed Terraform roots and the cloud accounts they configure. No
infraweave runs.

## Evidence

`bootstrap`'s directory, `--directory` or a new private temporary one:
the Terraform log, scrubbed of every output value once the outputs are
read, and `bootstrap.json`, the redacted plan summary, whether it
applied, and the names of the secrets written. The saved plan is deleted
when the command ends. The state bucket's versions keep each apply's
state.

## Cleanup and readback

None: the one-time roots outlive every suite. A root is destroyed by
hand, as the runbook says.

## Pass, skip and fail rules

- Pass: the apply succeeds and every secret the root feeds is written.
- Fail: preflight fails, the lock file would change, the apply fails,
  or a secret cannot be written.
- Skip: none.

## Cost and approval

The protected suites provision buckets and keys per run. The state bucket
and standing identities support repeated runs and recovery. Retiring the
legacy billable resources requires the owner's approval and provider
readback. The maintainer confirms every apply.

## Owning tickets

- #1033: the `test/terraform/cloud` paths.
- #1028: the cloud suites the one-time roots feed. The
  [cloud suite decisions](managed-cloud-platform.md#cloud-suite-decisions)
  describe state locking and the `kek-cloud` environment.
