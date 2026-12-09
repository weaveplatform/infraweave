# Cloud bootstrap

## What it proves

That the cloud capability profiles' foundations exist, match the
committed roots, and feed their secrets. The one-time roots under
`test/terraform/cloud` are:

| Root | Creates | Feeds |
|---|---|---|
| `state/aws` | the state bucket every other root keeps its state in, and each cloud run's state under `runs/` | every root's backend |
| `landing-zone/<cloud>` | the dedicated AWS account in the Organization, Azure subscription or Google project | every other root's account input |
| `dns/<cloud>` | the DNS zones under `infraweave-lab.weaveplatform.run` | the cloud deployments' zone inputs |
| `workers-identity/<cloud>` | the CI identity the `workers-cloud` environment federates to and, on AWS, the run-state role | the `WORKERS_*` secrets | <!-- vocabulary:allow -->
| `objectstore/<cloud>` | the bucket and the writer and deleter identities | the `OBJECTSTORE_*` secrets of `objectstore-cloud` | <!-- vocabulary:allow -->
| `kek/<cloud>` | the KEK and signing keys | the `kek-cloud` environment's `INFRAWEAVE_TEST_*` secrets | <!-- vocabulary:allow -->
| `budget-alerts/<cloud>` | budgets that alert the maintainer on the dedicated account's spend | nothing reads it |

## Trigger and cadence

By a maintainer: once per root, and again when a root's configuration
changes. The weekly and pre-release cloud capability profiles depend on it.

## Selection

| Where | What runs |
|---|---|
| Pull request | `make terraform-validate-cloud-roots`: `terraform validate` of every root against its committed lock file, without its backend; `TestUnit` tests of `internal/devtools/lab/bootstrap` with a fake runner, a fixture root and fake AWS and GitHub APIs on chi |
| Push to `main`, nightly, weekly | nothing applies; the cloud capability profiles' preflight fails when a root's output or secret is missing |

## Platform and prerequisites

- **State.** `state/aws` creates the S3 bucket `infraweave-lab-tfstate`
  in `eu-north-1`, in the AWS management account: versioned,
  encrypted, with public access blocked, and a policy that denies every
  principal but the `infraweave-lab-operator` user and the
  `admin_principal_arns` its `terraform.tfvars` names, and every request
  without TLS. The run-state role from `workers-identity/aws` is admitted
  to `runs/*` alone; there a lifecycle rule expires noncurrent versions
  after 14 days and aborts incomplete uploads after a day, and the cloud
  runs keep each run's state and journal. Each root's `s3` backend
  names that bucket, the key
  `<root>/<cloud>/terraform.tfstate`, S3-native locking (`use_lockfile`),
  encryption and the profile `infraweave-lab`, so the backend signs in
  as the operator whatever credentials the root's provider uses. The
  Azure and Google roots keep their state in the same bucket.
- **Order.** `state/aws` first; then `landing-zone`; then `dns/azure` and
  `dns/google`, then `dns/aws` with their name servers; then <!-- vocabulary:allow -->
  `workers-identity`, `objectstore` and `kek` in the account the
  landing zone creates, with `budget-alerts` after the landing zones; then `state/aws` again, with the run-state role's
  ARN from `workers-identity/aws`, so the bucket admits it.
  `test/terraform/cloud/bootstrap.yaml` lists each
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
  `workers-cloud`, `objectstore-cloud` and `kek-cloud`. <!-- vocabulary:allow -->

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
- the GitHub environments and their required reviewers.

**1. The operator.** In the management account, as its administrator,
create the user and its key before the state bucket, whose policy names
it:

```sh
aws iam create-user --user-name infraweave-lab-operator
aws iam create-access-key --user-name infraweave-lab-operator   # into the profile:
aws configure --profile infraweave-lab
```

Once `landing-zone/aws` exists, give it `assume-lab`, with the dedicated <!-- vocabulary:allow -->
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
| `landing-zone/google`, `dns/google`, `workers-identity/google`, `objectstore/google`, `kek/google` | `gcloud auth application-default login` | <!-- vocabulary:allow -->

**4. The environments.** `workers-cloud`, `objectstore-cloud` and <!-- vocabulary:allow -->
`kek-cloud` each admit only `main` and name the maintainer as required <!-- vocabulary:allow -->
reviewer, so each run is approved once. A maintainer creates each one that
is missing, then adds the reviewer under the environment's settings:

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
infraweave-lab bootstrap budget-alerts/aws --directory ~/infraweave-lab-bootstrap/budget-alerts-aws
infraweave-lab bootstrap budget-alerts/azure --directory ~/infraweave-lab-bootstrap/budget-alerts-azure
infraweave-lab bootstrap budget-alerts/google --directory ~/infraweave-lab-bootstrap/budget-alerts-google
infraweave-lab bootstrap objectstore/aws  --directory ~/infraweave-lab-bootstrap/objectstore-aws
infraweave-lab bootstrap --check
```

A root already applied plans no change, skips the prompt and writes the
same secrets again. `--check` lists what is still missing, such as
`WORKERS_<CLOUD>_INPUTS`, which is set by hand with `gh secret set
WORKERS_AWS_INPUTS --env workers-cloud < inputs.json`. <!-- vocabulary:allow -->

`budget-alerts/aws` needs the e-mail addresses in its `terraform.tfvars` (`notification_emails`), which stays out of the repository, and the dedicated account's `landing_zone_role_arn`. It writes no secret. `--check` also prints, per root, `<root>: applied` or `<root>: not applied (no state at <key>)`, so an unapplied root is visible; it reads the state bucket as the `infraweave-lab` profile.

`budget-alerts/azure` needs the same kind of `terraform.tfvars`: `subscription_id`, the dedicated subscription's `landing-zone/azure` `subscription_id` output, and `notification_emails`; `monthly_limit` is set there too when the subscription bills in another currency. Before the apply, `az account show --subscription <subscription_id> --query name` must name the dedicated infraweave subscription: the root applies into whatever subscription it is given. It writes no secret. Azure has no daily budget grain, so this monthly budget and the reaper are the Azure backstop.
`budget-alerts/google` needs `billing_account` (the billing account's ID), `project_id` and `project_number` from `landing-zone/google`'s outputs, and the notification addresses (`notification_emails`, at most five) in its `terraform.tfvars`. The budget is created in the billing account, so the maintainer applies it with `roles/billing.costsManager` on that account. It writes no secret. <!-- vocabulary:allow -->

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

None: the one-time roots outlive every run. A root is destroyed by
hand, as the runbook says.

## Pass, skip and fail rules

- Pass: the apply succeeds and every secret the root feeds is written.
- Fail: preflight fails, the lock file would change, the apply fails,
  or a secret cannot be written.
- Skip: none.

## Cost and approval

The standing resources: the state bucket, the DNS zones, the buckets and
the keys. The maintainer confirms every apply.

## Owning tickets

- CLOUD-09a ([#1202](https://github.com/weaveplatform/infraweave/issues/1202)):
  run state admitted to the state bucket through one run-state role.
- CLOUD-09b ([#1208](https://github.com/weaveplatform/infraweave/issues/1208)):
  per-run Terraform state kept remotely.
- CLOUD-27a ([#1184](https://github.com/weaveplatform/infraweave/issues/1184)):
  the Google Cloud roots, their state keys and their secrets moved to `gcp`.
- CLOUD-27b ([#1226](https://github.com/weaveplatform/infraweave/issues/1226)):
  Google Cloud named `gcp` inside the Terraform roots.
- TAXONOMY-08b ([#1185](https://github.com/weaveplatform/infraweave/issues/1185)):
  the cloud GitHub environments' names.
- SAFETY-04 ([#1203](https://github.com/weaveplatform/infraweave/issues/1203)) to
  SAFETY-06 ([#1205](https://github.com/weaveplatform/infraweave/issues/1205)):
  the reaper identities.
