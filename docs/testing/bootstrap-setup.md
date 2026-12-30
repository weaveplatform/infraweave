# Cloud bootstrap: first-time setup

This guide builds the one-time cloud roots from nothing, one command at a
time: the AWS state bucket, one dedicated account per cloud, the test DNS
zones, the budgets, the CI and reaper identities, the object stores and
keys, the test GitHub Apps, and the GitHub environment secrets that
connect them to the workflows. For each step it says what the step
creates, when to run it, why later steps need it, the command, what a good
result looks like, and what usually goes wrong.

The maintainer runs every step: each credential, each apply, each
`gh secret set` and each environment approval.

[bootstrap.md](bootstrap.md) is the runbook this guide walks through, and
the reference for everything the guide leaves out. The other references:

- [test/terraform/cloud/README.md](../../test/terraform/cloud/README.md):
  what each root creates, its inputs, and which secret each output feeds.
- [`test/terraform/cloud/bootstrap.yaml`](../../test/terraform/cloud/bootstrap.yaml):
  the order the roots apply in, each root's prerequisites, and the mapping
  from outputs to secrets.
- [infraweave-lab.md](infraweave-lab.md#infraweave-lab-bootstrap): the
  `bootstrap` command's flags and settings.
- [provisioned-test-infrastructure.md](provisioned-test-infrastructure.md#managed-cloud-platform):
  what a cloud run does with all of it.

## Phases

| Phase | What you end up with |
|---|---|
| [0. Prerequisites](#phase-0-prerequisites) | tools, the `infraweave-lab` binary, a shell set up for pasting, repository admin |
| [1. Credentials](#phase-1-credentials) | a management administrator, the operator user and its profile, `az` and `gcloud` sign-ins, `gh` |
| [2. Terraform state](#phase-2-terraform-state) | the state bucket every other root keeps its state in |
| [3. Landing zones](#phase-3-landing-zones) | the dedicated AWS account, Azure subscription and Google Cloud project |
| [4. DNS and budgets](#phase-4-dns-and-budgets) | the test DNS zones, delegated, and the spend alerts |
| [5. GitHub environments](#phase-5-github-environments) | the four environments the secrets go to |
| [6. Identities, stores and keys](#phase-6-identities-stores-and-keys) | the CI identities, the run-state role, the object stores, the keys and the reaper identities, with their secrets written |
| [7. The test GitHub Apps](#phase-7-the-test-github-apps) | one App per cloud hosting environment, with its secrets |
| [8. Verify](#phase-8-verify) | `bootstrap --check` passing, the grants proved, and a first workflow run |
| [9. Bringing an earlier setup up to date](#phase-9-bringing-an-earlier-setup-up-to-date) | the re-applies a setup made before the run-state role and the reaper identities needs |
| [10. Teardown, cleanup and recovery](#phase-10-teardown-cleanup-and-recovery) | how to undo any of it |

The roots apply in dependency order. `bootstrap.yaml` lists each root's
prerequisites, and preflight refuses a root whose prerequisites have no
state. The order that matters most:

- `state/aws` is applied by hand first, and by `bootstrap` again after
  `workers-identity/aws`, with that root's `run_state_role_arn`.
- `workers-identity/aws` owns the AWS account's GitHub OIDC provider, so
  it comes before `objectstore/aws`, `kek/aws` and `reaper-identity/aws`,
  which use that provider.
- The GitHub environments exist before any root that writes secrets to
  one: `bootstrap` refuses a root whose environment is missing.
  `reaper-identity/*` writes repository secrets and needs none.
- `reaper-identity/gcp` comes after `objectstore/gcp` and `kek/gcp`,
  whose bucket and key ring it must never delete.

## How bootstrap runs a root

Every root except the first apply of `state/aws` is applied with one
command, run from the repository root:

```sh
infraweave-lab bootstrap objectstore/aws --directory "$HOME/infraweave-lab-bootstrap/objectstore-aws"
```

In order, `bootstrap`:

1. Refuses to run when `CI` or `GITHUB_ACTIONS` is set.
2. Runs preflight, which stops at the first check that fails and names it:
   - `inputs`: the root's `terraform.tfvars` exists, parses, and sets every
     variable that has no default. A missing file fails even when the root
     has no required variable, so every root needs one, even an empty one.
   - `operator identity`: the `infraweave-lab` AWS profile signs in as
     `user/infraweave-lab-operator`.
   - `state bucket`: the state bucket answers. It is the `state-bucket`
     setting: `--state-bucket`, then `INFRAWEAVE_LAB_BOOTSTRAP_STATE_BUCKET`,
     then `bootstrap.state-bucket` in the `--config` file, by default
     `bootstrap.yaml`'s `state.bucket`, `infraweave-lab-tfstate`.
   - `prerequisite <root>`: each root that `bootstrap.yaml` lists under
     `requires:` has its state in the bucket.
   - `GitHub sign-in` and `GitHub environment <name>`: these run only for a
     root that writes secrets.
3. Runs `terraform init` (with `-lockfile=readonly` and
   `-backend-config=bucket=<state bucket>`) and `terraform plan` in a
   private directory: `--directory`, or a new temporary directory whose
   path it prints as `bootstrap <root> in <directory>`.
4. Prints a redacted plan summary:

   ```text
   Plan: 8 to add, 0 to change, 0 to destroy.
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
| Go | the release `go.mod` names | building `infraweave-lab` |
| Terraform | 1.16.0 or later (each root's `required_version`) | every root |
| AWS CLI | v2 | profiles, checks, state reads |
| Azure CLI (`az`) | current | `az login` for the Azure roots |
| Google Cloud CLI (`gcloud`) | current | application-default credentials for the Google Cloud roots |
| GitHub CLI (`gh`) | current | the token `bootstrap` writes secrets with, environments, manual secrets |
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
- **Azure:** an existing subscription that holds nothing but the
  provisioned test infrastructure, and Owner on it. `kek/azure`,
  `reaper-identity/azure` and the `workers-identity` and `objectstore`
  roots create role definitions and role assignments.
- **Google Cloud:** an organization or folder you may create projects in,
  a billing account you may link projects to, `roles/billing.costsManager`
  on that billing account for `budget-alerts/gcp`, and owner on the
  project once it exists, for `reaper-identity/gcp`.
- **GitHub:** admin on the repository, so you can create environments and
  write their secrets, and owner of the test organization the test GitHub
  Apps are registered in.
- **DNS:** the right to add NS records for the test DNS zone's domain at
  its registrar, or in its parent zone.

### 0.3 Your shell

- **What:** sets up a terminal that the guide's blocks paste into safely.
- **When:** in every new terminal you use for this guide.
- **Why:** macOS's default shell is zsh. It handles a few things differently
  from bash, and the commands below allow for that.

- **Run from the repository root.** `infraweave-lab` reads
  `test/terraform/cloud/bootstrap.yaml` and the roots relative to it. If
  your shell's current directory has been deleted, for example an old
  worktree, the AWS CLI fails with `[Errno 2] No such file or directory`.
  `cd` back into the checkout.
- **Never paste a line with a trailing `# comment`.** Interactive zsh
  doesn't treat `#` as a comment unless `interactivecomments` is set, so it
  passes the comment to the command as arguments. No block in this guide
  has one.
- **Don't keep flags in a variable.** With `P="--profile x --region y"`,
  zsh passes `$P` as one argument and the command rejects it. The guide
  writes flags out in full, and a list of words is an array,
  `ROOTS=(a b)`, expanded as `"${ROOTS[@]}"`.
- **Quote globs.** zsh fails a command whose unquoted `*` matches no file,
  so `'cloud-run/*'` is always quoted.
- **Replace placeholders before you paste.** A `<placeholder>` in angle
  brackets is a redirection to the shell. The guide's commands use
  `$VARIABLES` set by `export` lines at the top of each phase. Edit
  those values and paste the rest unchanged.

Paste this in every new terminal, after changing `INFRAWEAVE_CHECKOUT` to
your checkout's path, `GITHUB_REPO` if you bootstrap another repository,
and `STATE_BUCKET` if you build a second, independent set of provisioned
test infrastructure (see [0.4](#04-fixed-names-a-second-state-bucket-and-another-repository)):

```sh
export INFRAWEAVE_CHECKOUT="$HOME/src/infraweave"
cd "$INFRAWEAVE_CHECKOUT"
export GITHUB_REPO=weaveplatform/infraweave
export STATE_BUCKET=infraweave-lab-tfstate
export INFRAWEAVE_LAB_BOOTSTRAP_STATE_BUCKET="$STATE_BUCKET"
export GOWORK=off
export TF_PLUGIN_CACHE_DIR="$HOME/.terraform.d/plugin-cache"
mkdir -p "$TF_PLUGIN_CACHE_DIR" "$HOME/infraweave-lab-bootstrap/bin"
export PATH="$HOME/infraweave-lab-bootstrap/bin:$PATH"
root_output() { aws s3 cp "s3://$STATE_BUCKET/$1/terraform.tfstate" - --profile infraweave-lab --region eu-north-1 | jq -rc ".outputs.$2.value"; }
```

`INFRAWEAVE_LAB_BOOTSTRAP_STATE_BUCKET` is the `state-bucket` setting of
every `bootstrap` below. `TF_PLUGIN_CACHE_DIR` lets every root share one
copy of each provider. `root_output <root>/<cloud> <output>` prints one
output of an applied root, read straight from its state in the bucket,
without a `terraform init`: `bootstrap` initializes each root in its
private directory, so `terraform output` in the root's own directory
finds nothing until you run `init` there. `root_output` prints a string as
it is, and a list or object as compact JSON. It only works after Phase 2.

Use an explicit path for the checkout, not `git rev-parse
--show-toplevel`. Outside a checkout, that command finds whatever
repository encloses the current directory.

Then build `infraweave-lab` from the checkout, and build it again after
every pull, so the binary matches the roots and `bootstrap.yaml`:

```sh
go build -o "$HOME/infraweave-lab-bootstrap/bin/infraweave-lab" ./tools/infraweave-lab
infraweave-lab bootstrap --help
```

### 0.4 Fixed names, a second state bucket, and another repository

The code fixes these names. The guide uses them as they are:

| Name | Where it is fixed |
|---|---|
| state bucket region `eu-north-1` | every root's `backend "s3"` block and `bootstrap.yaml` |
| AWS profile `infraweave-lab`, user `infraweave-lab-operator` | every backend block, `bootstrap.yaml`, `state/aws`'s bucket policy |
| state key `<root>/<cloud>/terraform.tfstate` | every backend block and `bootstrap.yaml` |
| run-state role `infraweave-lab-run-state`, reaper role `infraweave-lab-reaper` | `workers-identity/aws`, `reaper-identity/aws` |
| environments `managed-cloud-platform`, `object-storage-drivers`, `key-encryption-keys` | `bootstrap.yaml`, the workflows and the identity roots' trust |

The state bucket's name is not fixed. No backend block names it: every
`init` passes `-backend-config=bucket=<name>`, and `bootstrap` passes its
`state-bucket` setting. S3 bucket names are global across all AWS
accounts, so a second, independent set of provisioned test infrastructure
needs a bucket of its own name. Set `STATE_BUCKET` in 0.3 to that name;
the guide then also writes it as `bucket` in `state/aws`'s
`terraform.tfvars` (2.1) and as `state_bucket` in `workers-identity/aws`'s
(6.1), whose run-state role reaches only that bucket's `runs/`. If another
account already owns the name, Phase 2 fails with `BucketAlreadyExists`.

If your repository is not `weaveplatform/infraweave`, you also need to:

- pass `--repo "$GITHUB_REPO"` to every `bootstrap` command. The guide's
  commands already do.
- set the identity roots' trust to your repository:
  - in the `terraform.tfvars` of `workers-identity/aws`,
    `workers-identity/azure`, `workers-identity/gcp`, `objectstore/aws`,
    `objectstore/azure`, `kek/aws`, `kek/azure`, `reaper-identity/aws`
    and `reaper-identity/azure`, set `subject` to the token subject your
    repository's jobs carry in that root's environment, or, for the two
    `reaper-identity` roots, on `main`;
  - in `workers-identity/gcp`, `objectstore/gcp` and
    `reaper-identity/gcp`, set `repository` and `repository_id`, and in
    `kek/gcp`, `repository_id`.

  The defaults use the form
  `repo:<owner>@<owner-id>/<repository>@<repository-id>:environment:<environment>`,
  and the reaper's `repo:<owner>@<owner-id>/<repository>@<repository-id>:ref:refs/heads/main`.
  These commands print the IDs and your repository's subject
  customization:

  ```sh
  gh api "repos/$GITHUB_REPO" --jq '.owner.id, .id'
  gh api "repos/$GITHUB_REPO/actions/oidc/customization/sub"
  ```

- set `domain` in `dns/aws`, and `azure.` and `gcp.` below it in
  `dns/azure` and `dns/gcp`, to a domain you control. The defaults name
  the project's own test DNS zone.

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
  it. After Phase 3 it reaches the dedicated account through the landing
  zone's role. It never gets a console password, and it isn't in any
  Terraform state.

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

The user gets its one policy in [step 3.2](#32-the-operators-assume-role-policy-and-a-dedicated-account-profile),
once the dedicated account exists.

### 1.3 Azure

- **What:** signs the Azure CLI in to the tenant that holds the dedicated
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

**Expected:** the dedicated subscription, by name and ID. Stop if it is a
subscription that holds anything else: the roots apply into whatever
subscription they are given.

### 1.4 Google Cloud

- **What:** gives Terraform your Google identity through application-default
  credentials.
- **When:** before every Google Cloud root. Run it again when the credentials
  expire.
- **Why:** the Google provider uses application-default credentials, not
  `gcloud`'s own sign-in.

```sh
gcloud auth login
gcloud auth application-default login
gcloud organizations list
gcloud billing accounts list
```

**Expected:** the organization, or the folder's parent, that the dedicated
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

`bootstrap` can't apply `state/aws` the first time. The bucket can't hold
its own state until it exists, so you apply this root by hand: on a local
backend first, then you move its state into the bucket. Once
`workers-identity/aws` exists, `bootstrap` applies it again (6.2).

Set the management administrator's principal at the top of the phase:

```sh
export ADMIN_PRINCIPAL_ARN='arn:aws:iam::000000000000:role/aws-reserved/sso.amazonaws.com/*/AWSReservedSSO_AdministratorAccess_*'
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
bucket               = "$STATE_BUCKET"
EOF
```

### 2.2 Apply on a local backend

- **What:** creates the bucket, versioned, encrypted, with public access
  blocked, the policy that limits it to the operator and the
  administrators, over TLS only, and the lifecycle rule on `runs/`, which
  expires noncurrent versions after 14 days and aborts incomplete uploads
  after a day.
- **When:** once.
- **Why:** every other root keeps its state in this bucket, and each cloud
  run keeps its state and journal under `runs/`.

```sh
printf 'terraform {\n  backend "local" {}\n}\n' > test/terraform/cloud/state/aws/backend_override.tf
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws init -lockfile=readonly
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws plan -out=state.tfplan
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws apply state.tfplan
```

**Expected:** `Plan: 7 to add, 0 to change, 0 to destroy.`: the bucket,
its ownership controls, public access block, versioning, lifecycle rule,
encryption and policy. Stop if the plan destroys anything.

**Common failures:**

- `BucketAlreadyExists`: another AWS account owns the name. See
  [0.4](#04-fixed-names-a-second-state-bucket-and-another-repository).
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
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws init -migrate-state -lockfile=readonly -backend-config="bucket=$STATE_BUCKET"
```

Answer `yes` when Terraform offers to copy the state. Then confirm nothing
is left to change and delete the local copy:

```sh
AWS_PROFILE="$MGMT_PROFILE" terraform -chdir=test/terraform/cloud/state/aws plan -detailed-exitcode
rm test/terraform/cloud/state/aws/terraform.tfstate test/terraform/cloud/state/aws/terraform.tfstate.backup
aws s3 ls "s3://$STATE_BUCKET/" --recursive --profile infraweave-lab --region eu-north-1
```

**Expected:** the plan reports `No changes.` and exits 0. The listing
shows `state/aws/terraform.tfstate`, read as the operator.

**Common failures:**

- `init` asks for the bucket: the `-backend-config` flag is missing. No
  backend block names the bucket.
- `AccessDenied` on the listing: the bucket policy doesn't admit the
  caller. The operator is admitted only by its exact ARN in the bucket's
  own account. Check that `infraweave-lab` signs in as the user from 1.2.

From here on, the bucket looks like this. Each root's key is its directory
below `test/terraform/cloud`. During an apply, a `.tflock` object sits
beside the key it locks.

```text
s3://<state bucket>/
  state/aws/terraform.tfstate
  landing-zone/{aws,azure,gcp}/terraform.tfstate
  dns/{aws,azure,gcp}/terraform.tfstate
  budget-alerts/{aws,azure,gcp}/terraform.tfstate
  workers-identity/{aws,azure,gcp}/terraform.tfstate
  objectstore/{aws,azure,gcp}/terraform.tfstate
  kek/{aws,azure,gcp}/terraform.tfstate
  reaper-identity/{aws,azure,gcp}/terraform.tfstate
  runs/<owner>/...
```

`runs/` belongs to the cloud runs: only the run-state role reaches it,
and nothing in this guide writes there.

## Phase 3: Landing zones

Every other root applies into the account a landing zone creates or
adopts. None of them writes a secret. The next roots read their outputs
into their own `terraform.tfvars`.

```sh
export DEDICATED_ACCOUNT_EMAIL=aws-account@example.com
export GCP_PROJECT_ID=example-project
export GCP_FEDERATION_PROJECT_ID=example-federation-project
export GCP_INTEGRATION_PROJECT_ID=example-integration-project
export GCP_BILLING_ACCOUNT=000000-000000-000000
export GCP_ORG_ID=000000000000
```

### 3.1 `landing-zone/aws`

- **What:** creates the AWS Organization (all features, no trusted services),
  an organizational unit, and one member account, the dedicated account,
  whose `OrganizationAccountAccessRole` the management account can assume.
- **When:** once, after Phase 2.
- **Why:** every AWS root except `state/aws` applies into this account
  through that role, its `role_arn` output.

`email` must be unique across all AWS accounts, and AWS keeps it reserved
after the account closes. `parent_id` is optional.

```sh
cat > test/terraform/cloud/landing-zone/aws/terraform.tfvars <<EOF
email = "$DEDICATED_ACCOUNT_EMAIL"
EOF
AWS_PROFILE="$MGMT_PROFILE" infraweave-lab bootstrap landing-zone/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/landing-zone-aws"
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
export DEDICATED_ACCOUNT_ID=$(root_output landing-zone/aws account_id)
export LANDING_ZONE_ROLE_ARN=$(root_output landing-zone/aws role_arn)
echo "$DEDICATED_ACCOUNT_ID $LANDING_ZONE_ROLE_ARN"
```

### 3.2 The operator's assume-role policy and a dedicated account profile

- **What:** gives the operator its one inline policy, which lets it assume
  the dedicated account's administrator role, and adds a CLI profile,
  `infraweave-lab-admin`, that does so.
- **When:** once, after 3.1.
- **Why:** every AWS root in the dedicated account applies as the operator
  through `landing_zone_role_arn`, and the checks in this guide read the
  dedicated account through the new profile.

```sh
aws iam put-user-policy --user-name infraweave-lab-operator --policy-name assume-lab --profile "$MGMT_PROFILE" --policy-document "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":[\"sts:AssumeRole\",\"sts:TagSession\"],\"Resource\":\"$LANDING_ZONE_ROLE_ARN\"}]}"
aws configure set role_arn "$LANDING_ZONE_ROLE_ARN" --profile infraweave-lab-admin
aws configure set source_profile infraweave-lab --profile infraweave-lab-admin
aws configure set region eu-north-1 --profile infraweave-lab-admin
aws sts get-caller-identity --profile infraweave-lab-admin --query Account --output text
```

**Expected:** the last command prints `$DEDICATED_ACCOUNT_ID`.

**Common failures:**

- `AccessDenied` on `sts:AssumeRole`: the policy names a different ARN.
  Compare it with `aws iam get-user-policy --user-name
  infraweave-lab-operator --policy-name assume-lab --profile <!-- vocabulary:allow -->
  "$MGMT_PROFILE"`.

### `landing_zone_role_arn` decides the account

Every AWS root in the dedicated account (`dns/aws`, `budget-alerts/aws`,
`workers-identity/aws`, `objectstore/aws`, `kek/aws` and
`reaper-identity/aws`) takes `landing_zone_role_arn`. Its default is null,
so preflight doesn't require it:

- **Set:** the provider assumes the role and accepts only the dedicated
  account (`allowed_account_ids`). The root applies into the dedicated
  account.
- **Null or absent:** the provider applies into the account of whatever
  credentials it has. As `AWS_PROFILE=infraweave-lab`, that is the
  management account, as the operator.

If a root is applied one way and later planned the other way, the plan
looks in the other account. It shows "N to add" for everything, because
none of its resources exist there, and as the operator it also fails with
403 `AccessDenied` errors. Set `landing_zone_role_arn` in every AWS root
below, and before you type the root's name, check that the file names the
dedicated account:

```sh
grep -H landing_zone_role_arn test/terraform/cloud/*/aws/terraform.tfvars
```

On a root that has state, a plan that adds what already exists means it is
looking at the wrong account. Don't type its name. See
[10.4](#104-recovering-a-root-applied-into-the-wrong-account).

### 3.3 `landing-zone/azure`

- **What:** adopts the existing dedicated subscription by ID and records it
  and its tenant. It creates nothing.
- **When:** once, after Phase 2.
- **Why:** every Azure root takes its `subscription_id` output.

```sh
cat > test/terraform/cloud/landing-zone/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
infraweave-lab bootstrap landing-zone/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/landing-zone-azure"
```

**Expected:** `Plan: 0 to add, 0 to change, 0 to destroy.` with two
output lines, `subscription_id` and `tenant_id`. The changed outputs
still bring up the prompt. Type `landing-zone/azure` so the state is
written.

### 3.4 `landing-zone/gcp`

- **What:** creates the dedicated project, linked to the billing account,
  with no default network, and enables the APIs the other roots use; and
  beside it the federation project, with the same billing account and
  parent, where only the credential federation relying parties live,
  with their APIs and Data Access audit logs; and the integration
  project, with no billing account and only the IAM and IAM Credentials
  APIs, where the servers create Google Cloud integrations' service
  accounts. Google IAM cannot hold a grant on workload identity pools or
  service accounts to names, so the CI may administer those, and a server
  create them, only in a project that holds no other identity.
- **When:** once, after Phase 2.
- **Why:** every Google Cloud root takes its `project_id` output, and
  `budget-alerts/gcp` and `reaper-identity/gcp` also take
  `project_number` and `federation_project_number`;
  `workers-identity/gcp` and `reaper-identity/gcp` take
  `federation_project_id` and `integration_project_id`.

Set exactly one of `org_id` and `folder_id`. Each project ID is unique
across Google Cloud and can't be reused for 30 days after deletion, and
the three must differ.

```sh
cat > test/terraform/cloud/landing-zone/gcp/terraform.tfvars <<EOF
project_id             = "$GCP_PROJECT_ID"
federation_project_id  = "$GCP_FEDERATION_PROJECT_ID"
integration_project_id = "$GCP_INTEGRATION_PROJECT_ID"
billing_account        = "$GCP_BILLING_ACCOUNT"
org_id                 = "$GCP_ORG_ID"
EOF
infraweave-lab bootstrap landing-zone/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/landing-zone-gcp"
```

**Expected:** three projects, one project service per API of each, and
the federation project's three audit configs to add. Type
`landing-zone/gcp`.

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
export GCP_PROJECT_ID=$(root_output landing-zone/gcp project_id)
export GCP_PROJECT_NUMBER=$(root_output landing-zone/gcp project_number)
export GCP_FEDERATION_PROJECT_ID=$(root_output landing-zone/gcp federation_project_id)
export GCP_INTEGRATION_PROJECT_ID=$(root_output landing-zone/gcp integration_project_id)
export GCP_FEDERATION_PROJECT_NUMBER=$(root_output landing-zone/gcp federation_project_number)
gcloud projects list --format='table(projectId,name,projectNumber)'
grep -H project_id test/terraform/cloud/*/gcp/terraform.tfvars
```

**Expected:** `$GCP_PROJECT_ID` and `$GCP_PROJECT_NUMBER` match one row of
the list. Every `project_id` the `grep` prints is `$GCP_PROJECT_ID`. Run
the `grep` again before each Google Cloud root you bootstrap.

## Phase 4: DNS and budgets

### 4.1 `dns/azure` and `dns/gcp`

- **What:** creates the Azure zone `azure.<test domain>`, in a resource group
  of its own, and the Cloud DNS managed zone `gcp.<test domain>`.
- **When:** once, after their landing zones, and before `dns/aws`.
- **Why:** `dns/aws` delegates both zones through its `child_zones`, and the
  `workers-identity` and `reaper-identity` roots of Azure and Google Cloud
  grant record changes in them.

```sh
cat > test/terraform/cloud/dns/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
cat > test/terraform/cloud/dns/gcp/terraform.tfvars <<EOF
project_id = "$GCP_PROJECT_ID"
EOF
infraweave-lab bootstrap dns/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/dns-azure"
infraweave-lab bootstrap dns/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/dns-gcp"
```

If you use your own domain, add `domain = "azure.<your domain>"` and
`domain = "gcp.<your domain>"` to these files.

**Expected:** `dns/azure` adds a resource group and a zone. `dns/gcp` adds
the DNS API and a managed zone.

### 4.2 `dns/aws`

- **What:** creates the public Route 53 zone `<test domain>` in the
  dedicated account, with an NS delegation for each child zone.
- **When:** once, after 4.1, and again whenever a child zone's name servers
  change.
- **Why:** the test domain is delegated once, to this zone, and the Azure
  and Google zones resolve through it. `workers-identity/aws` and
  `reaper-identity/aws` take its `zone_id`.

```sh
export AZURE_NAME_SERVERS=$(root_output dns/azure name_servers)
export GCP_NAME_SERVERS=$(root_output dns/gcp name_servers)
cat > test/terraform/cloud/dns/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LANDING_ZONE_ROLE_ARN"
child_zones = {
  azure = $AZURE_NAME_SERVERS
  gcp   = $GCP_NAME_SERVERS
}
EOF
AWS_PROFILE=infraweave-lab infraweave-lab bootstrap dns/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/dns-aws"
```

**Expected:** `Plan: 3 to add, 0 to change, 0 to destroy.`: the zone and
two NS records.

### 4.3 Delegate the test domain

- **What:** points the test domain at `dns/aws`'s name servers at its
  registrar or parent zone.
- **When:** once, after 4.2, outside Terraform.
- **Why:** until the domain is delegated, no record in any test DNS zone
  resolves publicly.

```sh
export TEST_DOMAIN=test.example.com
root_output dns/aws name_servers
```

Add those four name servers as the NS records of `$TEST_DOMAIN` at the
registrar. Then, once the change has propagated:

```sh
dig +short NS "$TEST_DOMAIN"
dig +short NS "azure.$TEST_DOMAIN"
dig +short NS "gcp.$TEST_DOMAIN"
```

**Expected:** the Route 53, Azure DNS and Cloud DNS name servers, in that
order.

### 4.4 `budget-alerts/aws`, `budget-alerts/azure`, `budget-alerts/gcp`

- **What:** creates budgets that e-mail you as each dedicated account's
  spend grows: 50 USD a month and 15 USD a day on AWS, and 50 a month on
  Azure and Google Cloud.
- **When:** once, any time after the landing zones.
- **Why:** they are the spend backstop behind each run's own cleanup and
  the reaper. They only notify, and they write no secret. See
  [the cloud README](../../test/terraform/cloud/README.md) for the
  thresholds.

```sh
export BUDGET_EMAIL=you@example.com
cat > test/terraform/cloud/budget-alerts/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LANDING_ZONE_ROLE_ARN"
notification_emails   = ["$BUDGET_EMAIL"]
EOF
cat > test/terraform/cloud/budget-alerts/azure/terraform.tfvars <<EOF
subscription_id     = "$AZURE_SUBSCRIPTION_ID"
notification_emails = ["$BUDGET_EMAIL"]
EOF
cat > test/terraform/cloud/budget-alerts/gcp/terraform.tfvars <<EOF
project_id                = "$GCP_PROJECT_ID"
project_number            = "$GCP_PROJECT_NUMBER"
federation_project_number = "$GCP_FEDERATION_PROJECT_NUMBER"
billing_account           = "$GCP_BILLING_ACCOUNT"
notification_emails       = ["$BUDGET_EMAIL"]
EOF
AWS_PROFILE=infraweave-lab infraweave-lab bootstrap budget-alerts/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/budget-alerts-aws"
infraweave-lab bootstrap budget-alerts/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/budget-alerts-azure"
infraweave-lab bootstrap budget-alerts/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/budget-alerts-gcp"
```

**Expected:** `budget-alerts/aws` adds two budgets, `budget-alerts/azure`
one, and `budget-alerts/gcp` two APIs, one notification channel per
address, and a budget filtered to the test project and the federation
project. On a root applied before the federation project existed, the
plan changes the budget in place to add the federation project to its
filter.

**Common failures:**

- Azure rejects the budget's amount or currency: if the subscription
  bills in another currency, add `monthly_limit` in that currency.
- Google rejects the budget: `currency_code` (default `USD`) must be the
  billing account's currency. `notification_emails` holds at most five
  addresses.
- `budget-alerts/gcp` fails with permission denied on the billing account:
  you need `roles/billing.costsManager` on it.

## Phase 5: GitHub environments

### 5.1 The environments

The repository's environments, and which of them this guide creates:

| Environment | Holds | Admits | Reviewer | Created in |
|---|---|---|---|---|
| `managed-cloud-platform` | the `WORKERS_*` secrets, each test GitHub App's `LAB_GITHUB_APP_*_<CLOUD>` and `LAB_GITHUB_HOOK_*_<CLOUD>` secrets, and the hosted VCS providers' test accounts (5.3) | `main`, `cloud-run/*` | you | 5.2 |
| `object-storage-drivers` | the `OBJECTSTORE_*` secrets | `main`, `cloud-run/*` | you | 5.2 |
| `key-encryption-keys` | the `INFRAWEAVE_TEST_*` and `KEK_*` secrets | `main`, `cloud-run/*` | you | 5.2 |
| `hosted-vcs-providers` | the `local-machine` test GitHub App (`VCS_GITHUB_*`) and the other version control providers' secrets | as [vcs-provider-integration.md](vcs-provider-integration.md) says | as that page says | not by this guide |
| `hosted-chat-services` | the test chat apps' `CHAT_*` secrets and variables | `main` | nobody | not by this guide, but as [chat-service-integration.md](chat-service-integration.md#provisioned-test-infrastructure-and-prerequisites) says |

The reaper waits on no environment. Its credentials, every one named
`LAB_REAPER_*`, are repository secrets (5.4 and 6.5), and each cloud's
trust admits its job from `main` alone.

`bootstrap` writes each environment root's secrets to its environment
and refuses a root whose environment is missing; it writes a repository
root's, the `reaper-identity/*` roots', to the repository. The AWS and
Azure trust admits only these environments' token subjects, and the
reaper's on `main`.

### 5.2 The reviewed environments

- **What:** creates `managed-cloud-platform`, `object-storage-drivers` and
  `key-encryption-keys`, each admitting only `main` and `cloud-run/*`,
  with you as required reviewer.
- **When:** once, before Phase 6.
- **Why:** every run in them can spend money or reach a key, so the
  reviewer approves each one. Anyone with write access can push a
  `cloud-run/*` branch, so the approval is the control.

```sh
export REVIEWER_ID=$(gh api user --jq .id)
for env in managed-cloud-platform object-storage-drivers key-encryption-keys; do
  printf '{"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true},"reviewers":[{"type":"User","id":%s}]}' "$REVIEWER_ID" | gh api -X PUT "repos/$GITHUB_REPO/environments/$env" --input -
  for b in main 'cloud-run/*'; do
    gh api -X POST "repos/$GITHUB_REPO/environments/$env/deployment-branch-policies" -f name="$b" -f type=branch
  done
done
gh api "repos/$GITHUB_REPO/environments" --jq '.environments[] | [.name, ([.protection_rules[]?.type] | join(","))] | @tsv'
```

**Expected:** the last command lists the three environments, each with
`required_reviewers`, beside `hosted-vcs-providers`.

**Common failures:**

- `HTTP 404` or `403`: `gh` isn't signed in as a repository admin. See 1.5.
- `HTTP 422` on a branch policy that already exists: it's there already.
  You can ignore it.

### 5.3 The shared test account secrets

- **What:** writes the hosted VCS providers' test accounts as eleven
  secrets of `managed-cloud-platform`, the manual secrets
  `workers-identity/aws` lists in `bootstrap.yaml`.
- **When:** once, after 5.2; the GitHub pair can wait for Phase 7, which
  writes it.
- **Why:** the cloud runs in `managed-cloud-platform` create run
  repositories with them. The reaper reads none of them (5.4).

Each `gh secret set` asks for the value. The values are those
[bootstrap.md](bootstrap.md#the-shared-test-account-secrets) defines: the
gitlab.com test group's path and its owner's `api` token, and the
Bitbucket Cloud and Azure DevOps values of the `hosted-vcs-providers`
environment's `VCS_*` settings of the same suffix.

```sh
for s in LAB_GITLAB_GROUP LAB_GITLAB_TOKEN \
  LAB_BITBUCKET_CLOUD_WORKSPACE LAB_BITBUCKET_CLOUD_PROJECT_KEY LAB_BITBUCKET_CLOUD_EMAIL LAB_BITBUCKET_CLOUD_API_TOKEN \
  LAB_AZURE_DEVOPS_ORGANIZATION_URL LAB_AZURE_DEVOPS_PROJECT LAB_AZURE_DEVOPS_PAT; do
  gh secret set "$s" --env managed-cloud-platform --repo "$GITHUB_REPO"
done
gh secret list --env managed-cloud-platform --repo "$GITHUB_REPO"
```

**Expected:** the list shows the nine names among the environment's
others, and after Phase 7 `LAB_GITHUB_ORGANIZATION` and
`LAB_GITHUB_ADMIN_TOKEN` too.

### 5.4 The reaper's credentials

- **What:** creates the reaper's four hosted VCS credentials, each a
  dedicated identity named `infraweave-lab-resource-reaper` that can list, read and
  delete repositories and nothing else, and writes them as the ten
  repository secrets `repository.manual` in `bootstrap.yaml` lists.
- **When:** once, any time before the reaper's first run; a provider
  whose secrets are unset is skipped, failing nothing.
- **Why:** the reaper's job waits on no environment, so it reads
  repository secrets alone, and it never shares a cloud run's
  credential.

Create each credential as
[bootstrap.md](bootstrap.md#the-reapers-credentials) says, with its
exact permissions and expiry, then write its secrets. Each
`gh secret set` without `--env` asks for the value and writes a
repository secret:

```sh
for s in LAB_REAPER_GITHUB_ORGANIZATION LAB_REAPER_GITHUB_TOKEN \
  LAB_REAPER_GITLAB_GROUP LAB_REAPER_GITLAB_TOKEN \
  LAB_REAPER_BITBUCKET_CLOUD_WORKSPACE LAB_REAPER_BITBUCKET_CLOUD_EMAIL LAB_REAPER_BITBUCKET_CLOUD_API_TOKEN \
  LAB_REAPER_AZURE_DEVOPS_ORGANIZATION_URL LAB_REAPER_AZURE_DEVOPS_PROJECT LAB_REAPER_AZURE_DEVOPS_PAT; do
  gh secret set "$s" --repo "$GITHUB_REPO"
done
gh secret list --repo "$GITHUB_REPO"
```

**Expected:** the list shows the ten names, and after 6.5 the
`LAB_REAPER_AWS_*`, `LAB_REAPER_AZURE_*` and `LAB_REAPER_GCP_*` ones
too. Every workflow job of the repository can read a repository secret,
`pull_request` runs from its own branches included, never a fork's; the
maintainer accepts that for these test accounts, since none of these credentials
creates anything.

**Common failures:**

- `bootstrap --check` prints `<environment>: shadows the repository
  secrets NAME, ...`: an environment holds a copy of that name, and GitHub
  gives that environment's jobs its value instead of the repository's.
  Delete the copy: `gh secret delete NAME --env <environment> --repo
  "$GITHUB_REPO"`.

## Phase 6: Identities, stores and keys

The roots below write secrets. Apply them in this order. Within a step,
the clouds are independent.

### One GitHub OIDC provider per AWS account

An AWS account can hold only one IAM OIDC provider for
`token.actions.githubusercontent.com`. `workers-identity/aws` creates and
owns it, as `aws_iam_openid_connect_provider.github`, and outputs its ARN
as `github_oidc_provider_arn`. The other AWS roots never create one:

| Root | How it finds the provider |
|---|---|
| `objectstore/aws` | `github_oidc_provider_arn` in its `terraform.tfvars`, required |
| `kek/aws` | looks it up by its URL; its plan fails until the provider exists |
| `reaper-identity/aws` | `github_oidc_provider_arn` if set, else looks it up by its URL |

So `workers-identity/aws` is the first AWS root of this phase, and
destroying it removes every other AWS root's trust. If the account already
holds a provider that `workers-identity/aws` didn't create, its apply in
6.1 fails with `EntityAlreadyExists`. Import the provider into the root
instead of deleting it, with the root's `terraform.tfvars` from 6.1 in
place:

```sh
aws iam list-open-id-connect-providers --profile infraweave-lab-admin
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/workers-identity/aws init -lockfile=readonly -backend-config="bucket=$STATE_BUCKET"
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/workers-identity/aws import aws_iam_openid_connect_provider.github "arn:aws:iam::$DEDICATED_ACCOUNT_ID:oidc-provider/token.actions.githubusercontent.com"
rm -r test/terraform/cloud/workers-identity/aws/.terraform
```

Then bootstrap `workers-identity/aws` again. If another root's state
manages the same provider, run `terraform state rm` on it in that root
first, or that root's next plan destroys it.

### 6.1 `workers-identity/aws`, `workers-identity/azure`, `workers-identity/gcp`

- **What:** creates the CI identity each cloud's worker stages and hosting
  deployment apply as, federated from the `managed-cloud-platform`
  environment and limited to the stages' names, paths and the test DNS
  zone. On AWS it also creates the account's GitHub OIDC provider and the
  run-state role `infraweave-lab-run-state`, which only the CI role and
  the reaper role may assume, for an hour, and which reads, writes and
  deletes only `runs/*` in the state bucket.
- **When:** once, after the cloud's landing zone and DNS. Apply again when
  the identity's inputs change, for example when a Google- or Azure-hosted
  server's account is added.
- **Why:** the cloud runs sign in as these identities. They write the
  `WORKERS_<CLOUD>_*` secrets of `managed-cloud-platform`, and their other
  outputs are the bounds that go into `WORKERS_<CLOUD>_INPUTS` (6.6).

`lab_zone_id`, `lab_dns_zone_id` and `lab_dns_managed_zone` are optional,
but without them the identity can't change any DNS records, and the
hosting deployments can't apply. Their values:

```sh
export LAB_ZONE_ID=$(root_output dns/aws zone_id)
export AZURE_DNS_ZONE_NAME=$(root_output dns/azure dns_zone | jq -r .name)
export AZURE_DNS_ZONE_GROUP=$(root_output dns/azure dns_zone | jq -r .resource_group_name)
export LAB_DNS_ZONE_ID=$(az network dns zone show --subscription "$AZURE_SUBSCRIPTION_ID" --resource-group "$AZURE_DNS_ZONE_GROUP" --name "$AZURE_DNS_ZONE_NAME" --query id --output tsv)
export LAB_DNS_MANAGED_ZONE=$(root_output dns/gcp dns_managed_zone)
```

```sh
cat > test/terraform/cloud/workers-identity/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LANDING_ZONE_ROLE_ARN"
lab_zone_id           = "$LAB_ZONE_ID"
state_bucket          = "$STATE_BUCKET"
EOF
cat > test/terraform/cloud/workers-identity/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
lab_dns_zone_id = "$LAB_DNS_ZONE_ID"
EOF
cat > test/terraform/cloud/workers-identity/gcp/terraform.tfvars <<EOF
project_id             = "$GCP_PROJECT_ID"
federation_project_id  = "$GCP_FEDERATION_PROJECT_ID"
integration_project_id = "$GCP_INTEGRATION_PROJECT_ID"
lab_dns_managed_zone   = "$LAB_DNS_MANAGED_ZONE"
EOF
AWS_PROFILE=infraweave-lab infraweave-lab bootstrap workers-identity/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/workers-identity-aws"
infraweave-lab bootstrap workers-identity/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/workers-identity-azure"
infraweave-lab bootstrap workers-identity/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/workers-identity-gcp"
```

**Expected:** on a first apply, only `create` lines. `workers-identity/aws`
adds the OIDC provider, the permissions boundary, the CI role and its
policies, the run-state role and its policy, and the hosting deployment's
policy. The roots write 3, 3 and 2 secrets to `managed-cloud-platform`;
the AWS ones are `WORKERS_AWS_ROLE`, `WORKERS_AWS_REGION` and
`WORKERS_AWS_RUN_STATE_ROLE`. Stop if any line is `delete`.

Then read the two AWS outputs the next roots take:

```sh
export GITHUB_OIDC_PROVIDER_ARN=$(root_output workers-identity/aws github_oidc_provider_arn)
export RUN_STATE_ROLE_ARN=$(root_output workers-identity/aws run_state_role_arn)
echo "$GITHUB_OIDC_PROVIDER_ARN $RUN_STATE_ROLE_ARN"
```

The optional cross-cloud inputs (`gcp_service_accounts`,
`azure_tenant_id`, `azure_managed_identities`,
`azure_managed_identity_client_ids`, `entra_web_identity_roles`
and `azure_application_client_id`, `workers-identity/azure`'s
`operator_application.client_id`, among others) come from the other
`workers-identity` roots and the hosting deployments, so they're empty on
a first setup. The
[cloud README](../../test/terraform/cloud/README.md) says what each adds.

**Common failures:**

- `EntityAlreadyExists` on `aws_iam_openid_connect_provider.github`: the
  account holds a provider already. Import it, as above.
- `AuthorizationFailed` on an Azure role definition or assignment: you
  need Owner on the subscription.
- A missing-API error on Google Cloud: the API's enablement in
  `landing-zone/gcp` can take a few minutes to take effect. Bootstrap
  again.

### 6.2 `state/aws` again: admitting the run-state role

- **What:** adds the run-state role to the state bucket's policy: allowed
  to read, write and delete objects and list under `runs/`, and denied
  every other object, every other listing and every bucket change.
- **When:** once, after 6.1, and again whenever `workers-identity/aws`
  recreates the run-state role.
- **Why:** the role lives in the dedicated account and the bucket in the
  management account, so the bucket must allow what the role's own policy
  grants. Only the management administrator may change the bucket's
  policy, so this root runs as that profile.

```sh
cat >> test/terraform/cloud/state/aws/terraform.tfvars <<EOF
run_state_role_arn   = "$RUN_STATE_ROLE_ARN"
EOF
cat test/terraform/cloud/state/aws/terraform.tfvars
AWS_PROFILE="$MGMT_PROFILE" infraweave-lab bootstrap state/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/state-aws"
```

**Expected:** the file sets `admin_principal_arns`, `bucket` and
`run_state_role_arn`, each once. `Plan: 0 to add, 1 to change, 0 to
destroy.`: the bucket policy. It writes no secret. Stop if the plan
touches the bucket itself.

**Common failures:**

- `MalformedPolicy: Invalid principal`: the run-state role doesn't exist,
  or the ARN is wrong. Read it again from 6.1.
- `AccessDenied` on `PutBucketPolicy`: the provider ran as the operator.
  Prefix the command with `AWS_PROFILE="$MGMT_PROFILE"`.

### 6.3 `objectstore/aws`, `objectstore/azure`, `objectstore/gcp`

- **What:** creates a bucket or container that deletes objects after a day,
  and a writer identity and a deleter identity, assumable only from the
  `object-storage-drivers` environment.
- **When:** once, after the cloud's landing zone, and on AWS after
  `workers-identity/aws`.
- **Why:** `cloud-hosting-environments.yml` runs the object store
  contract against them each week when its inputs changed. Its
  `object-storage-drivers` capability profile files read the
  `OBJECTSTORE_*` secrets these roots write.

```sh
cat > test/terraform/cloud/objectstore/aws/terraform.tfvars <<EOF
landing_zone_role_arn    = "$LANDING_ZONE_ROLE_ARN"
github_oidc_provider_arn = "$GITHUB_OIDC_PROVIDER_ARN"
EOF
cat > test/terraform/cloud/objectstore/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
cat > test/terraform/cloud/objectstore/gcp/terraform.tfvars <<EOF
project_id = "$GCP_PROJECT_ID"
EOF
AWS_PROFILE=infraweave-lab infraweave-lab bootstrap objectstore/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/objectstore-aws"
infraweave-lab bootstrap objectstore/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/objectstore-azure"
infraweave-lab bootstrap objectstore/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/objectstore-gcp"
```

**Expected:** `objectstore/aws` plans `8 to add`: the bucket and its
settings, and two roles with their inline policies. The three roots write
4, 6 and 4 secrets to `object-storage-drivers`.

**Common failures:**

- `preflight: inputs` naming `github_oidc_provider_arn`: the variable is
  required. Set it from 6.1.
- `github_oidc_provider_arn must be the ARN of the IAM OIDC provider`:
  `$GITHUB_OIDC_PROVIDER_ARN` was empty when the file was written. Read it
  again and rewrite the file.
- `BucketAlreadyExists` on the AWS bucket: its name ends in the account
  ID, so this means the root is planning in an account that already has
  it. See [10.4](#104-recovering-a-root-applied-into-the-wrong-account).

### 6.4 `kek/aws`, `kek/azure`, `kek/gcp`

- **What:** creates the KMS and Key Vault keys that the key encryption and
  signing live tests use, and in each cloud a CI identity,
  `infraweave-kek-ci`, trusted only by the `key-encryption-keys`
  environment, with rights on those keys alone: sign, verify, read the
  public key and describe on AWS; `Key Vault Crypto User` on the vault on
  Azure; crypto roles on its own keys on Google Cloud.
- **When:** once, after the cloud's landing zone, and on AWS after
  `workers-identity/aws`, whose OIDC provider `kek/aws` trusts. Apply
  again whenever a `kek` root changes.
- **Why:** the `key-encryption-keys` live tests read the `INFRAWEAVE_TEST_*`
  secrets and sign in through the `KEK_*` ones.

`kek/aws` has no required variable, but preflight still needs its file,
and the file must set `landing_zone_role_arn`, or the keys land in the
management account:

```sh
cat > test/terraform/cloud/kek/aws/terraform.tfvars <<EOF
landing_zone_role_arn = "$LANDING_ZONE_ROLE_ARN"
EOF
cat > test/terraform/cloud/kek/azure/terraform.tfvars <<EOF
subscription_id = "$AZURE_SUBSCRIPTION_ID"
EOF
cat > test/terraform/cloud/kek/gcp/terraform.tfvars <<EOF
project_id = "$GCP_PROJECT_ID"
EOF
AWS_PROFILE=infraweave-lab infraweave-lab bootstrap kek/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/kek-aws"
infraweave-lab bootstrap kek/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/kek-azure"
infraweave-lab bootstrap kek/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/kek-gcp"
```

**Expected:** `kek/aws` adds two KMS keys and the CI role with its
policy. `kek/azure` adds a resource group, a vault, a role assignment for
you, three keys, and the CI identity with its federated credential and
role assignment. `kek/gcp` adds the KMS API, a key ring and its keys, and
a workload identity pool and provider, the CI service account and its
grants. The three roots write 4, 6 and 6 secrets to
`key-encryption-keys`.

**Common failures:**

- `kek/aws` fails to read `aws_iam_openid_connect_provider`: the provider
  doesn't exist in the dedicated account. Do 6.1 first.
- `kek/azure` fails to create a key right after the vault: the role
  assignment that lets you manage keys takes a minute to take effect.
  Bootstrap again.
- `kek/gcp` reports that the key ring already exists: Cloud KMS never
  deletes a key ring, and a later apply adopts it, as the
  [cloud README](../../test/terraform/cloud/README.md) describes.

### 6.5 `reaper-identity/aws`, `reaper-identity/azure`, `reaper-identity/gcp`

- **What:** creates the reaper's identity in each cloud, trusted only from
  a job of the repository on `main`. It reads the dedicated account's
  inventory and deletes only what runs create, and creates, tags or
  attaches nothing:
  - AWS: the role `infraweave-lab-reaper`, for two-hour sessions, whose
    deletes need the owner tag, whose record changes in the test DNS zone
    must be `DELETE`, and which may assume the run-state role.
  - Azure: the identity `infraweave-lab-reaper`, Reader on the
    subscription, with a delete role at each run resource group and a
    record role at the test DNS zone.
  - Google Cloud: the service account `infraweave-lab-reaper`, admitted
    only to `cloud-resource-reaper.yml` on `main`, with project reads and
    the deletes of the resource types a run creates, except
    `objectstore/gcp`'s bucket and `kek/gcp`'s key ring.
- **When:** once. On AWS after `dns/aws` and
  `workers-identity/aws`; on Azure after `dns/azure` and
  `workers-identity/azure`; on Google Cloud after `dns/gcp`,
  `workers-identity/gcp`, `objectstore/gcp` and `kek/gcp`. Apply the Google
  Cloud one again if the reaper's workflow file is renamed, since its
  trust names the file.
- **Why:** the reaper removes what a lost run left behind. Its job waits
  on no environment and no reviewer, so its identities are the limit.
  Each root writes the `LAB_REAPER_<CLOUD>_*` repository secrets.

Each root's README lists what its identity can still reach:
[aws](../../test/terraform/cloud/reaper-identity/aws/README.md),
[azure](../../test/terraform/cloud/reaper-identity/azure/README.md),
[gcp](../../test/terraform/cloud/reaper-identity/gcp/README.md).

```sh
export AZURE_WORKERS_GROUP=$(root_output workers-identity/azure resource_group_name)
export AZURE_PLATFORM_GROUP=$(root_output workers-identity/azure platform_resource_group_name)
export AZURE_WORKERS_LOCATION=$(root_output workers-identity/azure location)
export OBJECTSTORE_GCP_BUCKET=$(root_output objectstore/gcp bucket)
cat > test/terraform/cloud/reaper-identity/aws/terraform.tfvars <<EOF
landing_zone_role_arn    = "$LANDING_ZONE_ROLE_ARN"
lab_zone_id              = "$LAB_ZONE_ID"
run_state_role_arn       = "$RUN_STATE_ROLE_ARN"
github_oidc_provider_arn = "$GITHUB_OIDC_PROVIDER_ARN"
EOF
cat > test/terraform/cloud/reaper-identity/azure/terraform.tfvars <<EOF
subscription_id             = "$AZURE_SUBSCRIPTION_ID"
run_resource_group_names    = ["$AZURE_WORKERS_GROUP", "$AZURE_PLATFORM_GROUP"]
lab_dns_zone_id             = "$LAB_DNS_ZONE_ID"
workers_resource_group_name = "$AZURE_WORKERS_GROUP"
workers_location            = "$AZURE_WORKERS_LOCATION"
EOF
cat > test/terraform/cloud/reaper-identity/gcp/terraform.tfvars <<EOF
project_id                = "$GCP_PROJECT_ID"
project_number            = "$GCP_PROJECT_NUMBER"
federation_project_id     = "$GCP_FEDERATION_PROJECT_ID"
federation_project_number = "$GCP_FEDERATION_PROJECT_NUMBER"
integration_project_id    = "$GCP_INTEGRATION_PROJECT_ID"
lab_dns_managed_zone      = "$LAB_DNS_MANAGED_ZONE"
protected_bucket_names    = ["$OBJECTSTORE_GCP_BUCKET"]
EOF
AWS_PROFILE=infraweave-lab infraweave-lab bootstrap reaper-identity/aws --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/reaper-identity-aws"
infraweave-lab bootstrap reaper-identity/azure --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/reaper-identity-azure"
infraweave-lab bootstrap reaper-identity/gcp --repo "$GITHUB_REPO" --directory "$HOME/infraweave-lab-bootstrap/reaper-identity-gcp"
```

**Expected:** only `create` lines. The roots write 4, 4 and 3 secrets to
the repository. [8.2](#82-the-grants) proves each identity's limits.

**Common failures:**

- `preflight: GitHub sign-in`: `gh` isn't signed in as a repository
  admin. See 1.5.
- `preflight: prerequisite objectstore/gcp` or `kek/gcp`: apply those
  first; `reaper-identity/gcp` protects their bucket and key ring by name.
- `run_resource_group_names must not name a one-time root's *-ci-rg
  group`: the list names a group that holds identities or vaults, which
  the reaper must never delete in. Use the two `workers-identity/azure`
  outputs above.
- `AuthorizationFailed` on an Azure role definition: you need Owner on the
  subscription. On Google Cloud, a permission error on a custom role or
  workload identity pool means you need owner on the project.

### 6.6 `WORKERS_<CLOUD>_INPUTS`

- **What:** writes, by hand, the private inputs file each cloud's run
  reads, as the `managed-cloud-platform` secrets `WORKERS_AWS_INPUTS`,
  `WORKERS_AZURE_INPUTS` and `WORKERS_GCP_INPUTS`.
- **When:** once, after 6.1, and again whenever the inputs change.
  `bootstrap` never writes these secrets, and `--check` reports them missing
  until you do.
- **Why:** a cloud run applies the hosting deployment and each cloud's
  worker cluster and worker pool deployment under the CI identity from 6.1,
  inside the bounds that root outputs (`stage_scope` on AWS,
  `resource_group_name` and `location` on Azure, `node_service_account` on
  Google Cloud). A run hosted on one cloud reads all three files.

The file's keys (`cloud`, `cluster`, `deployment`, `setup` and, on the
hosting environment's own cloud, `hosting`) and a redacted example per
cloud are in
[provisioned-test-infrastructure.md](provisioned-test-infrastructure.md#inputs).
The values `workers-identity` bounds the stages with are printed by:

```sh
root_output workers-identity/aws stage_scope
root_output workers-identity/azure resource_group_name
root_output workers-identity/azure location
root_output workers-identity/gcp node_service_account
```

Keep each file outside the checkout, readable only by you, and write it as
the secret:

```sh
chmod 600 "$HOME/infraweave-lab-bootstrap/workers-aws-inputs.json"
gh secret set WORKERS_AWS_INPUTS --env managed-cloud-platform --repo "$GITHUB_REPO" < "$HOME/infraweave-lab-bootstrap/workers-aws-inputs.json"
```

Do the same for `WORKERS_AZURE_INPUTS` and `WORKERS_GCP_INPUTS`.

## Phase 7: The test GitHub Apps

- **What:** registers one test GitHub App for each cloud hosting
  environment, `aws`, `azure` and `gcp`, installs each on the test
  organization, and writes their twelve secrets to
  `managed-cloud-platform` and the two shared ones to the repository.
- **When:** once, after Phase 5. The `local-machine` App, which
  `hosted-vcs-providers` holds, stays as it is; nothing is copied from it.
- **Why:** every cloud run clones its source repository through the test
  GitHub App of its hosting environment, and an App has one webhook URL,
  so each hosting environment has its own App, webhook and lease, and the
  three clouds' runs can overlap.

For each of `aws`, `azure` and `gcp`, as `$CLOUD` and `$CLOUD_UPPER`:

```sh
export CLOUD=aws
export CLOUD_UPPER=AWS
```

1. In the test organization's settings (Developer settings, GitHub Apps,
   New GitHub App), register an App owned by the organization, named for
   its hosting environment, such as `infraweave-test-aws` (no code reads
   the name). Give it exactly the permissions, the event subscriptions and
   the parked webhook URL of the `local-machine` App, read from that App's
   settings page. Generate a private key and save it outside the checkout
   as `$HOME/infraweave-lab-bootstrap/app-$CLOUD.pem`, readable only by
   you.
2. Derive the webhook secret, and note the readiness value the command
   prints:

   ```sh
   export APP_ID=000000
   chmod 600 "$HOME/infraweave-lab-bootstrap/app-$CLOUD.pem"
   INFRAWEAVE_TEST_VCS_USER="$APP_ID" INFRAWEAVE_TEST_VCS_TOKEN="$(cat "$HOME/infraweave-lab-bootstrap/app-$CLOUD.pem")" infraweave-lab app secret --secret-file "$HOME/infraweave-lab-bootstrap/webhook-secret-$CLOUD"
   ```

3. On the App's settings page, set the webhook secret to the content of
   that file, then delete the file:

   ```sh
   cat "$HOME/infraweave-lab-bootstrap/webhook-secret-$CLOUD"
   rm "$HOME/infraweave-lab-bootstrap/webhook-secret-$CLOUD"
   ```

4. Install the App on the test organization with access to all
   repositories: each run creates its own.
5. Write the App's four secrets, with the readiness value from step 2 and
   the parked webhook URL from step 1:

   ```sh
   export HOOK_READY=readiness-value-from-step-2
   export HOOK_PARKED_URL=https://parked.example.com/hook
   printf '%s' "$APP_ID" | gh secret set "LAB_GITHUB_APP_ID_$CLOUD_UPPER" --env managed-cloud-platform --repo "$GITHUB_REPO"
   gh secret set "LAB_GITHUB_APP_PRIVATE_KEY_$CLOUD_UPPER" --env managed-cloud-platform --repo "$GITHUB_REPO" < "$HOME/infraweave-lab-bootstrap/app-$CLOUD.pem"
   printf '%s' "$HOOK_READY" | gh secret set "LAB_GITHUB_HOOK_READY_$CLOUD_UPPER" --env managed-cloud-platform --repo "$GITHUB_REPO"
   printf '%s' "$HOOK_PARKED_URL" | gh secret set "LAB_GITHUB_HOOK_PARKED_URL_$CLOUD_UPPER" --env managed-cloud-platform --repo "$GITHUB_REPO"
   ```

6. Check the App's setup, then park its hook and read it back:

   ```sh
   LAB_GITHUB_APP_ID="$APP_ID" LAB_GITHUB_APP_PRIVATE_KEY="$(cat "$HOME/infraweave-lab-bootstrap/app-$CLOUD.pem")" LAB_GITHUB_HOOK_READY="$HOOK_READY" LAB_GITHUB_HOOK_PARKED_URL="$HOOK_PARKED_URL" infraweave-lab app check
   LAB_GITHUB_APP_ID="$APP_ID" LAB_GITHUB_APP_PRIVATE_KEY="$(cat "$HOME/infraweave-lab-bootstrap/app-$CLOUD.pem")" LAB_GITHUB_HOOK_PARKED_URL="$HOOK_PARKED_URL" infraweave-lab app restore --parked
   ```

   **Expected:** both exit 0. `app check` makes no API call;
   `restore --parked` points the hook at its parked URL and fails unless
   it reads it back parked.

Then, once for all three, write the two shared secrets of
`managed-cloud-platform` (5.3): the test organization's login,
and the token that creates and deletes run repositories, which is no
App's credential, the fine-grained token
[bootstrap.md](bootstrap.md#the-shared-test-account-secrets) defines:

```sh
export TEST_ORGANIZATION=example-test-org
printf '%s' "$TEST_ORGANIZATION" | gh secret set LAB_GITHUB_ORGANIZATION --env managed-cloud-platform --repo "$GITHUB_REPO"
gh secret set LAB_GITHUB_ADMIN_TOKEN --env managed-cloud-platform --repo "$GITHUB_REPO"
gh secret list --env managed-cloud-platform --repo "$GITHUB_REPO"
```

The second `gh secret set` asks for the token. **Expected:** the list
shows `LAB_GITHUB_APP_ID_`, `LAB_GITHUB_APP_PRIVATE_KEY_`,
`LAB_GITHUB_HOOK_READY_` and `LAB_GITHUB_HOOK_PARKED_URL_` for each of
`AWS`, `AZURE` and `GCP`, twelve beside the `WORKERS_*` secrets, and
`LAB_GITHUB_ORGANIZATION` and `LAB_GITHUB_ADMIN_TOKEN`.

Delete the private keys from the bootstrap directory once the secrets are
written, unless you keep them in a password manager instead: GitHub
can't give a secret back, and a lost key means generating a new one.

**Common failures:**

- `app check` names `LAB_GITHUB_HOOK_READY`: the readiness value belongs
  to another key. Derive it again with this App's key.
- `restore --parked` fails: the App's private key or ID is wrong, or the
  App isn't installed yet.

A run's job sets the four `LAB_GITHUB_*` App variables from its own
hosting environment's secrets, and `infraweave-lab preflight` fails naming
the App when one isn't set up, isn't installed for every repository, or
is leased.

## Phase 8: Verify

### 8.1 `bootstrap --check`

- **What:** lists the repository secrets that are missing, then, per
  environment, the secrets that are missing and those that shadow a
  repository secret, and per root, whether its state is in the bucket. It
  applies nothing.
- **When:** after Phase 6, and whenever you change a root.
- **Why:** it proves that everything the cloud workflows read from the
  roots is set.

```sh
infraweave-lab bootstrap --check --repo "$GITHUB_REPO"
```

**Expected:** exit 0, with these lines:

```text
repository: all 21 secrets present
managed-cloud-platform: all 34 secrets present
object-storage-drivers: all 14 secrets present
key-encryption-keys: all 17 secrets present
landing-zone/aws: applied
```

and one `applied` line for each of the 22 roots in `bootstrap.yaml`.
`--check <root>/<cloud>` checks one root's secrets, in its environment,
shadows included, or in the repository, and its state alone. `--check`
counts the mapped secrets and the manual ones: the `WORKERS_*_INPUTS`
secrets, the test GitHub Apps' secrets of Phase 7, the shared secrets of
5.3 and the reaper's of 5.4.

**Common failures:**

- `repository: missing NAME, ...`: write that repository secret: a
  `LAB_REAPER_<CLOUD>_*` name means bootstrapping its `reaper-identity`
  root again (6.5), any other 5.4.
- `<environment>: shadows the repository secrets NAME, ...`: delete that
  environment's copy, as 5.4 says.
- `<environment>: missing NAME, ...`: bootstrap the root that maps that
  secret again. A `WORKERS_*_INPUTS` name means 6.6, a
  `LAB_GITHUB_APP_*`, `LAB_GITHUB_HOOK_*`, `LAB_GITHUB_ORGANIZATION` or
  `LAB_GITHUB_ADMIN_TOKEN` name Phase 7, any other `LAB_*` name 5.3.
- `<root>: not applied (no state at <key>)`: that root was never
  bootstrapped, or its state was moved aside.
- `<environment>: no such environment`: see Phase 5.

### 8.2 The grants

- **What:** proves the run-state role and the reaper identities reach what
  they should and nothing more.
- **When:** after 6.5.
- **Why:** these identities delete. A grant wider than its root's README
  says is a finding, not a pass.

The run-state role admits only the CI role and the reaper, never your own
credentials, so its reach is checked against its own policy. Run as the
dedicated account's administrator:

```sh
aws iam simulate-principal-policy --profile infraweave-lab-admin --policy-source-arn "$RUN_STATE_ROLE_ARN" --action-names s3:PutObject s3:DeleteObject --resource-arns "arn:aws:s3:::$STATE_BUCKET/runs/probe/x" --query 'EvaluationResults[].[EvalActionName,EvalDecision]' --output text
aws iam simulate-principal-policy --profile infraweave-lab-admin --policy-source-arn "$RUN_STATE_ROLE_ARN" --action-names s3:GetObject --resource-arns "arn:aws:s3:::$STATE_BUCKET/state/aws/terraform.tfstate" --query 'EvaluationResults[].[EvalActionName,EvalDecision]' --output text
```

**Expected:** `allowed` for both actions under `runs/`, and
`implicitDeny` for `state/aws/terraform.tfstate`. This evaluates the
role's policy, not the bucket's; the bucket's own deny is proved from a CI
job that assumes the role, once the reaper's workflow exists.

The AWS reaper deletes only owner-tagged resources in its region:

```sh
export LAB_REAPER_AWS_ROLE=$(root_output reaper-identity/aws role_arn)
aws iam simulate-principal-policy --profile infraweave-lab-admin --policy-source-arn "$LAB_REAPER_AWS_ROLE" --action-names ec2:DeleteVpc eks:DeleteCluster rds:DeleteDBInstance --context-entries ContextKeyName=aws:RequestedRegion,ContextKeyValues=eu-north-1,ContextKeyType=string --query 'EvaluationResults[].[EvalActionName,EvalDecision]' --output text
aws iam simulate-principal-policy --profile infraweave-lab-admin --policy-source-arn "$LAB_REAPER_AWS_ROLE" --action-names ec2:DeleteVpc eks:DeleteCluster rds:DeleteDBInstance --context-entries ContextKeyName=aws:RequestedRegion,ContextKeyValues=eu-north-1,ContextKeyType=string ContextKeyName=aws:ResourceTag/io.infraweave.lab.owner,ContextKeyValues=probe,ContextKeyType=string --query 'EvaluationResults[].[EvalActionName,EvalDecision]' --output text
```

**Expected:** `implicitDeny` for all three without the owner tag, and
`allowed` with it.

The Azure reaper's role assignments:

```sh
export LAB_REAPER_AZURE_CLIENT_ID=$(root_output reaper-identity/azure client_id)
az role assignment list --assignee "$LAB_REAPER_AZURE_CLIENT_ID" --all --query '[].{role:roleDefinitionName,scope:scope}' --output tsv
```

**Expected:** `Reader` at the subscription, the delete role at each run
resource group and the record role at the test DNS zone, and nothing else.

The Google Cloud reaper can't destroy a key version in `kek/gcp`'s key
ring. Policy Troubleshooter checks this against the key's effective allow
and deny policies; it needs no grant on the reaper's account and changes
no IAM:

```sh
export LAB_REAPER_GCP_SERVICE_ACCOUNT=$(root_output reaper-identity/gcp service_account)
gcloud policy-intelligence troubleshoot-policy iam "//cloudkms.googleapis.com/projects/$GCP_PROJECT_ID/locations/global/keyRings/infraweave-ci/cryptoKeys/signing" --principal-email="$LAB_REAPER_GCP_SERVICE_ACCOUNT" --permission=cloudkms.cryptoKeyVersions.destroy
```

**Expected:** the overall access state is not granted
(`ACCESS_STATE_NOT_GRANTED`, shown as `NOT_GRANTED`). `GRANTED` is a
finding. A state that is unknown, such as a conditional binding the
Troubleshooter can't evaluate, proves nothing about the grant.

### 8.3 The first workflow run

- **What:** runs the object store contract against the three clouds with the
  identities from 6.3.
- **When:** after 8.1 passes. After that, it runs each Monday on `main`
  for each cloud whose inputs changed.
- **Why:** it's the first proof that GitHub's token federates into each
  cloud and that the grants are right.

```sh
gh workflow run cloud-hosting-environments.yml --repo "$GITHUB_REPO" --ref main \
  -f hosting-environment=all -f capability-profile=object-storage-drivers
gh run list --workflow cloud-hosting-environments.yml --repo "$GITHUB_REPO" --limit 1
```

The run waits for your approval in the `object-storage-drivers`
environment. Approve it in the browser with
`gh run view <run-id> --repo "$GITHUB_REPO" --web`, then follow it with
`gh run watch <run-id> --repo "$GITHUB_REPO"`, using the run ID from the
listing.

**Expected:** three jobs, `aws · object-storage-drivers`,
`gcp · object-storage-drivers` and `azure · object-storage-drivers`,
each passing, each log showing a `writer` phase then a `deleter`
phase.

**Common failures:**

- `<cloud>/object-storage-drivers reads <secrets>, unset or empty`: the
  error names the secrets that are missing, and the run fails in
  preflight, before it signs in.
  Bootstrap that cloud's `objectstore` root again.
- `Not authorized to perform sts:AssumeRoleWithWebIdentity`, or
  `AADSTS70021` on Azure, or a Google `unauthorized_client`: the token's
  subject doesn't match the trust. The run must be from `main` or a
  `cloud-run/` branch, in the environment. For another repository, see
  [0.4](#04-fixed-names-a-second-state-bucket-and-another-repository).

No workflow runs the `key-encryption-keys` live tests, the reaper or a
managed-cloud-platform run yet. See
[key-encryption-keys.md](key-encryption-keys.md) and the
[Today](README.md#today) table. To check `kek/aws` by hand, run the AWS
signer's live test with the key ARNs from its outputs:

```sh
INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY=$(root_output kek/aws signing_key_arn) INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY=$(root_output kek/aws federation_key_arn) AWS_PROFILE=infraweave-lab-admin AWS_REGION=eu-north-1 go test -run '^TestE2EAWSKMSLive$' ./internal/platform/crypt/signer/awskms
```

A managed-cloud-platform run takes the run-state store as
`--run-state "s3://$STATE_BUCKET"`, with `--run-state-role`, the
`WORKERS_AWS_RUN_STATE_ROLE` secret, and `--run-state-region`, by default
`eu-north-1`, and fails without a store.
[`infraweave-lab preflight`](infraweave-lab.md#infraweave-lab-preflight)
checks the store, the test DNS zone and the test GitHub App before a
reviewer approves such a run.

## Phase 9: Bringing an earlier setup up to date

- **What:** re-applies the roots of a setup built before the run-state
  role, the reaper identities, the `kek` CI identities and the narrowed
  CI grants existed.
- **When:** once, on such a setup, in this order. Read every plan before
  you type the root's name.
- **Why:** `main`'s roots no longer match that state, and a cloud run, the
  reaper and the key tests need what the new roots create.

1. Add `state_bucket = "$STATE_BUCKET"` to `workers-identity/aws`'s
   `terraform.tfvars`, and bootstrap it as in 6.1. The plan moves the OIDC
   provider from `aws_iam_openid_connect_provider.github[0]` to
   `aws_iam_openid_connect_provider.github` without replacing it, adds the
   run-state role and its policy, and narrows the CI role's policy, which
   loses the listener-rule and owner-tagged Secrets Manager actions. Stop
   if it destroys the provider. It now writes
   `WORKERS_AWS_RUN_STATE_ROLE` too.
2. Bootstrap `workers-identity/gcp` as in 6.1. The plan destroys the
   `infraweave-workers-idp` service account and its grant, which no root
   uses any more.
3. Read `GITHUB_OIDC_PROVIDER_ARN` and `RUN_STATE_ROLE_ARN` (6.1), add
   `github_oidc_provider_arn` to `objectstore/aws`'s `terraform.tfvars`,
   and bootstrap it as in 6.3. **Expected:** `No changes; nothing to
   apply.` If the plan destroys `aws_iam_openid_connect_provider.github[0]`,
   `objectstore/aws` created the provider in your setup: don't type the
   name, and move the provider first:

   ```sh
   AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/objectstore/aws init -lockfile=readonly -backend-config="bucket=$STATE_BUCKET"
   AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/objectstore/aws state rm 'aws_iam_openid_connect_provider.github[0]'
   rm -r test/terraform/cloud/objectstore/aws/.terraform
   ```

   Then import it into `workers-identity/aws`, as
   [above](#one-github-oidc-provider-per-aws-account), and bootstrap
   `workers-identity/aws` and `objectstore/aws` again.
4. Bootstrap `state/aws` with the run-state role (6.2).
5. Bootstrap the three `kek` roots (6.4). Each plan adds the CI identity
   and its grants and changes no key.
6. Bootstrap the three `reaper-identity` roots (6.5), and write the
   reaper's credentials (5.4).
7. Register the test GitHub Apps (Phase 7).
8. Run [Phase 8](#phase-8-verify).

## Phase 10: Teardown, cleanup and recovery

### 10.1 Destroying a root

- **What:** deletes one root's resources.
- **When:** only when you mean to remove that capability or all of the
  provisioned test infrastructure. There's no destroy command. You destroy
  by hand, in the reverse of the apply order: `reaper-identity/*`, `kek`,
  `objectstore`, `state/aws`'s run-state grant, `workers-identity`,
  `budget-alerts`, `dns/aws`, `dns/gcp` and `dns/azure`, then the landing
  zones.
- **Why:** later roots depend on earlier ones. `workers-identity/aws` owns
  the OIDC provider, and every other AWS root's trust goes with it, so it
  goes after `objectstore/aws`, `kek/aws` and `reaper-identity/aws`. The
  state bucket's policy names the run-state role, so before
  `workers-identity/aws` is destroyed, delete the `run_state_role_arn`
  line from `state/aws`'s `terraform.tfvars` and bootstrap `state/aws`
  again (6.2).

Run it with the same credentials and `terraform.tfvars` the root was
applied with. For example, `kek/aws`:

```sh
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/kek/aws init -lockfile=readonly -backend-config="bucket=$STATE_BUCKET"
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/kek/aws plan -destroy -out=destroy.tfplan
AWS_PROFILE=infraweave-lab terraform -chdir=test/terraform/cloud/kek/aws apply destroy.tfplan
rm -r test/terraform/cloud/kek/aws/.terraform test/terraform/cloud/kek/aws/destroy.tfplan
```

**Expected:** the destroy plan deletes only the root's own resources.
Then delete the secrets the root wrote. `bootstrap.yaml` lists them:

```sh
for s in INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY KEK_AWS_ROLE KEK_AWS_REGION; do
  gh secret delete "$s" --env key-encryption-keys --repo "$GITHUB_REPO"
done
```

Some resources outlive a destroy:

| Root | What a destroy leaves |
|---|---|
| `kek/aws` | the keys, scheduled for deletion after seven days |
| `kek/gcp` | the key ring, which Cloud KMS never deletes; key versions are destroyed a day later |
| `reaper-identity/gcp`, `kek/gcp`, `objectstore/gcp`, `workers-identity/gcp` | custom roles and workload identity pools, soft-deleted, keeping their IDs for a while |
| `landing-zone/aws` | the account, unless `close_on_destroy = true`; then AWS suspends it for 90 days. Organizations refuses to delete the Organization while it holds a member account |
| `landing-zone/azure` | the subscription, always |
| `landing-zone/gcp` | the test and federation projects, unless `delete_on_destroy = true`; then Google keeps them recoverable for 30 days |
| `state/aws` | everything: `prevent_destroy` refuses a destroy. Remove it last, by hand, once no other root has state |

### 10.2 Cleaning up your machine

- **What:** removes local files that hold the accounts' identifiers.
- **When:** after a teardown, or once you no longer need the evidence.

The `terraform.tfvars` files are gitignored, but they hold account IDs and
e-mail addresses. Keep them while the roots exist, because every later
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

### 10.3 Removing the state bucket

- **What:** deletes the state bucket.
- **When:** last, after every other root is destroyed. The bucket holds
  every root's state and its earlier versions, and each run's state under
  `runs/`. Once it's gone, any resource still standing has no state.

The bucket is versioned, so delete its objects, then their versions and
delete markers, then the bucket. Run as the management administrator that
`admin_principal_arns` names:

```sh
aws s3 rm "s3://$STATE_BUCKET" --recursive --profile "$MGMT_PROFILE"
aws s3api list-object-versions --bucket "$STATE_BUCKET" --profile "$MGMT_PROFILE" --output json --query '{Objects: [Versions, DeleteMarkers][][].{Key: Key, VersionId: VersionId}}' > "$HOME/state-versions.json"
aws s3api delete-objects --bucket "$STATE_BUCKET" --delete "file://$HOME/state-versions.json" --profile "$MGMT_PROFILE"
aws s3api delete-bucket --bucket "$STATE_BUCKET" --profile "$MGMT_PROFILE"
rm "$HOME/state-versions.json"
```

`delete-objects` takes at most 1,000 keys a call. Repeat the last two S3
commands until `list-object-versions` returns no objects.

### 10.4 Recovering a root applied into the wrong account

- **What:** moves aside the state of a root that was applied into the wrong
  AWS account, so it can be bootstrapped again into the right one.
- **When:** when a root was applied without `landing_zone_role_arn`, or with
  the wrong role, and its plan now shows everything to add, or fails with
  `AccessDenied`.
- **Why:** pointed at a new account with its old state, a root finds none of
  its resources, drops them from its state and creates them again. What it
  made in the old account stays behind, with no state.

The cleanest fix is to destroy the root with the `terraform.tfvars` and
credentials it was applied with (see 10.1), then bootstrap it with the
right values. When that destroy can't run, move the state aside instead.
Bootstrap the root again, then delete its old resources by hand. For
example, `objectstore/aws`:

```sh
aws s3 mv "s3://$STATE_BUCKET/objectstore/aws/terraform.tfstate" "s3://$STATE_BUCKET/objectstore/aws/terraform.tfstate.backup" --profile infraweave-lab --region eu-north-1
aws s3 cp "s3://$STATE_BUCKET/objectstore/aws/terraform.tfstate.backup" - --profile infraweave-lab --region eu-north-1 | jq -r '.resources[] | select(.mode == "managed") | "\(.type).\(.name)" as $r | .instances[] | "\($r) \(.attributes.arn // .attributes.id)"'
```

The second command lists what the old state managed, by ARN or ID. It is
your inventory of what to delete in the wrong account. Fix the root's
`terraform.tfvars` so it sets `landing_zone_role_arn`, then bootstrap it
again as in Phase 6. With no state, the plan adds everything, this time in
the dedicated account.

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
as in 10.3 before `delete-bucket`. Repeat the role commands for
`infraweave-objectstore-ci-deleter`. A role with managed policies also needs
`aws iam detach-role-policy` for each policy that
`aws iam list-attached-role-policies` lists. Delete the old account's
`token.actions.githubusercontent.com` OIDC provider only if nothing else in
that account trusts it, and only if `workers-identity/aws` was itself
applied there by mistake:

```sh
aws iam delete-open-id-connect-provider --open-id-connect-provider-arn "arn:aws:iam::$WRONG_ACCOUNT_ID:oidc-provider/token.actions.githubusercontent.com" --profile "$WRONG_PROFILE"
```

For `workers-identity/aws`, the run-state role moves with the root: once
it is bootstrapped in the right account, read `RUN_STATE_ROLE_ARN` again,
rewrite it in the `terraform.tfvars` of `state/aws` and
`reaper-identity/aws`, and bootstrap both again.

Once the old resources are gone and the root is bootstrapped in the right
account, delete the backup:

```sh
aws s3 rm "s3://$STATE_BUCKET/objectstore/aws/terraform.tfstate.backup" --profile infraweave-lab --region eu-north-1
```

### 10.5 Recovering a root applied into the wrong project

- **What:** moves aside the state of a Google Cloud root whose resources sit
  in another project, and rebuilds it in the landing zone's project.
- **When:** when a root's resources are in a project other than
  `landing-zone/gcp`'s `project_id`, for example after its
  `terraform.tfvars` named gcloud's default project.
- **Why:** a plan doesn't reveal this. Refresh reads each resource by its
  full ID, which includes the project, so a changed `project_id` doesn't
  show as drift. In `objectstore/gcp`, the plan might show only the two
  `google_storage_bucket_iam_member` adds. The apply then fails with
  `Error 400: Role (projects/<other-project>/roles/...) does not exist in the
  resource's hierarchy`, because a bucket can only be granted custom roles
  from its own project.

**Detect.** List the project and ID of every resource the root's state
manages. Each one should name `$GCP_PROJECT_ID`:

```sh
aws s3 cp "s3://$STATE_BUCKET/objectstore/gcp/terraform.tfstate" - --profile infraweave-lab --region eu-north-1 | jq -r '.resources[] | select(.mode == "managed") | "\(.type).\(.name)" as $r | .instances[] | "\($r) \(.attributes.project) \(.attributes.id)"'
```

**Recover.** Set the wrong project at the top. Replace the value:

```sh
export WRONG_GCP_PROJECT_ID=example-wrong-project
```

1. Move the state aside, under a key that names the wrong project:

   ```sh
   aws s3 mv "s3://$STATE_BUCKET/objectstore/gcp/terraform.tfstate" "s3://$STATE_BUCKET/objectstore/gcp/terraform.tfstate.$WRONG_GCP_PROJECT_ID.backup" --profile infraweave-lab --region eu-north-1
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
   state, the plan adds everything, this time in the right project. If the
   bucket's name changed, rewrite `protected_bucket_names` in
   `reaper-identity/gcp`'s `terraform.tfvars` and bootstrap it again.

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
   aws s3 rm "s3://$STATE_BUCKET/objectstore/gcp/terraform.tfstate.$WRONG_GCP_PROJECT_ID.backup" --profile infraweave-lab --region eu-north-1
   ```

For `kek/gcp`, use the same steps with the key `kek/gcp/terraform.tfstate`.
Cloud KMS never deletes a key ring or a key. In the wrong project, destroy
the old keys' versions with `gcloud kms keys versions destroy`, and leave
the `infraweave-ci` key ring in place.

## Reference: each root's `terraform.tfvars` and credentials

In apply order. Every root needs this file, even when it sets nothing that
preflight requires. "Required" is what preflight checks. "Set" is what
this guide also sets, because the default applies into the wrong account,
names the wrong bucket or grants nothing.

| Root | Required | Set | Value from | Provider runs as |
|---|---|---|---|---|
| `state/aws` (first apply) | `admin_principal_arns` | `bucket` | your administrator's role or user ARN; `$STATE_BUCKET` | `AWS_PROFILE="$MGMT_PROFILE"`, by hand |
| `landing-zone/aws` | `email` | | an address unique across AWS | `AWS_PROFILE="$MGMT_PROFILE"` |
| `landing-zone/azure` | `subscription_id` | | the existing dedicated subscription | `az login` |
| `landing-zone/gcp` | `project_id`, `federation_project_id`, `integration_project_id`, `billing_account` | `org_id` or `folder_id` | your choice, three different IDs; `gcloud billing accounts list`; `gcloud organizations list` | `gcloud auth application-default login` |
| `dns/azure` | `subscription_id` | | `root_output landing-zone/azure subscription_id` | `az login` |
| `dns/gcp` | `project_id` | | `root_output landing-zone/gcp project_id` | application-default credentials |
| `dns/aws` | | `landing_zone_role_arn`, `child_zones` | `root_output landing-zone/aws role_arn`; `root_output dns/azure name_servers`, `root_output dns/gcp name_servers` | `AWS_PROFILE=infraweave-lab` |
| `budget-alerts/aws` | `notification_emails` | `landing_zone_role_arn` | your address; `root_output landing-zone/aws role_arn` | `AWS_PROFILE=infraweave-lab` |
| `budget-alerts/azure` | `subscription_id`, `notification_emails` | | `root_output landing-zone/azure subscription_id` | `az login` |
| `budget-alerts/gcp` | `project_id`, `project_number`, `federation_project_number`, `billing_account`, `notification_emails` | | `root_output landing-zone/gcp project_id`, `root_output landing-zone/gcp project_number`, `root_output landing-zone/gcp federation_project_number` | application-default credentials, with `roles/billing.costsManager` |
| `workers-identity/aws` | | `landing_zone_role_arn`, `lab_zone_id`, `state_bucket`, `federation_project_number` | `root_output landing-zone/aws role_arn`; `root_output dns/aws zone_id`; `$STATE_BUCKET`; `root_output landing-zone/gcp federation_project_number` | `AWS_PROFILE=infraweave-lab` |
| `workers-identity/azure` | `subscription_id` | `lab_dns_zone_id` | `root_output landing-zone/azure subscription_id`; `az network dns zone show ... --query id` | `az login` |
| `workers-identity/gcp` | `project_id`, `federation_project_id`, `integration_project_id` | `lab_dns_managed_zone` | `root_output landing-zone/gcp project_id`, `federation_project_id` and `integration_project_id`; `root_output dns/gcp dns_managed_zone` | application-default credentials |
| `state/aws` (bootstrap) | `admin_principal_arns` | `bucket`, `run_state_role_arn` | as above; `root_output workers-identity/aws run_state_role_arn` | `AWS_PROFILE="$MGMT_PROFILE"` |
| `objectstore/aws` | `github_oidc_provider_arn` | `landing_zone_role_arn` | `root_output workers-identity/aws github_oidc_provider_arn`; `root_output landing-zone/aws role_arn` | `AWS_PROFILE=infraweave-lab` |
| `objectstore/azure` | `subscription_id` | | `root_output landing-zone/azure subscription_id` | `az login` |
| `objectstore/gcp` | `project_id` | | `root_output landing-zone/gcp project_id` | application-default credentials |
| `kek/aws` | | `landing_zone_role_arn` | `root_output landing-zone/aws role_arn` | `AWS_PROFILE=infraweave-lab` |
| `kek/azure` | `subscription_id` | | `root_output landing-zone/azure subscription_id` | `az login` |
| `kek/gcp` | `project_id` | | `root_output landing-zone/gcp project_id` | application-default credentials |
| `reaper-identity/aws` | `lab_zone_id`, `run_state_role_arn` | `landing_zone_role_arn`, `github_oidc_provider_arn` | `root_output dns/aws zone_id`; `root_output workers-identity/aws run_state_role_arn`; `root_output landing-zone/aws role_arn`; `root_output workers-identity/aws github_oidc_provider_arn` | `AWS_PROFILE=infraweave-lab` |
| `reaper-identity/azure` | `subscription_id`, `run_resource_group_names`, `lab_dns_zone_id`, `workers_resource_group_name`, `workers_location` | `launcher_identity_id` | `root_output landing-zone/azure subscription_id`; `root_output workers-identity/azure resource_group_name` and `platform_resource_group_name`; as `workers-identity/azure`; `root_output workers-identity/azure resource_group_name` and `location`; `terraform output -json launcher_identity` of `workers-identity/azure`, its `id` | `az login`, as an Owner of the subscription |
| `reaper-identity/gcp` | `project_id`, `project_number`, `federation_project_id`, `federation_project_number`, `integration_project_id`, `lab_dns_managed_zone`, `protected_bucket_names` | | `root_output landing-zone/gcp project_id`, `project_number`, `federation_project_id`, `federation_project_number` and `integration_project_id`; `root_output dns/gcp dns_managed_zone`; `[root_output objectstore/gcp bucket]` | application-default credentials, as a project owner |

Every Google Cloud root's `project_id` comes from `landing-zone/gcp`'s
`project_id` output, never from gcloud's default project. See
[3.4](#34-landing-zonegcp) and [10.5](#105-recovering-a-root-applied-into-the-wrong-project).

Whatever the provider runs as, every root's backend reads and writes its
state as the `infraweave-lab` profile, and preflight checks that profile.
