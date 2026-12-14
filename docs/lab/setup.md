# Setting up the cloud test lab for the first time

This guide walks you through building the cloud test lab from nothing, one
command at a time: the AWS state bucket, one dedicated account per cloud,
the DNS zones, the budgets, the identities and keys the cloud capability
profiles use, and the GitHub environment secrets that connect them to the
workflows. For each step it says what the step creates, when to run it, why
later steps need it, the command, what a good result looks like, and what
usually goes wrong.

For reference detail, see the other docs. This guide links to them and
does not repeat them:

- [bootstrap.md](../testing/bootstrap.md): the bootstrap command, its
  preflight, the runbook, renames and destroys.
- [test/terraform/cloud/README.md](../../test/terraform/cloud/README.md):
  what each root creates, its inputs, and which secret each output feeds.
- [`test/terraform/cloud/bootstrap.yaml`](../../test/terraform/cloud/bootstrap.yaml):
  the order the roots apply in, each root's prerequisites, and the mapping
  from outputs to secrets.
- [infraweave-lab.md](../testing/infraweave-lab.md#infraweave-lab-bootstrap):
  the `bootstrap` command's flags and settings.

## Phases

| Phase | What you end up with |
|---|---|
| [0. Prerequisites](#phase-0-prerequisites) | tools, a shell set up for pasting, repository admin |
| [1. Credentials](#phase-1-credentials) | a management administrator, the operator user and its profile, `az` and `gcloud` sign-ins, `gh` |
| [2. Terraform state](#phase-2-terraform-state) | the state bucket every other root keeps its state in |
| [3. Landing zones](#phase-3-landing-zones) | the dedicated AWS account, Azure subscription and Google Cloud project |
| [4. DNS and budgets](#phase-4-dns-and-budgets) | the lab DNS zones, delegated, and the spend alerts |
| [5. GitHub environments](#phase-5-github-environments) | the three environments the secrets go to |
| [6. Capability roots and their secrets](#phase-6-capability-roots-and-their-secrets) | worker identities, object stores and keys, with their secrets written |
| [7. Verify](#phase-7-verify) | `bootstrap --check` passing and a first workflow run |
| [8. Teardown, cleanup and recovery](#phase-8-teardown-cleanup-and-recovery) | how to undo any of it |

The GitHub environments come before the capability roots because
`bootstrap` refuses to apply a root whose environment does not exist.

## How bootstrap runs a root

Every root except `state/aws` is applied with one command, run from the
repository root:

```sh
GOWORK=off go run ./tools/infraweave-lab bootstrap objectstore/aws --directory "$HOME/infraweave-lab-bootstrap/objectstore-aws"
```

In order, `bootstrap`:

1. Refuses to run when `CI` or `GITHUB_ACTIONS` is set.
2. Runs preflight, which stops at the first check that fails and names it:
   - `inputs`: the root's `terraform.tfvars` exists, parses, and sets every
     variable that has no default. A missing file fails even when the root
     has no required variable, so every root needs one, even an empty one.
   - `operator identity`: the `infraweave-lab` AWS profile signs in as
     `user/infraweave-lab-operator`.
   - `state bucket`: `infraweave-lab-tfstate` answers.
   - `prerequisite <root>`: each root that `bootstrap.yaml` lists under
     `requires:` has its state in the bucket.
   - `GitHub sign-in` and `GitHub environment <name>`: these run only for a
     root that writes secrets.
3. Runs `terraform init` (with `-lockfile=readonly`) and `terraform plan`
   in a private directory: `--directory`, or a new temporary directory
   whose path it prints as `bootstrap <root> in <directory>`.
4. Prints a redacted plan summary:

   ```text
   Plan: 9 to add, 0 to change, 0 to destroy.
   aws_iam_openid_connect_provider.github[0]: create
   aws_s3_bucket.objectstore: create
   output bucket: create
   ```

   The first line counts the resources that are created, updated and
   deleted. A replacement shows as `delete, create` and counts in both
   add and destroy. Below it is one line per resource that changes, then
   one line per output that changes. Values are never printed, and
   anything that names an account is redacted.
5. If nothing changes, it prints `No changes; nothing to apply.` and
   applies nothing. Otherwise it asks `Type objectstore/aws to apply this
   plan:`. Only the root's exact name applies the plan. Anything else, or
   the end of the input, aborts with `not confirmed; nothing applied`.
   No flag skips the prompt.
6. For a root that writes secrets, it reads the outputs and writes each
   secret `bootstrap.yaml` maps to the root's GitHub environment, then
   prints `Wrote 4 secrets to object-storage-drivers: OBJECTSTORE_AWS_BUCKET,
   ...`. This also happens when the plan is empty, so running
   `bootstrap` again on a root that is already applied rewrites its
   secrets.
7. Leaves `bootstrap.json`, the summary and the names of the secrets it
   wrote, and a scrubbed Terraform log in the directory, then deletes the
   saved plan.

Which credentials a root's provider uses is up to you, through `AWS_PROFILE`,
`az login` or `gcloud`. The state backend always signs in as the
`infraweave-lab` profile, whatever the provider uses.

## Phase 0: Prerequisites

### 0.1 Tools

- **What:** installs the command-line tools the guide uses.
- **When:** once, before anything else.
- **Why:** `bootstrap` runs Terraform and `gh`, and reads AWS through the
AWS SDK. The other tools check results and read state outputs.

| Tool | Version | Used for |
|---|---|---|
| Go | the release `go.mod` names | `go run ./tools/infraweave-lab` |
| Terraform | 1.16.0 or later (each root's `required_version`) | every root |
| AWS CLI | v2 | profiles, checks, state reads |
| Azure CLI (`az`) | current | `az login` for the Azure roots |
| Google Cloud CLI (`gcloud`) | current | application-default credentials for the Google Cloud roots |
| GitHub CLI (`gh`) | current | the token `bootstrap` writes secrets with |
| `jq`, `dig` | any | reading state outputs, checking DNS |

```sh
go version
terraform version
aws --version
az version
gcloud version
gh --version
jq --version
```

**Expected:** each prints a version. `go version` should match the `go`
line of `go.mod`.

### 0.2 Accounts and rights

- **What:** confirms you hold the rights the roots need.
- **When:** once, before Phase 1.
- **Why:** each landing zone creates or adopts an account, which needs
rights that the operator user never has.

- **AWS:** administrator credentials for a standalone account, which
  `landing-zone/aws` turns into the Organization's management account, or
  for an existing management account.
- **Azure:** an existing subscription that holds nothing but the lab, and
  Owner on it. `kek/azure` and the `workers-identity` and `objectstore`
  roots create role definitions and role assignments.
- **Google Cloud:** an organization or folder you may create projects in,
  a billing account you may link projects to, and
  `roles/billing.costsManager` on that billing account for
  `budget-alerts/gcp`.
- **GitHub:** admin on the repository, so you can create environments and
  write their secrets.
- **DNS:** the right to add NS records for the lab's domain at its
  registrar, or in its parent zone.

### 0.3 Your shell

- **What:** sets up a terminal that the guide's blocks paste into safely.
- **When:** in every new terminal you use for this guide.
- **Why:** macOS's default shell is zsh. It handles a few things differently
from bash, and the commands below allow for that.

- **Run from the repository root.** `go run ./tools/infraweave-lab` and the
  `test/terraform/cloud/...` paths are relative to it. If your shell's
  current directory has been deleted, for example an old worktree, the AWS
  CLI fails with `[Errno 2] No such file or directory`. `cd` back into the
  checkout.
- **Never paste a line with a trailing `# comment`.** Interactive zsh
  doesn't treat `#` as a comment unless `interactivecomments` is set, so it
  passes the comment to the command as arguments. No block in this guide
  has one.
- **Don't keep flags in a variable.** With `P="--profile x --region y"`,
  zsh passes `$P` as one argument and the command rejects it. The guide
  writes flags out in full.
- **Replace placeholders before you paste.** A `<placeholder>` in angle
  brackets is a redirection to the shell. The guide's commands use
  `$VARIABLES` set by `export` lines at the top of each phase. Edit
  those values and paste the rest unchanged. In prose, `<lab-account-id>`
  means the value of `$LAB_ACCOUNT_ID`.

Paste this in every new terminal, after changing `INFRAWEAVE_CHECKOUT` to
your checkout's path, and `GITHUB_REPO` if you set up a lab for another
repository:

```sh
export INFRAWEAVE_CHECKOUT="$HOME/src/infraweave"
cd "$INFRAWEAVE_CHECKOUT"
export GITHUB_REPO=weaveplatform/infraweave
export GOWORK=off
export TF_PLUGIN_CACHE_DIR="$HOME/.terraform.d/plugin-cache"
mkdir -p "$TF_PLUGIN_CACHE_DIR" "$HOME/infraweave-lab-bootstrap"
lab_output() { aws s3 cp "s3://infraweave-lab-tfstate/$1/terraform.tfstate" - --profile infraweave-lab --region eu-north-1 | jq -rc ".outputs.$2.value"; }
```

`TF_PLUGIN_CACHE_DIR` lets every root share one copy of each provider.
Without it, each bootstrap directory downloads its own. `lab_output
<root>/<cloud> <output>` prints one output of an applied root, read
straight from its state in the bucket, without a `terraform init`. It
prints a string as it is, and a list or object as compact JSON. It only
works after Phase 2.

Use an explicit path for the checkout, not `git rev-parse
--show-toplevel`. Outside a checkout, that command finds whatever
repository encloses the current directory.

### 0.4 Fixed names, and a lab for another repository

The code fixes these names. The guide uses them as they are:

| Name | Where it is fixed |
|---|---|
| state bucket `infraweave-lab-tfstate`, region `eu-north-1` | every root's `backend "s3"` block and `bootstrap.yaml` |
| AWS profile `infraweave-lab`, user `infraweave-lab-operator` | every backend block, `bootstrap.yaml`, `state/aws`'s bucket policy |
| state key `<root>/<cloud>/terraform.tfstate` | every backend block and `bootstrap.yaml` |
| environments `managed-cloud-platform`, `object-storage-drivers`, `key-encryption-keys` | `bootstrap.yaml`, the workflows and the identity roots' trust |

S3 bucket names are global across all AWS accounts. If another account
already owns `infraweave-lab-tfstate`, Phase 2 fails with
`BucketAlreadyExists`, and every backend block and `bootstrap.yaml` would
have to name another bucket.

If your repository is not `weaveplatform/infraweave`, you also need to:

- pass `--repo "$GITHUB_REPO"` to every `bootstrap` command. The guide's
  commands already do.
- set the identity roots' trust to your repository. In the
  `terraform.tfvars` of `objectstore/aws`, `objectstore/azure`,
  `workers-identity/aws`, `workers-identity/azure` and
  `workers-identity/gcp`, set `subject` to the token subject your
  repository's jobs carry in that environment. In `objectstore/gcp` and
  `workers-identity/gcp`, set `repository` and `repository_id`. The
  defaults use the form `repo:<owner>@<owner-id>/<repository>@<repository-id>:environment:<environment>`.
  These commands print the IDs and your repository's subject
  customization:

  ```sh
  gh api "repos/$GITHUB_REPO" --jq '.owner.id, .id'
  gh api "repos/$GITHUB_REPO/actions/oidc/customization/sub"
  ```

- set `domain` in `dns/aws`, and `azure.` and `gcp.` below it in
  `dns/azure` and `dns/gcp`, to a domain you control. The defaults name
  the project's own lab zone.

## Phase 1: Credentials

Set these at the top of the phase. Replace each value with your own.

```sh
export MGMT_PROFILE=management-admin
export AZURE_SUBSCRIPTION_ID=00000000-0000-0000-0000-000000000000
export AZURE_TENANT_ID=00000000-0000-0000-0000-000000000000
```

### 1.1 Management account administrator

- **What:** gives you an AWS CLI profile with administrator rights in the
management account.
- **When:** once. Sign in again whenever its session expires.
- **Why:** `state/aws` and `landing-zone/aws` apply as this profile, and
you create the operator user with it. The operator can do almost nothing
in the management account, so administering that account always needs
these separate credentials.

Configure the profile in whichever way your organization signs in, for
example `aws configure sso --profile "$MGMT_PROFILE"` or
`aws login --profile "$MGMT_PROFILE"`. Then confirm which account each
profile reaches:

```sh
aws configure list-profiles
aws sts get-caller-identity --profile "$MGMT_PROFILE"
```

**Expected:** `Account` is the management account's ID, and `Arn` is an
administrator.

**Common failures:**

- `aws login` fails with a 404 in the browser. An expired AWS sign-in
  cookie causes this. Delete the browser's site data for `amazon.com` and
  `aws.amazon.com`, then run `aws login` again.
- `get-caller-identity` shows the wrong account. Two profiles point at the
  same credentials, or `AWS_PROFILE`, `AWS_ACCESS_KEY_ID` or
  `AWS_SESSION_TOKEN` is set in the shell. Run `env | grep '^AWS_'` and
  unset what you didn't mean to set.

### 1.2 The operator user and the `infraweave-lab` profile

- **What:** creates the IAM user `infraweave-lab-operator` in the management
account, with one access key, stored in your local profile `infraweave-lab`.
- **When:** once, before Phase 2. The state bucket's policy names this user,
so the user must exist before the bucket.
- **Why:** `bootstrap`'s preflight requires the `infraweave-lab` profile to
sign in as this user, and every root's backend reads and writes state as
it. After Phase 3 it reaches the lab account through the landing zone's
role. It never gets a console password, and it isn't in any Terraform
state.

```sh
aws iam create-user --user-name infraweave-lab-operator --profile "$MGMT_PROFILE"
aws iam create-access-key --user-name infraweave-lab-operator --profile "$MGMT_PROFILE"
```

Copy `AccessKeyId` and `SecretAccessKey` from the output into the profile.
Leave the region and output format at their defaults:

```sh
aws configure --profile infraweave-lab
aws configure set region eu-north-1 --profile infraweave-lab
aws sts get-caller-identity --profile infraweave-lab
```

**Expected:** `Arn` ends in `:user/infraweave-lab-operator`.

**Common failures:**

- Preflight later reports `operator identity: ... signs in as <something>,
  not user/infraweave-lab-operator`. The profile holds another key. Run
  `aws configure --profile infraweave-lab` again with the operator's key.
- `EntityAlreadyExists`: the user exists already. Use its existing key,
  or delete the old key with `aws iam delete-access-key` and create a new
  one. An IAM user holds at most two keys.

The user gets its one policy, `assume-lab`, in [step 3.2](#32-the-operators-assume-lab-policy-and-a-lab-account-profile),
once the lab account exists.

### 1.3 Azure

- **What:** signs the Azure CLI in to the tenant that holds the lab
subscription.
- **When:** before every Azure root. Sign in again when the token expires.
- **Why:** the `azurerm` provider authenticates through the Azure CLI. Each
Azure root names its subscription through `subscription_id`, so it can't
fall back to whichever subscription the CLI has selected.

```sh
az login --tenant "$AZURE_TENANT_ID"
az account set --subscription "$AZURE_SUBSCRIPTION_ID"
az account show --query '{name:name, id:id, tenantId:tenantId}' --output table
```

**Expected:** the subscription the lab owns, by name and ID. Stop if it
is a subscription that holds anything else: the roots apply into whatever
subscription they are given.

### 1.4 Google Cloud

- **What:** gives Terraform your Google identity through application-default
credentials.
- **When:** before every Google Cloud root. Run it again when the credentials
expire.
- **Why:** the `google` provider uses application-default credentials, not
`gcloud`'s own sign-in.

```sh
gcloud auth login
gcloud auth application-default login
gcloud organizations list
gcloud billing accounts list
```

**Expected:** the organization, or the folder's parent, that the lab
project will live in, and the billing account it will use.

### 1.5 GitHub

- **What:** signs `gh` in as a repository admin.
- **When:** before Phase 5. `bootstrap` reads `gh auth token` each time it
writes secrets.
- **Why:** creating environments and writing their secrets needs admin on
the repository.

```sh
gh auth login
gh auth status
gh api "repos/$GITHUB_REPO" --jq .permissions.admin
```

**Expected:** `true`.

## Phase 2: Terraform state

`bootstrap` doesn't apply `state/aws`. The bucket can't hold its own state
until it exists, so you apply this root by hand: on a local backend first,
then you move its state into the bucket.

Set the management administrator's principal at the top of the phase:

```sh
export ADMIN_PRINCIPAL_ARN=arn:aws:iam::000000000000:role/aws-reserved/sso.amazonaws.com/AWSReservedSSO_AdministratorAccess_0000000000000000
```

### 2.1 The state bucket's inputs

- **What:** writes `state/aws`'s `terraform.tfvars`.
- **When:** once, and again when the set of administrators changes.
- **Why:** the bucket policy denies every principal except the operator and
the ARNs in `admin_principal_arns`, even principals with `s3:*` in their
own policies. If you name the wrong ARN, the operator still works, but your
administrator is locked out of the bucket.

`aws:PrincipalArn` is the IAM role or user, not the assumed-role session
that `get-caller-identity` prints. For SSO, use the role's ARN, with its
`aws-reserved/sso.amazonaws.com/` path. Wildcards are allowed. This prints
the role behind your session:

```sh
aws sts get-caller-identity --profile "$MGMT_PROFILE" --query Arn --output text
aws iam list-roles --path-prefix /aws-reserved/ --profile "$MGMT_PROFILE" --query 'Roles[].Arn' --output text
```

```sh
cat > test/terraform/cloud/state/aws/terraform.tfvars <<EOF
admin_principal_arns = ["$ADMIN_PRINCIPAL_ARN"]
EOF
```

### 2.2 Apply on a local backend

- **What:** creates the bucket, versioned, encrypted, with public access
blocked, and the policy that limits it to the operator and the
administrators, over TLS only.
- **When:** once.
- **Why:** every other root's backend block names this bucket.

```sh
printf 'terraform {\n  backend "local" {}\n}\n' > test/terraform/cloud/state/aws/backend_override.tf
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws init -lockfile=readonly
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws plan -out=state.tfplan
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws apply state.tfplan
```

**Expected:** `Plan: 6 to add, 0 to change, 0 to destroy.`: the bucket,
its ownership controls, public access block, versioning, encryption and
policy. Stop if the plan destroys anything.

**Common failures:**

- `BucketAlreadyExists`: another AWS account owns the name. See
  [0.4](#04-fixed-names-and-a-lab-for-another-repository).
- `MalformedPolicy: Invalid principal`: the operator user doesn't exist
  yet. Do [1.2](#12-the-operator-user-and-the-infraweave-lab-profile)
  first.

### 2.3 Move the state into the bucket

- **What:** moves `state/aws`'s own state to `state/aws/terraform.tfstate`
in the bucket.
- **When:** once, right after 2.2.
- **Why:** the state then lives with every other root's state, versioned and
locked.

```sh
rm test/terraform/cloud/state/aws/backend_override.tf test/terraform/cloud/state/aws/state.tfplan
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws init -migrate-state -lockfile=readonly
```

Answer `yes` when Terraform offers to copy the state. Then confirm nothing
is left to change and delete the local copy:

```sh
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws plan -detailed-exitcode
rm test/terraform/cloud/state/aws/terraform.tfstate test/terraform/cloud/state/aws/terraform.tfstate.backup
aws s3 ls s3://infraweave-lab-tfstate/ --recursive --profile infraweave-lab --region eu-north-1
```

**Expected:** the plan reports `No changes.` and exits 0. The listing
shows `state/aws/terraform.tfstate`, read as the operator.

**Common failures:**

- `AccessDenied` on the listing: the bucket policy doesn't admit the
  caller. The operator is admitted only by its exact ARN in the bucket's
  own account. Check that `infraweave-lab` signs in as the user from 1.2.

From here on, the bucket looks like this. Each root's key is its directory
below `test/terraform/cloud`. During an apply, a `.tflock` object sits
beside the key it locks.

```text
s3://infraweave-lab-tfstate/
  state/aws/terraform.tfstate
  landing-zone/{aws,azure,gcp}/terraform.tfstate
  dns/{aws,azure,gcp}/terraform.tfstate
  budget-alerts/{aws,azure,gcp}/terraform.tfstate
  workers-identity/{aws,azure,gcp}/terraform.tfstate
  objectstore/{aws,azure,gcp}/terraform.tfstate
  kek/{aws,azure,gcp}/terraform.tfstate
```

## Phase 3: Landing zones

Every other root applies into the account a landing zone creates or
adopts. None of them writes a secret. The next roots read their outputs
into their own `terraform.tfvars`.

```sh
export LAB_ACCOUNT_EMAIL=aws-lab@example.com
export GCP_PROJECT_ID=example-lab-project
export GCP_BILLING_ACCOUNT=000000-000000-000000
export GCP_ORG_ID=000000000000
```

### 3.1 `landing-zone/aws`

- **What:** creates the AWS Organization (all features, no trusted services),
an organizational unit, and one member account, `infraweave-lab`, whose
`OrganizationAccountAccessRole` the management account can assume.
- **When:** once, after Phase 2.
- **Why:** every AWS root except `state/aws` applies into this account
through that role, its `role_arn` output.

`email` must be unique across all AWS accounts, and AWS keeps it reserved
after the account closes. `parent_id` is optional.

```sh
cat > test/terraform/cloud/landing-zone/aws/terraform.tfvars <<EOF
email = "$LAB_ACCOUNT_EMAIL"
EOF
AWS_PROFILE="$MGMT_PROFILE" GOWORK=off go run ./tools/infraweave-lab bootstrap landing-zone/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/landing-zone-aws"
```

**Expected:** `Plan: 3 to add, 0 to change, 0 to destroy.` (the
organization, the unit and the account) and four outputs. Type
`landing-zone/aws`. The account takes a few minutes to create. Stop if
the plan destroys anything.

**Common failures:**

- `AlreadyInOrganizationException`, or a plan that would replace an
  Organization: the account already manages one. Import it before you
  bootstrap, and read the next plan closely, because it disables every
  trusted service and policy type the root doesn't list. See
  [the cloud README](../../test/terraform/cloud/README.md).
- `preflight: operator identity`: see 1.2. Preflight always checks the
  `infraweave-lab` profile, even though this root's provider runs as
  `$MGMT_PROFILE`.

Read the outputs. The rest of the guide uses them:

```sh
export LAB_ACCOUNT_ID=$(lab_output landing-zone/aws account_id)
export LAB_ROLE_ARN=$(lab_output landing-zone/aws role_arn)
echo "$LAB_ACCOUNT_ID $LAB_ROLE_ARN"
```

### 3.2 The operator's `assume-lab` policy and a lab account profile

- **What:** lets the operator assume the lab account's administrator role,
and adds a CLI profile, `infraweave-lab-admin`, that does so.
- **When:** once, after 3.1.
- **Why:** every AWS root in the lab account applies as the operator through
`landing_zone_role_arn`, and the checks in this guide read the lab account
through the new profile.

```sh
aws iam put-user-policy --user-name infraweave-lab-operator --policy-name assume-lab --profile "$MGMT_PROFILE" --policy-document "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":[\"sts:AssumeRole\",\"sts:TagSession\"],\"Resource\":\"$LAB_ROLE_ARN\"}]}"
aws configure set role_arn "$LAB_ROLE_ARN" --profile infraweave-lab-admin
aws configure set source_profile infraweave-lab --profile infraweave-lab-admin
aws configure set region eu-north-1 --profile infraweave-lab-admin
aws sts get-caller-identity --profile infraweave-lab-admin --query Account --output text
```

**Expected:** the last command prints `$LAB_ACCOUNT_ID`.

**Common failures:**

- `AccessDenied` on `sts:AssumeRole`: the policy names a different ARN.
  Compare it with `aws iam get-user-policy --user-name
  infraweave-lab-operator --policy-name assume-lab --profile
  "$MGMT_PROFILE"`.

### `landing_zone_role_arn` decides the account

Every AWS root in the lab account (`dns/aws`, `budget-alerts/aws`,
`workers-identity/aws`, `objectstore/aws` and `kek/aws`) takes
`landing_zone_role_arn`. Its default is null, so preflight doesn't
require it:

- **Set:** the provider assumes the role and accepts only the lab account
  (`allowed_account_ids`). The root applies into the lab account.
- **Null or absent:** the provider applies into the account of whatever
  credentials it has. As `AWS_PROFILE=infraweave-lab`, that is the
  management account, as the operator.

If a root is applied one way and later planned the other way, the plan
looks in the other account. It shows "N to add" for everything, because
none of its resources exist there, and as the operator it also fails with
403 `AccessDenied` errors. Set `landing_zone_role_arn` in every AWS root
below, and before you type the root's name, check that the file names the
lab account:

```sh
grep -H landing_zone_role_arn test/terraform/cloud/*/aws/terraform.tfvars
```

On a root that has state, a plan that adds what already exists means it is
looking at the wrong account. Don't type its name. See
[8.4](#84-recovering-a-root-applied-into-the-wrong-account).

### 3.3 `landing-zone/azure`

- **What:** adopts the existing lab subscription by ID and records it and
its tenant. It creates nothing.
- **When:** once, after Phase 2.
- **Why:** every Azure root takes its `subscription_id` output.

```sh
cat > test/terraform/cloud/landing-zone/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
GOWORK=off go run ./tools/infraweave-lab bootstrap landing-zone/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/landing-zone-azure"
```

**Expected:** `Plan: 0 to add, 0 to change, 0 to destroy.` with two
output lines, `subscription_id` and `tenant_id`. The changed outputs
still bring up the prompt. Type `landing-zone/azure` so the state is
written.

### 3.4 `landing-zone/gcp`

- **What:** creates the lab project, linked to the billing account, with no
default network, and enables the APIs the other roots use.
- **When:** once, after Phase 2.
- **Why:** every Google Cloud root takes its `project_id` output, and
`budget-alerts/gcp` also takes `project_number`.

Set exactly one of `org_id` and `folder_id`. The project ID is unique
across Google Cloud and can't be reused for 30 days after deletion.

```sh
cat > test/terraform/cloud/landing-zone/gcp/terraform.tfvars <<EOF
project_id      = "$GCP_PROJECT_ID"
billing_account = "$GCP_BILLING_ACCOUNT"
org_id          = "$GCP_ORG_ID"
EOF
GOWORK=off go run ./tools/infraweave-lab bootstrap landing-zone/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/landing-zone-gcp"
```

**Expected:** one `google_project.lab` and one `google_project_service.lab`
per API to add. Type `landing-zone/gcp`.

**Common failures:**

- `The caller does not have permission` on the project: you need
  `roles/resourcemanager.projectCreator` on the organization or folder,
  and `roles/billing.user` on the billing account.
- An error that the API requires a quota project: run
  `gcloud auth application-default set-quota-project "$GCP_PROJECT_ID"`
  once the project exists, then bootstrap again.

From here on, every Google Cloud root's `project_id` comes from this
root's output, never from gcloud's default project. When gcloud can reach
more than one project, a root whose file names the wrong one applies there
without complaint. Set both values from the state, and confirm the project
is the one you meant:

```sh
export GCP_PROJECT_ID=$(lab_output landing-zone/gcp project_id)
export GCP_PROJECT_NUMBER=$(lab_output landing-zone/gcp project_number)
gcloud projects list --format='table(projectId,name,projectNumber)'
grep -H project_id test/terraform/cloud/*/gcp/terraform.tfvars
```

**Expected:** `$GCP_PROJECT_ID` and `$GCP_PROJECT_NUMBER` match one row of
the list. Every `project_id` the `grep` prints is `$GCP_PROJECT_ID`. Run
the `grep` again before each Google Cloud root you bootstrap.

## Phase 4: DNS and budgets

### 4.1 `dns/azure` and `dns/gcp`

- **What:** creates the Azure zone `azure.<lab-domain>`, in a resource group
of its own, and the Cloud DNS managed zone `gcp.<lab-domain>`.
- **When:** once, after their landing zones, and before `dns/aws`.
- **Why:** `dns/aws` delegates both zones through its `child_zones`, and
`workers-identity/azure` and `workers-identity/gcp` grant record changes
in them.

```sh
cat > test/terraform/cloud/dns/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
cat > test/terraform/cloud/dns/gcp/terraform.tfvars <<EOF
project_id = "$GCP_PROJECT_ID"
EOF
GOWORK=off go run ./tools/infraweave-lab bootstrap dns/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/dns-azure"
GOWORK=off go run ./tools/infraweave-lab bootstrap dns/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/dns-gcp"
```

If you use your own domain, add `domain = "azure.<your domain>"` and
`domain = "gcp.<your domain>"` to these files.

**Expected:** `dns/azure` adds a resource group and a zone. `dns/gcp` adds
the DNS API and a managed zone.

### 4.2 `dns/aws`

- **What:** creates the public Route 53 zone `<lab-domain>` in the lab
account, with an NS delegation for each child zone.
- **When:** once, after 4.1, and again whenever a child zone's name servers
change.
- **Why:** the lab domain is delegated once, to this zone, and the Azure and
Google zones resolve through it. `workers-identity/aws` takes its
`zone_id`.

```sh
export AZURE_NAME_SERVERS=$(lab_output dns/azure name_servers)
export GCP_NAME_SERVERS=$(lab_output dns/gcp name_servers)
cat > test/terraform/cloud/dns/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LAB_ROLE_ARN"
child_zones = {
  azure = $AZURE_NAME_SERVERS
  gcp   = $GCP_NAME_SERVERS
}
EOF
AWS_PROFILE=infraweave-lab GOWORK=off go run ./tools/infraweave-lab bootstrap dns/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/dns-aws"
```

**Expected:** `Plan: 3 to add, 0 to change, 0 to destroy.`: the zone and
two NS records.

### 4.3 Delegate the lab domain

- **What:** points the lab domain at `dns/aws`'s name servers at its
registrar or parent zone.
- **When:** once, after 4.2, outside Terraform.
- **Why:** until the domain is delegated, no record in any lab zone
resolves publicly.

```sh
export LAB_DOMAIN=lab.example.com
lab_output dns/aws name_servers
```

Add those four name servers as the NS records of `$LAB_DOMAIN` at the
registrar. Then, once the change has propagated:

```sh
dig +short NS "$LAB_DOMAIN"
dig +short NS "azure.$LAB_DOMAIN"
dig +short NS "gcp.$LAB_DOMAIN"
```

**Expected:** the Route 53, Azure DNS and Cloud DNS name servers, in that
order.

### 4.4 `budget-alerts/aws`, `budget-alerts/azure`, `budget-alerts/gcp`

- **What:** creates budgets that e-mail you as each lab account's spend
grows: 50 USD a month and 15 USD a day on AWS, and 50 a month on Azure and
Google Cloud.
- **When:** once, any time after the landing zones.
- **Why:** they are the spend backstop behind each run's own cleanup. They
only notify, and they write no secret. See
[the cloud README](../../test/terraform/cloud/README.md) for the
thresholds.

```sh
export BUDGET_EMAIL=you@example.com
cat > test/terraform/cloud/budget-alerts/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LAB_ROLE_ARN"
notification_emails   = ["$BUDGET_EMAIL"]
EOF
cat > test/terraform/cloud/budget-alerts/azure/terraform.tfvars <<EOF
subscription_id     = "$AZURE_SUBSCRIPTION_ID"
notification_emails = ["$BUDGET_EMAIL"]
EOF
cat > test/terraform/cloud/budget-alerts/gcp/terraform.tfvars <<EOF
project_id          = "$GCP_PROJECT_ID"
project_number      = "$GCP_PROJECT_NUMBER"
billing_account     = "$GCP_BILLING_ACCOUNT"
notification_emails = ["$BUDGET_EMAIL"]
EOF
AWS_PROFILE=infraweave-lab GOWORK=off go run ./tools/infraweave-lab bootstrap budget-alerts/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/budget-alerts-aws"
GOWORK=off go run ./tools/infraweave-lab bootstrap budget-alerts/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/budget-alerts-azure"
GOWORK=off go run ./tools/infraweave-lab bootstrap budget-alerts/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/budget-alerts-gcp"
```

**Expected:** `budget-alerts/aws` adds two budgets, `budget-alerts/azure`
one, and `budget-alerts/gcp` two APIs, one notification channel per
address, and a budget.

**Common failures:**

- Azure rejects the budget's amount or currency: if the subscription
  bills in another currency, add `monthly_limit` in that currency.
- Google rejects the budget: `currency_code` (default `USD`) must be the
  billing account's currency. `notification_emails` holds at most five
  addresses.
- `budget-alerts/gcp` fails with permission denied on the billing account:
  you need `roles/billing.costsManager` on it.

## Phase 5: GitHub environments

### 5.1 Create the environments

- **What:** creates `managed-cloud-platform`, `object-storage-drivers` and
`key-encryption-keys`, each admitting only `main` and `cloud-run/*`, with
you as required reviewer.
- **When:** once, before Phase 6.
- **Why:** `bootstrap` writes each root's secrets to its environment and
refuses a root whose environment is missing. The AWS and Azure trust admits
only these environments' token subjects, and the reviewer approves each
cloud run.

```sh
export REVIEWER_ID=$(gh api user --jq .id)
for env in managed-cloud-platform object-storage-drivers key-encryption-keys; do
  printf '{"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true},"reviewers":[{"type":"User","id":%s}]}' "$REVIEWER_ID" | gh api -X PUT "repos/$GITHUB_REPO/environments/$env" --input -
  for b in main 'cloud-run/*'; do
    gh api -X POST "repos/$GITHUB_REPO/environments/$env/deployment-branch-policies" -f name="$b" -f type=branch
  done
done
gh api "repos/$GITHUB_REPO/environments" --jq '.environments[].name'
```

**Expected:** the last command lists the three environments.

**Common failures:**

- `HTTP 404` or `403`: `gh` isn't signed in as a repository admin. See 1.5.
- `HTTP 422` on a branch policy that already exists: it's there already.
  You can ignore it.

## Phase 6: Capability roots and their secrets

The roots below write secrets. Apply them in `bootstrap.yaml`'s order:
`workers-identity`, then `objectstore`, then `kek`. Within a capability,
the clouds are independent.

### One GitHub OIDC provider per AWS account

An AWS account can hold only one IAM OIDC provider for
`token.actions.githubusercontent.com`. Both `workers-identity/aws` and
`objectstore/aws` create one, as `aws_iam_openid_connect_provider.github[0]`,
unless their `github_oidc_provider_arn` names an existing provider. The
first AWS root you apply creates it. Every later root must be given its
ARN. Check before each AWS root:

```sh
aws iam list-open-id-connect-providers --profile infraweave-lab-admin
```

If it lists `arn:aws:iam::<lab-account-id>:oidc-provider/token.actions.githubusercontent.com`,
set `github_oidc_provider_arn` in the next root's `terraform.tfvars`. Never
add it to the root that created the provider. That root's next plan would
destroy `aws_iam_openid_connect_provider.github[0]`, and with it every
other root's trust. If a plan creates `aws_iam_openid_connect_provider.github[0]`
in an account that has one already, the apply fails with
`EntityAlreadyExists`.

```sh
export GITHUB_OIDC_PROVIDER_ARN="arn:aws:iam::$LAB_ACCOUNT_ID:oidc-provider/token.actions.githubusercontent.com"
```

### 6.1 `workers-identity/aws`, `workers-identity/azure`, `workers-identity/gcp`

- **What:** creates the CI identity each cloud's worker stages and platform
apply as, federated from the `managed-cloud-platform` environment and
limited to the stages' names, paths and the lab zone.
- **When:** once, after the cloud's landing zone and DNS. Apply again when
the identity's inputs change, for example when a Google- or Azure-hosted
server's account is added.
- **Why:** the cloud runs sign in as these identities. They write the
`WORKERS_<CLOUD>_*` secrets of `managed-cloud-platform`, and their other
outputs are the bounds that go into `WORKERS_<CLOUD>_INPUTS` (6.4).

`lab_zone_id`, `lab_dns_zone_id` and `lab_dns_managed_zone` are optional,
but without them the identity can't change any DNS records, and the
platform roots can't apply. Their values:

```sh
export LAB_ZONE_ID=$(lab_output dns/aws zone_id)
export AZURE_DNS_ZONE_NAME=$(lab_output dns/azure dns_zone | jq -r .name)
export AZURE_DNS_ZONE_GROUP=$(lab_output dns/azure dns_zone | jq -r .resource_group_name)
export LAB_DNS_ZONE_ID=$(az network dns zone show --subscription "$AZURE_SUBSCRIPTION_ID" --resource-group "$AZURE_DNS_ZONE_GROUP" --name "$AZURE_DNS_ZONE_NAME" --query id --output tsv)
export LAB_DNS_MANAGED_ZONE=$(lab_output dns/gcp dns_managed_zone)
```

On a new lab account, `workers-identity/aws` is the first AWS root that
creates the OIDC provider, so its file has no `github_oidc_provider_arn`.
Add one only if the check above lists a provider already:

```sh
cat > test/terraform/cloud/workers-identity/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LAB_ROLE_ARN"
lab_zone_id           = "$LAB_ZONE_ID"
EOF
cat > test/terraform/cloud/workers-identity/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
lab_dns_zone_id = "$LAB_DNS_ZONE_ID"
EOF
cat > test/terraform/cloud/workers-identity/gcp/terraform.tfvars <<EOF
project_id           = "$GCP_PROJECT_ID"
lab_dns_managed_zone = "$LAB_DNS_MANAGED_ZONE"
EOF
AWS_PROFILE=infraweave-lab GOWORK=off go run ./tools/infraweave-lab bootstrap workers-identity/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/workers-identity-aws"
GOWORK=off go run ./tools/infraweave-lab bootstrap workers-identity/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/workers-identity-azure"
GOWORK=off go run ./tools/infraweave-lab bootstrap workers-identity/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/workers-identity-gcp"
```

**Expected:** on a first apply, only `create` lines. `workers-identity/aws`
adds the OIDC provider (unless you gave its ARN), the permissions boundary,
the CI role, its policies and the platform policy. Each root ends with
`Wrote N secrets to managed-cloud-platform: ...`: 2 for AWS, 3 for Azure,
2 for Google Cloud. Stop if any line is `delete`.

The optional cross-cloud inputs (`gcp_service_accounts`,
`azure_tenant_id`, `azure_managed_identities`, `entra_web_identity_roles`
and `entra_application_object_id`, among others) come from the platform
deployments, so they're empty on a first setup. The
[cloud README](../../test/terraform/cloud/README.md) says what each adds.

**Common failures:**

- `EntityAlreadyExists` on `aws_iam_openid_connect_provider.github[0]`:
  set `github_oidc_provider_arn` (see above) and bootstrap again.
- `AuthorizationFailed` on an Azure role definition or assignment: you
  need Owner on the subscription.
- A missing-API error on Google Cloud: the API's enablement in
  `landing-zone/gcp` can take a few minutes to take effect. Bootstrap
  again.

### 6.2 `objectstore/aws`, `objectstore/azure`, `objectstore/gcp`

- **What:** creates a bucket or container that deletes objects after a day,
and a writer identity and a deleter identity, assumable only from the
`object-storage-drivers` environment.
- **When:** once, after the cloud's landing zone.
- **Why:** `objectstore-cloud.yml` runs the object store contract against
them every night. It reads the `OBJECTSTORE_*` secrets these roots write.

`workers-identity/aws` created the OIDC provider in 6.1, so
`objectstore/aws` takes its ARN:

```sh
aws iam list-open-id-connect-providers --profile infraweave-lab-admin
cat > test/terraform/cloud/objectstore/aws/terraform.tfvars <<EOF
landing_zone_role_arn    = "$LAB_ROLE_ARN"
github_oidc_provider_arn = "$GITHUB_OIDC_PROVIDER_ARN"
EOF
cat > test/terraform/cloud/objectstore/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
cat > test/terraform/cloud/objectstore/gcp/terraform.tfvars <<EOF
project_id = "$GCP_PROJECT_ID"
EOF
AWS_PROFILE=infraweave-lab GOWORK=off go run ./tools/infraweave-lab bootstrap objectstore/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/objectstore-aws"
GOWORK=off go run ./tools/infraweave-lab bootstrap objectstore/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/objectstore-azure"
GOWORK=off go run ./tools/infraweave-lab bootstrap objectstore/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/objectstore-gcp"
```

**Expected:** `objectstore/aws` adds the bucket and its settings, and two
roles with their inline policies, but no `aws_iam_openid_connect_provider`.
The three roots write 4, 6 and 4 secrets to `object-storage-drivers`.

**Common failures:**

- The plan lists `aws_iam_openid_connect_provider.github[0]: create`
  while the account already has a provider: type anything but the root's
  name, add `github_oidc_provider_arn`, and run it again.
- `BucketAlreadyExists` on the AWS bucket: its name ends in the account
  ID, so this means the root is planning in an account that already has
  it. See [8.4](#84-recovering-a-root-applied-into-the-wrong-account).

### 6.3 `kek/aws`, `kek/azure`, `kek/gcp`

- **What:** creates the KMS and Key Vault keys that the key encryption and
signing live tests use.
- **When:** once, after the cloud's landing zone.
- **Why:** the `key-encryption-keys` live tests read the `INFRAWEAVE_TEST_*`
secrets these roots write.

`kek/aws` has no required variable, but preflight still needs its file,
and the file must set `landing_zone_role_arn`, or the keys land in the
management account:

```sh
cat > test/terraform/cloud/kek/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LAB_ROLE_ARN"
EOF
cat > test/terraform/cloud/kek/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
cat > test/terraform/cloud/kek/gcp/terraform.tfvars <<EOF
project_id = "$GCP_PROJECT_ID"
EOF
AWS_PROFILE=infraweave-lab GOWORK=off go run ./tools/infraweave-lab bootstrap kek/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/kek-aws"
GOWORK=off go run ./tools/infraweave-lab bootstrap kek/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/kek-azure"
GOWORK=off go run ./tools/infraweave-lab bootstrap kek/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/kek-gcp"
```

**Expected:** `kek/aws` adds two KMS keys. `kek/azure` adds a resource
group, a vault, a role assignment for you, and three keys. `kek/gcp` adds
the KMS API, a key ring and its keys. The three roots write 2, 3 and 4
secrets to `key-encryption-keys`.

**Common failures:**

- `kek/azure` fails to create a key right after the vault: the role
  assignment that lets you manage keys takes a minute to take effect.
  Bootstrap again.
- `kek/gcp` reports that the key ring already exists: Cloud KMS never
  deletes a key ring, and a later apply adopts it, as the
  [cloud README](../../test/terraform/cloud/README.md) describes.

### 6.4 Workers: `WORKERS_<CLOUD>_INPUTS`

- **What:** writes, by hand, the private inputs file each cloud's worker
stages read, as the `managed-cloud-platform` secrets `WORKERS_AWS_INPUTS`,
`WORKERS_AZURE_INPUTS` and `WORKERS_GCP_INPUTS`.
- **When:** once, after 6.1, and again whenever the inputs change.
`bootstrap` never writes these secrets, and `--check` reports them missing
until you do.
- **Why:** the `workers/<cloud>` roots, `cluster/` then `deployment/`, are
not bootstrapped. A cloud run applies them under the CI identity from 6.1,
inside the bounds that root outputs (`stage_scope` on AWS,
`resource_group_name` and `location` on Azure, `node_service_account` on
Google Cloud).

Each cloud's file and the values it may and may not set are in its
README's Inputs section:
[aws](../../test/terraform/cloud/workers/aws/README.md#inputs),
[azure](../../test/terraform/cloud/workers/azure/README.md#inputs),
[gcp](../../test/terraform/cloud/workers/gcp/README.md#inputs).
`workers-identity`'s bounds are printed by:

```sh
lab_output workers-identity/aws stage_scope
lab_output workers-identity/azure resource_group_name
lab_output workers-identity/gcp node_service_account
```

Keep each file outside the checkout, readable only by you, and write it as
the secret:

```sh
chmod 600 "$HOME/infraweave-lab-bootstrap/workers-aws-inputs.json"
gh secret set WORKERS_AWS_INPUTS --env managed-cloud-platform --repo "$GITHUB_REPO" < "$HOME/infraweave-lab-bootstrap/workers-aws-inputs.json"
```

Do the same for `WORKERS_AZURE_INPUTS` and `WORKERS_GCP_INPUTS`.

## Phase 7: Verify

### 7.1 `bootstrap --check`

- **What:** lists, per environment, the secrets that are missing, and per
root, whether its state is in the bucket. It applies nothing.
- **When:** after Phase 6, and whenever you change a root.
- **Why:** it proves that everything the cloud workflows read is set.

```sh
GOWORK=off go run ./tools/infraweave-lab bootstrap --check --repo "$GITHUB_REPO"
```

**Expected:** exit 0, with these lines:

```text
managed-cloud-platform: all 10 secrets present
object-storage-drivers: all 14 secrets present
key-encryption-keys: all 9 secrets present
landing-zone/aws: applied
```

and one `applied` line for each of the 18 roots in `bootstrap.yaml`.
`--check <root>/<cloud>` checks one root's environment and state alone.

**Common failures:**

- `<environment>: missing NAME, ...`: bootstrap the root that maps that
  secret again. A `WORKERS_*_INPUTS` name means 6.4.
- `<root>: not applied (no state at <key>)`: that root was never
  bootstrapped, or its state was moved aside.
- `<environment>: no such environment`: see Phase 5.

### 7.2 The first workflow run

- **What:** runs the object store contract against the three clouds with the
identities from 6.2.
- **When:** after 7.1 passes. After that, it runs nightly on `main`.
- **Why:** it's the first proof that GitHub's token federates into each
cloud and that the grants are right.

```sh
gh workflow run objectstore-cloud.yml --repo "$GITHUB_REPO" --ref main
gh run list --workflow objectstore-cloud.yml --repo "$GITHUB_REPO" --limit 1
```

The run waits for your approval in the `object-storage-drivers`
environment. Approve it in the browser with
`gh run view <run-id> --repo "$GITHUB_REPO" --web`, then follow it with
`gh run watch <run-id> --repo "$GITHUB_REPO"`, using the run ID from the
listing.

**Expected:** three jobs, `aws · object-storage-drivers`,
`gcp · object-storage-drivers` and `azure · object-storage-drivers`,
each passing.

**Common failures:**

- `objectstore-cloud <cloud> is not configured`: the error names the
  secrets that are missing. Bootstrap that cloud's `objectstore` root
  again.
- `Not authorized to perform sts:AssumeRoleWithWebIdentity`, or
  `AADSTS70021` on Azure, or a Google `unauthorized_client`: the token's
  subject doesn't match the trust. The run must be from `main` or a
  `cloud-run/` branch, in the environment. For a lab on another
  repository, see [0.4](#04-fixed-names-and-a-lab-for-another-repository).

No workflow runs the `key-encryption-keys` live tests yet. See
[key-encryption-keys.md](../testing/key-encryption-keys.md). To check
`kek/aws` by hand, run the AWS signer's live test with the key ARNs from
its outputs:

```sh
INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY=$(lab_output kek/aws signing_key_arn) INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY=$(lab_output kek/aws federation_key_arn) AWS_PROFILE=infraweave-lab-admin AWS_REGION=eu-north-1 GOWORK=off go test -run '^TestE2EAWSKMSLive$' ./internal/platform/crypt/signer/awskms
```

## Phase 8: Teardown, cleanup and recovery

### 8.1 Destroying a root

- **What:** deletes one root's resources.
- **When:** only when you mean to remove that capability or the whole lab.
There's no destroy command. You destroy by hand, in the reverse of the
apply order: `kek`, `objectstore`, `workers-identity`, `budget-alerts`,
`dns/aws`, `dns/gcp` and `dns/azure`, then the landing zones.
- **Why:** later roots depend on earlier ones. On AWS, whichever root
created the OIDC provider deletes it, and every other AWS root's trust
goes with it. Destroy `objectstore/aws` before `workers-identity/aws`.

Run it with the same credentials and `terraform.tfvars` the root was
applied with. For example, `kek/aws`:

```sh
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/kek/aws init -lockfile=readonly
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/kek/aws plan -destroy -out=destroy.tfplan
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/kek/aws apply destroy.tfplan
rm -r test/terraform/cloud/kek/aws/.terraform test/terraform/cloud/kek/aws/destroy.tfplan
```

**Expected:** the destroy plan deletes only the root's own resources.
Then delete the secrets the root wrote. `bootstrap.yaml` lists them:

```sh
gh secret delete INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY --env key-encryption-keys --repo "$GITHUB_REPO"
gh secret delete INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY --env key-encryption-keys --repo "$GITHUB_REPO"
```

Some resources outlive a destroy:

| Root | What a destroy leaves |
|---|---|
| `kek/aws` | the keys, scheduled for deletion after seven days |
| `kek/gcp` | the key ring, which Cloud KMS never deletes; key versions are destroyed a day later |
| `landing-zone/aws` | the account, unless `close_on_destroy = true`; then AWS suspends it for 90 days. Organizations refuses to delete the Organization while it holds a member account |
| `landing-zone/azure` | the subscription, always |
| `landing-zone/gcp` | the project, unless `delete_on_destroy = true`; then Google keeps it recoverable for 30 days |
| `state/aws` | everything: `prevent_destroy` refuses a destroy. Remove it last, by hand, once no other root has state |

### 8.2 Cleaning up your machine

- **What:** removes local files that hold the lab's identifiers.
- **When:** after a teardown, or once you no longer need the evidence.

The `terraform.tfvars` files are gitignored, but they hold account IDs and
e-mail addresses. Keep them while the lab exists, because every later
apply and destroy needs them. Then:

```sh
rm -r "$HOME/infraweave-lab-bootstrap"
rm test/terraform/cloud/*/*/terraform.tfvars
```

To remove the operator, which you do only once the state bucket is gone:

```sh
aws iam list-access-keys --user-name infraweave-lab-operator --profile "$MGMT_PROFILE"
aws iam delete-access-key --user-name infraweave-lab-operator --access-key-id "$OPERATOR_KEY_ID" --profile "$MGMT_PROFILE"
aws iam delete-user-policy --user-name infraweave-lab-operator --policy-name assume-lab --profile "$MGMT_PROFILE"
aws iam delete-user --user-name infraweave-lab-operator --profile "$MGMT_PROFILE"
```

Set `OPERATOR_KEY_ID` to the key ID that the first command lists.

### 8.3 Removing the state bucket

- **What:** deletes `infraweave-lab-tfstate`.
- **When:** last, after every other root is destroyed. The bucket holds
every root's state and its earlier versions. Once it's gone, any resource
still standing has no state.

The bucket is versioned, so delete its objects, then their versions and
delete markers, then the bucket. Run as the management administrator that
`admin_principal_arns` names:

```sh
aws s3 rm s3://infraweave-lab-tfstate --recursive --profile "$MGMT_PROFILE"
aws s3api list-object-versions --bucket infraweave-lab-tfstate --profile "$MGMT_PROFILE" --output json --query '{Objects: [Versions, DeleteMarkers][][].{Key: Key, VersionId: VersionId}}' > "$HOME/state-versions.json"
aws s3api delete-objects --bucket infraweave-lab-tfstate --delete "file://$HOME/state-versions.json" --profile "$MGMT_PROFILE"
aws s3api delete-bucket --bucket infraweave-lab-tfstate --profile "$MGMT_PROFILE"
rm "$HOME/state-versions.json"
```

`delete-objects` takes at most 1,000 keys a call. Repeat the last two S3
commands until `list-object-versions` returns no objects.

### 8.4 Recovering a root applied into the wrong account

- **What:** moves aside the state of a root that was applied into the wrong
AWS account, so it can be bootstrapped again into the right one.
- **When:** when a root was applied without `landing_zone_role_arn`, or with
the wrong role, and its plan now shows everything to add, or fails with
`AccessDenied`.
- **Why:** pointed at a new account with its old state, a root finds none of
its resources, drops them from its state and creates them again. What it
made in the old account stays behind, with no state.

The cleanest fix is to destroy the root with the `terraform.tfvars` and
credentials it was applied with (see 8.1), then bootstrap it with the right
values. When that destroy can't run, move the state aside instead.
Bootstrap the root again, then delete its old resources by hand. For
example, `objectstore/aws`:

```sh
aws s3 mv s3://infraweave-lab-tfstate/objectstore/aws/terraform.tfstate s3://infraweave-lab-tfstate/objectstore/aws/terraform.tfstate.backup --profile infraweave-lab --region eu-north-1
aws s3 cp s3://infraweave-lab-tfstate/objectstore/aws/terraform.tfstate.backup - --profile infraweave-lab --region eu-north-1 | jq -r '.resources[] | select(.mode == "managed") | "\(.type).\(.name)" as $r | .instances[] | "\($r) \(.attributes.arn // .attributes.id)"'
```

The second command lists what the old state managed, by ARN or ID. It is
your inventory of what to delete in the wrong account. Fix the root's
`terraform.tfvars` so it sets `landing_zone_role_arn`, then bootstrap it
again as in Phase 6. With no state, the plan adds everything, this time in
the lab account.

Delete the old resources with credentials for the account they're in.
`$WRONG_PROFILE` is a profile that reaches that account with administrator
rights. For a bucket, delete its objects, then their versions, then the
bucket. For a role, delete its inline policies, then the role:

```sh
export WRONG_PROFILE=management-admin
export WRONG_ACCOUNT_ID=000000000000
export OLD_BUCKET=infraweave-objectstore-ci-000000000000
aws s3 rm "s3://$OLD_BUCKET" --recursive --profile "$WRONG_PROFILE"
aws s3api list-object-versions --bucket "$OLD_BUCKET" --profile "$WRONG_PROFILE" --output json --query '{Objects: [Versions, DeleteMarkers][][].{Key: Key, VersionId: VersionId}}'
aws s3api delete-bucket --bucket "$OLD_BUCKET" --profile "$WRONG_PROFILE"
aws iam list-role-policies --role-name infraweave-objectstore-ci-writer --profile "$WRONG_PROFILE"
aws iam delete-role-policy --role-name infraweave-objectstore-ci-writer --policy-name objectstore --profile "$WRONG_PROFILE"
aws iam delete-role --role-name infraweave-objectstore-ci-writer --profile "$WRONG_PROFILE"
```

If `list-object-versions` lists objects, delete them with `delete-objects`
as in 8.3 before `delete-bucket`. Repeat the role commands for
`infraweave-objectstore-ci-deleter`. A role with managed policies also needs
`aws iam detach-role-policy` for each policy that
`aws iam list-attached-role-policies` lists. Delete the old account's
`token.actions.githubusercontent.com` OIDC provider only if nothing else in
that account trusts it:

```sh
aws iam delete-open-id-connect-provider --open-id-connect-provider-arn "arn:aws:iam::$WRONG_ACCOUNT_ID:oidc-provider/token.actions.githubusercontent.com" --profile "$WRONG_PROFILE"
```

Once the old resources are gone and the root is bootstrapped in the right
account, delete the backup:

```sh
aws s3 rm s3://infraweave-lab-tfstate/objectstore/aws/terraform.tfstate.backup --profile infraweave-lab --region eu-north-1
```

### 8.5 Recovering a Google Cloud root applied into the wrong project

**What:** moves aside the state of a Google Cloud root whose resources sit
in another project, and rebuilds it in the landing zone's project.
**When:** when a root's resources are in a project other than
`landing-zone/gcp`'s `project_id`, for example after its
`terraform.tfvars` named gcloud's default project.
**Why:** a plan doesn't reveal this. Refresh reads each resource by its
full ID, which includes the project, so a changed `project_id` doesn't
show as drift. In `objectstore/gcp`, the plan might show only the two
`google_storage_bucket_iam_member` adds. The apply then fails with
`Error 400: Role (projects/<other-project>/roles/...) does not exist in the
resource's hierarchy`, because a bucket can only be granted custom roles
from its own project.

**Detect.** List the project and ID of every resource the root's state
manages. Each one should name `$GCP_PROJECT_ID`:

```sh
aws s3 cp s3://infraweave-lab-tfstate/objectstore/gcp/terraform.tfstate - --profile infraweave-lab --region eu-north-1 | jq -r '.resources[] | select(.mode == "managed") | "\(.type).\(.name)" as $r | .instances[] | "\($r) \(.attributes.project) \(.attributes.id)"'
```

**Recover.** Set the wrong project at the top. Replace the value:

```sh
export WRONG_GCP_PROJECT_ID=example-wrong-project
```

1. Move the state aside, under a key that names the wrong project:

   ```sh
   aws s3 mv s3://infraweave-lab-tfstate/objectstore/gcp/terraform.tfstate "s3://infraweave-lab-tfstate/objectstore/gcp/terraform.tfstate.$WRONG_GCP_PROJECT_ID.backup" --profile infraweave-lab --region eu-north-1
   ```

2. Delete whatever already exists in the right project under the root's
   fixed names, so the next bootstrap can create it. For `objectstore/gcp`,
   that is the bucket `$GCP_PROJECT_ID-objectstore-ci`:

   ```sh
   gcloud storage rm --recursive "gs://$GCP_PROJECT_ID-objectstore-ci"
   ```

   Run the detect command against the backup to see what else the root
   left in the right project.

3. Check that the root's `terraform.tfvars` sets `project_id =
   "$GCP_PROJECT_ID"`, then bootstrap the root again as in Phase 6. With no
   state, the plan adds everything, this time in the right project.

4. Only after that apply succeeds, delete the old resources in the wrong
   project by hand: the custom roles, then the service accounts, then the
   workload identity pool, which takes its provider with it. For
   `objectstore/gcp`:

   ```sh
   gcloud iam roles delete infraweaveObjectstoreWriter --project "$WRONG_GCP_PROJECT_ID"
   gcloud iam roles delete infraweaveObjectstoreDeleter --project "$WRONG_GCP_PROJECT_ID"
   gcloud iam service-accounts delete "objectstore-ci-writer@$WRONG_GCP_PROJECT_ID.iam.gserviceaccount.com" --project "$WRONG_GCP_PROJECT_ID"
   gcloud iam service-accounts delete "objectstore-ci-deleter@$WRONG_GCP_PROJECT_ID.iam.gserviceaccount.com" --project "$WRONG_GCP_PROJECT_ID"
   gcloud iam workload-identity-pools delete infraweave-ci --location global --project "$WRONG_GCP_PROJECT_ID"
   ```

   Custom roles and workload identity pools are soft-deleted and keep
   their IDs for a while. That doesn't block the new ones, which live in
   another project.

5. Delete the backup once nothing is left in the wrong project:

   ```sh
   aws s3 rm "s3://infraweave-lab-tfstate/objectstore/gcp/terraform.tfstate.$WRONG_GCP_PROJECT_ID.backup" --profile infraweave-lab --region eu-north-1
   ```

For `kek/gcp`, use the same steps with the key `kek/gcp/terraform.tfstate`.
Cloud KMS never deletes a key ring or a key. In the wrong project, destroy
the old keys' versions with `gcloud kms keys versions destroy`, and leave
the `infraweave-ci` key ring in place.

## Reference: each root's `terraform.tfvars` and credentials

Every root needs this file, even when it sets nothing that preflight
requires. "Required" is what preflight checks. "Set" is what this guide
also sets, because the default applies into the wrong account or grants
nothing.

| Root | Required | Set | Value from | Provider runs as |
|---|---|---|---|---|
| `state/aws` | `admin_principal_arns` | | your administrator's role or user ARN | `AWS_PROFILE="$MGMT_PROFILE"`, by hand |
| `landing-zone/aws` | `email` | | an address unique across AWS | `AWS_PROFILE="$MGMT_PROFILE"` |
| `landing-zone/azure` | `subscription_id` | | the existing lab subscription | `az login` |
| `landing-zone/gcp` | `project_id`, `billing_account` | `org_id` or `folder_id` | your choice; `gcloud billing accounts list`; `gcloud organizations list` | `gcloud auth application-default login` |
| `dns/azure` | `subscription_id` | | `lab_output landing-zone/azure subscription_id` | `az login` |
| `dns/gcp` | `project_id` | | `lab_output landing-zone/gcp project_id` | application-default credentials |
| `dns/aws` | | `landing_zone_role_arn`, `child_zones` | `lab_output landing-zone/aws role_arn`; `lab_output dns/azure name_servers`, `lab_output dns/gcp name_servers` | `AWS_PROFILE=infraweave-lab` |
| `budget-alerts/aws` | `notification_emails` | `landing_zone_role_arn` | your address; `lab_output landing-zone/aws role_arn` | `AWS_PROFILE=infraweave-lab` |
| `budget-alerts/azure` | `subscription_id`, `notification_emails` | | `lab_output landing-zone/azure subscription_id` | `az login` |
| `budget-alerts/gcp` | `project_id`, `project_number`, `billing_account`, `notification_emails` | | `lab_output landing-zone/gcp project_id`, `lab_output landing-zone/gcp project_number` | application-default credentials, with `roles/billing.costsManager` |
| `workers-identity/aws` | | `landing_zone_role_arn`, `lab_zone_id`, and `github_oidc_provider_arn` when the account has a provider this root didn't create | `lab_output landing-zone/aws role_arn`; `lab_output dns/aws zone_id`; `aws iam list-open-id-connect-providers --profile infraweave-lab-admin` | `AWS_PROFILE=infraweave-lab` |
| `workers-identity/azure` | `subscription_id` | `lab_dns_zone_id` | `lab_output landing-zone/azure subscription_id`; `az network dns zone show ... --query id` | `az login` |
| `workers-identity/gcp` | `project_id` | `lab_dns_managed_zone` | `lab_output landing-zone/gcp project_id`; `lab_output dns/gcp dns_managed_zone` | application-default credentials |
| `objectstore/aws` | | `landing_zone_role_arn`, and `github_oidc_provider_arn` when the account has a provider this root didn't create | as `workers-identity/aws` | `AWS_PROFILE=infraweave-lab` |
| `objectstore/azure` | `subscription_id` | | `lab_output landing-zone/azure subscription_id` | `az login` |
| `objectstore/gcp` | `project_id` | | `lab_output landing-zone/gcp project_id` | application-default credentials |
| `kek/aws` | | `landing_zone_role_arn` | `lab_output landing-zone/aws role_arn` | `AWS_PROFILE=infraweave-lab` |
| `kek/azure` | `subscription_id` | | `lab_output landing-zone/azure subscription_id` | `az login` |
| `kek/gcp` | `project_id` | | `lab_output landing-zone/gcp project_id` | application-default credentials |

Every Google Cloud root's `project_id` comes from `landing-zone/gcp`'s
`project_id` output, never from gcloud's default project. See
[3.4](#34-landing-zonegcp) and [8.5](#85-recovering-a-google-cloud-root-applied-into-the-wrong-project).

Whatever the provider runs as, every root's backend reads and writes its
state as the `infraweave-lab` profile, and preflight checks that profile.
