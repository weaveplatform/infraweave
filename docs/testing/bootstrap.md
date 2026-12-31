# Cloud bootstrap

## What it proves

That the cloud capability profiles' foundations exist, match the
committed roots, and feed their secrets. The one-time roots under
`test/terraform/cloud` are:

| Root | Creates | Feeds |
|---|---|---|
| `state/aws` | the state bucket every other root keeps its state in, and each cloud run's state under `runs/`; applied first by hand, then by `bootstrap` | every root's backend |
| `landing-zone/<cloud>` | the dedicated AWS account in the Organization, Azure subscription or Google project | every other root's account input |
| `dns/<cloud>` | the DNS zones under `infraweave-lab.weaveplatform.run` | the cloud deployments' zone inputs |
| `workers-identity/<cloud>` | the CI identity the `managed-cloud-platform` environment federates to, the hosting environment's server identity, the worker pool cloud's launcher identity and, on AWS, the run-state role | the `WORKERS_*` secrets |
| `reaper-identity/<cloud>` | the reaper's identity, which reads the dedicated account's inventory and deletes only owner-tagged resources, and on AWS assumes the run-state role | the `LAB_REAPER_AWS_*`, `LAB_REAPER_AZURE_*` and `LAB_REAPER_GCP_*` repository secrets |
| `objectstore/<cloud>` | the bucket and the writer and deleter identities | the `OBJECTSTORE_*` secrets of `object-storage-drivers` |
| `kek/<cloud>` | the KEK and signing keys, and the CI identity the `key-encryption-keys` environment federates to, with rights on those keys alone | the `key-encryption-keys` environment's `INFRAWEAVE_TEST_*` secrets and `KEK_AWS_ROLE`, `KEK_AWS_REGION`, `KEK_AZURE_CLIENT_ID`, `KEK_AZURE_TENANT_ID`, `KEK_AZURE_SUBSCRIPTION_ID`, `KEK_GCP_WORKLOAD_IDENTITY_PROVIDER` and `KEK_GCP_SERVICE_ACCOUNT` |
| `reaper-identity/azure` | the reaper's identity, trusted only by a job of the repository on `main`: Reader on the subscription, deletes only in the run resource groups and the A, CNAME and TXT record sets of the zone | the `LAB_REAPER_AZURE_*` repository secrets |
| `reaper-identity/gcp` | the reaper's identity, trusted only by `cloud-resource-reaper.yml` on `main`: project reads, deletes of the resource types a run creates except `kek/gcp`'s key ring and the `objectstore/gcp` bucket, and record set deletes in the zone, and service account deletes in the integration project | the `LAB_REAPER_GCP_*` repository secrets |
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

- **State.** `state/aws` creates the S3 state bucket, named by
  `state.bucket` in `test/terraform/cloud/bootstrap.yaml`,
  `infraweave-lab-tfstate`, unless its `bucket` input names another,
  in `eu-north-1`, in the AWS management account: versioned,
  encrypted, with public access blocked, and a policy that denies every
  principal but the `infraweave-lab-operator` user and the
  `admin_principal_arns` its `terraform.tfvars` names, and every request
  without TLS. The run-state role from `workers-identity/aws` is admitted
  to `runs/*` alone; there a lifecycle rule expires noncurrent versions
  after 14 days and aborts incomplete uploads after a day, and the cloud
  runs keep each run's state and journal. Each root's `s3` backend
  takes that bucket at `init` (below) and names the key
  `<root>/<cloud>/terraform.tfstate`, S3-native locking (`use_lockfile`),
  encryption and the profile `infraweave-lab`, so the backend signs in
  as the operator whatever credentials the root's provider uses. The
  Azure and Google roots keep their state in the same bucket.
- **The bucket's name.** A backend block takes no variables, so no root's
  names the bucket: `init` gets it as `-backend-config=bucket=<bucket>`.
  `bootstrap` passes its `state-bucket` setting (`--state-bucket`, then
  `INFRAWEAVE_LAB_BOOTSTRAP_STATE_BUCKET`, then `bootstrap.state-bucket` in
  the `--config` file), by default the mapping's `state.bucket`;
  preflight and `--check` read the same bucket. A maintainer who runs a
  root by hand passes the flag too:

  ```sh
  terraform init -backend-config=bucket=infraweave-lab-tfstate
  ```

  Without it `init` asks for the bucket. S3 bucket names are global, so a
  second, independent set of provisioned test infrastructure names its own
  bucket, and sets that one name in
  three places, because `state/aws` is applied by hand before bootstrap can
  run and `workers-identity/aws` scopes the run-state role to the bucket's
  `runs/` prefix:

  1. `bucket = "<name>"` in `state/aws`'s `terraform.tfvars`, so
     `state/aws` creates it;
  2. bootstrap's `state-bucket` setting: `--state-bucket <name>`,
     `INFRAWEAVE_LAB_BOOTSTRAP_STATE_BUCKET=<name>`, or
     `bootstrap.state-bucket` in the `--config` file;
  3. `state_bucket = "<name>"` in `workers-identity/aws`'s
     `terraform.tfvars`; left unset it is `bootstrap.yaml`'s `state.bucket`,
     and the run-state role reaches the other bucket.

  Every hand-run `init`, `state/aws`'s included, passes
  `-backend-config=bucket=<name>`. The existing provisioned test infrastructure keeps the
  default and moves no state.
- **Order.** `state/aws` first; then `landing-zone`; then `dns/azure` and
  `dns/gcp`, then `dns/aws` with their name servers; then
  `workers-identity`, `objectstore` and `kek` in the account the
  landing zone creates, with `budget-alerts` after the landing zones and
  `objectstore/aws` after `workers-identity/aws`, which owns the account's
  GitHub OIDC provider and outputs its ARN as `github_oidc_provider_arn`,
  `objectstore/aws`'s input of that name; then `infraweave-lab bootstrap
  state/aws`, with `workers-identity/aws`'s `run_state_role_arn` in
  `state/aws`'s `terraform.tfvars`, so the bucket admits the run-state
  role to `runs/`.
  `test/terraform/cloud/bootstrap.yaml` lists each
  root's prerequisites, and preflight checks their state is in the
  bucket.
- **Credentials.** The maintainer's own: the management account's
  credentials for `state/aws` and `landing-zone/aws`, then the
  `infraweave-lab` profile of the `infraweave-lab-operator` user for the
  other AWS roots; `az login`; `gcloud auth application-default login`.
  The backend always uses the `infraweave-lab` profile.
- **Inputs.** Each root's `terraform.tfvars`, which stays out of the
  repository. Bootstrap passes no output of one root into another's
  inputs: the maintainer copies each one, such as `workers-identity/aws`'s
  `github_oidc_provider_arn` into `objectstore/aws`'s variables file
  (`terraform output -raw github_oidc_provider_arn` in
  `workers-identity/aws`), and its `run_state_role_arn` into
  `state/aws`'s.
- **GitHub.** The maintainer's `gh` login, with the right to write the
  repository's secrets and its environment secrets, and the environments
  `managed-cloud-platform`, `object-storage-drivers` and
  `key-encryption-keys`.

## Entry point

```sh
infraweave-lab bootstrap <root>/<cloud>     # such as landing-zone/aws or objectstore/gcp
infraweave-lab bootstrap --check [<root>/<cloud>]
```

`bootstrap` refuses to run when `CI` or `GITHUB_ACTIONS` is set. Its
preflight names the check that fails: the root's `terraform.tfvars` sets
every variable without a default, the `infraweave-lab` profile signs in
as `user/infraweave-lab-operator` (STS `GetCallerIdentity`), the state
bucket answers `HeadBucket`, each prerequisite's state key answers
`HeadObject`, and the root's GitHub environment exists, or, for a
root whose secrets are the repository's, the `gh` login signs in. Terraform
initializes without changing the lock file and writes a saved plan;
`bootstrap` prints its redacted summary and applies it only after the
maintainer types the root's name at `Type <root>/<cloud> to apply this
plan:`. Anything else, or the end of the input, applies nothing, and no
flag skips the prompt. An empty plan skips the prompt. Then each output
`bootstrap.yaml` maps is read from `terraform output -json`, sealed to
the environment's or the repository's public key and written through the
GitHub API with the token of `gh auth token`; no value is printed, logged
or passed as an argument.

`bootstrap.yaml` maps every value to an environment or repository
secret, never a variable, because the public repository's logs print variables and the
values name the dedicated cloud accounts. `landing-zone` and `dns` write no
secret; their outputs are the next roots' `terraform.tfvars`, read with
`terraform output` by hand. `WORKERS_<CLOUD>_INPUTS` is assembled by
hand from `workers-identity`'s bounds, in the format
[provisioned-test-infrastructure.md](provisioned-test-infrastructure.md#inputs)
gives: `--check` checks it, and `bootstrap` never writes it.

`--check` applies nothing. It lists the repository secrets the
repository lacks, both `repository.manual`'s and those the repository
roots write, then, per environment, the mapped and manual secrets the
environment lacks and the secrets it holds under a repository secret's
name, and exits 1 when any is missing or shadowed. `--check
<root>/<cloud>` of an environment root checks that root's environment,
its shadows included, and skips the repository's own list; of a
repository root, such as `reaper-identity/aws`, it checks the repository
for that root's secrets alone.

### The mapping

`test/terraform/cloud/bootstrap.yaml` decodes strictly: a key that names
nothing is refused.

- `state` names the state bucket's default name and region, the AWS
  profile every backend signs in with, and the operator user that profile
  must be.
- `repository.manual` names the repository-level secrets a maintainer
  writes by hand that no root owns. `--check` lists them through the
  repository secrets API, names only, and `bootstrap` never writes them.
  A repository secret reaches every job of every workflow, whatever
  environment the job waits on, and is the only kind a job of no
  environment reads.
- `roots` lists the roots in the order they apply. Each names its state
  `key`, the roots it `requires`, where its secrets go, either its
  `environment` or `repository: true` for the repository itself, never
  both, the `secrets` `bootstrap` writes there (secret name to output,
  then a key path into the output's object) and the `manual` secrets
  there a maintainer writes by hand.
- A repository secret's name is listed once, in `repository.manual` or by
  one repository root. No environment root may list one: an environment
  secret of the same name wins in that environment's jobs, so an
  environment copy silently replaces the repository's value, and
  `--check` reports one.

### The shared test account secrets

The hosted VCS providers' test accounts are eleven manual secrets of the
`managed-cloud-platform` environment, which `workers-identity/aws`
declares and the cloud runs of `cloud-hosting-environments.yml` read:

- `LAB_GITHUB_ORGANIZATION`, the test organization's login, and
  `LAB_GITHUB_ADMIN_TOKEN`, a fine-grained personal access token whose
  resource owner is that organization, for all its repositories, with the
  repository permissions Administration: read and write, Contents: read
  and write and Metadata: read, as the runbook's
  [test GitHub Apps](#runbook) step defines it.
- `LAB_GITLAB_GROUP`, the full path of the test group on gitlab.com, and
  `LAB_GITLAB_TOKEN`, the personal access token, scope `api`, of a user
  who owns that group (gitlab.com grants group access tokens on paid
  tiers alone). One group and token serve the three cloud hosting
  environments; gitlab.com caps the token's life at a year, so the
  maintainer renews it before it expires.
- `LAB_BITBUCKET_CLOUD_WORKSPACE`, `LAB_BITBUCKET_CLOUD_PROJECT_KEY`,
  `LAB_BITBUCKET_CLOUD_EMAIL`, `LAB_BITBUCKET_CLOUD_API_TOKEN`,
  `LAB_AZURE_DEVOPS_ORGANIZATION_URL`, `LAB_AZURE_DEVOPS_PROJECT` and
  `LAB_AZURE_DEVOPS_PAT`, the Bitbucket Cloud and Azure DevOps accounts
  every cloud run of
  [`vcs-provider-integration`](vcs-provider-integration.md#on-a-cloud-hosting-environment)
  reaches. Each holds the value of the `hosted-vcs-providers`
  environment's `VCS_*` setting of the same suffix.

`--check` reports each missing until a maintainer writes it, and a cloud
run's preflight names each one it lacks. The reaper reads none of them:
it has [its own credentials](#the-reapers-credentials).

### The chat services' settings

No bootstrap root makes the chat apps, and `--check` does not read their
settings. The `hosted-chat-services` environment admits only `main` and
holds the secrets `CHAT_SLACK_BOT_TOKEN`, `CHAT_SLACK_CHANNEL_ID`,
`CHAT_SLACK_MEMBER_ID`, `CHAT_TEAMS_TENANT_ID`, `CHAT_TEAMS_APP_ID`,
`CHAT_TEAMS_CLIENT_SECRET`, `CHAT_TEAMS_CATALOG_APP_ID`, `CHAT_TEAMS_TEAM_ID`
and `CHAT_TEAMS_BOT_RESOURCE_ID`;
[`chat-service-integration`](chat-service-integration.md#provisioned-test-infrastructure-and-prerequisites)
says how a maintainer makes them.

### The reaper's credentials

The scheduled reaper, `cloud-resource-reaper.yml`, waits on no
environment and reads only repository secrets named `LAB_REAPER_*`, each
a dedicated identity of its own, never a copy of a cloud run's
credential: the `LAB_REAPER_AWS_*`, `LAB_REAPER_AZURE_*` and
`LAB_REAPER_GCP_*` secrets the `reaper-identity/<cloud>` roots write, and
ten manual ones, listed under `repository.manual`, for the hosted VCS
providers. The workflow passes each provider's under the variable names
the sweeps read, such as `LAB_GITHUB_ORGANIZATION` and
`LAB_GITHUB_ADMIN_TOKEN`. A provider whose secrets are unset is skipped
and fails nothing.

A repository secret is readable by every workflow job of the repository,
`pull_request` runs from its own branches included; GitHub passes no
secret to a run triggered from a fork. The maintainer accepts that for
these test accounts: each credential below can list, read and delete and create
nothing.

Each credential is named `infraweave-lab-resource-reaper` and expires after one year,
or at the provider's shorter maximum, and each secret is written at the
repository level:

```sh
gh secret set <NAME> --repo weaveplatform/infraweave
```

#### GitHub

The sweeps list the test organization's repositories
(`GET /orgs/{org}/repos`), read one back (`GET /repos/{owner}/{repo}`) and
delete one (`DELETE /repos/{owner}/{repo}`). The same token serves a
resumed teardown of a run's `github-run-sources` root, whose
`terraform destroy` also reads `GET /orgs/{org}` and
`GET /repos/{owner}/{repo}/vulnerability-alerts`.

- **What:** a fine-grained personal access token of an owner of the test
  organization: deleting a repository needs admin access to it.
- **Select:** Settings → Developer settings → Personal access tokens →
  Fine-grained tokens → Generate new token. Name `infraweave-lab-resource-reaper`;
  resource owner the test organization; expiration 2027-12-23; Repository
  access: All repositories; Repository permissions: Administration: Read
  and write and Metadata: Read, and nothing else. A token limited to
  selected repositories never sees a run repository created after it.
- **Approval:** an organization that requires approval of fine-grained
  tokens holds the token pending until an owner approves it, unless an
  owner created it.
- **Secrets:** `LAB_REAPER_GITHUB_ORGANIZATION`, the test organization's login, and
  `LAB_REAPER_GITHUB_TOKEN`. The token in place has exactly these
  permissions and expires on 2027-12-23.
- **Sources:**
  [repositories REST API](https://docs.github.com/en/rest/repos/repos),
  [personal access token policy](https://docs.github.com/en/organizations/managing-programmatic-access-to-your-organization/setting-a-personal-access-token-policy-for-your-organization).

A token that cannot see the organization's private repositories gets an
empty listing, which looks like a clean organization, so the reaper
workflow's by-hand run is what proves the token's reach.

#### GitLab.com

The sweep lists the test group's subgroups
(`GET /groups/:id/subgroups`), reads one by path and by id
(`GET /groups/:id`), marks it for deletion (`DELETE /groups/:id`) and
deletes it for good (`DELETE /groups/:id?permanently_remove=true&full_path=…`).
Owner of the subgroup is the least role that deletes it, and the test
group's Owner role is inherited by its subgroups.

- **What:** when the test group is a top-level group, a service account
  named `infraweave-lab-resource-reaper` that the group's Owner creates (the group →
  Settings → Service accounts) and invites to the test group alone with
  the Owner role; otherwise a dedicated user that is Owner of the test
  group alone. gitlab.com grants group access tokens on Premium and
  Ultimate alone.
- **Token:** a personal access token of the service account named
  `infraweave-lab-resource-reaper` with the `api` scope alone, since
  `read_api` deletes nothing and a service account's token page offers no
  fine-grained permissions. Expiry 365 days, gitlab.com's maximum.
- **Secrets:** `LAB_REAPER_GITLAB_GROUP`, the test group's full path, and
  `LAB_REAPER_GITLAB_TOKEN`.
- **Sources:** [groups API](https://docs.gitlab.com/api/groups/),
  [service accounts](https://docs.gitlab.com/user/profile/service_accounts/),
  [fine-grained tokens' REST permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_rest/),
  [token scopes](https://docs.gitlab.com/security/tokens/access_token_scopes/).

#### Bitbucket Cloud

The sweep lists the workspace's repositories
(`GET /2.0/repositories/{workspace}`), reads one back
(`GET /2.0/repositories/{workspace}/{repo_slug}`) and deletes one
(`DELETE /2.0/repositories/{workspace}/{repo_slug}`), with HTTP basic
authentication of the account's email and API token.

- **What:** an Atlassian account that is an administrator of the test
  workspace: deleting a repository needs admin access to it, which a
  workspace administrator holds on every repository. A workspace access
  token would need no person, but Bitbucket Cloud offers it on Premium
  alone, and a repository access token reaches one repository.
- **Select:** id.atlassian.com → Security → API tokens → Create API
  token with scopes. Name `infraweave-lab-resource-reaper`; expiry 365 days, the
  maximum; app Bitbucket; scopes `read:repository:bitbucket` and
  `delete:repository:bitbucket`, and nothing else.
- **Secrets:** `LAB_REAPER_BITBUCKET_CLOUD_WORKSPACE`,
  `LAB_REAPER_BITBUCKET_CLOUD_EMAIL`, the account's email, and
  `LAB_REAPER_BITBUCKET_CLOUD_API_TOKEN`.
- **Sources:**
  [repositories REST API](https://developer.atlassian.com/cloud/bitbucket/rest/api-group-repositories/),
  [API tokens](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/).

#### Azure DevOps

The sweep lists the project's repositories and its recycle bin
(`GET {organization}/{project}/_apis/git/repositories` and
`…/_apis/git/recycleBin/repositories`), reads one back by name, deletes
one (`DELETE …/_apis/git/repositories/{id}`) and purges it from the
recycle bin (`DELETE …/_apis/git/recycleBin/repositories/{id}`), with
HTTP basic authentication of a personal access token.

- **What:** a user of the test organization allowed Read and Delete
  repository on the test project's Git repositories (Project settings →
  Repositories → Security). A service principal or managed identity
  could federate with GitHub instead, but takes a Basic licence and a
  bearer token, and the sweep sends a personal access token.
- **Select:** User settings → Personal access tokens → New Token. Name
  `infraweave-lab-resource-reaper`; Organization: the test organization alone, since
  Azure DevOps retires tokens for all accessible organizations;
  Expiration: Custom, one year; Scopes: Custom defined, Code: Read,
  write, & manage, and nothing else. That scope, `vso.code_manage`,
  covers the delete and the purge; Code: Full is not needed.
- **Secrets:** `LAB_REAPER_AZURE_DEVOPS_ORGANIZATION_URL`
  (`https://dev.azure.com/<organization>`),
  `LAB_REAPER_AZURE_DEVOPS_PROJECT` and `LAB_REAPER_AZURE_DEVOPS_PAT`.
- **Sources:**
  [repositories REST API](https://learn.microsoft.com/en-us/rest/api/azure/devops/git/repositories/delete?view=azure-devops-rest-7.1),
  [personal access tokens](https://learn.microsoft.com/en-us/azure/devops/organizations/accounts/use-personal-access-tokens-to-authenticate).

### Runbook

A first-time walk-through of every step below, command by command, is in
the [setup guide](bootstrap-setup.md).

These steps stay manual:

- the organization's registrar delegates `infraweave-lab.weaveplatform.run`
  to `dns/aws`'s name servers, once;
- the `infraweave-lab-operator` IAM user in the management account, with
  only `sts:AssumeRole` and `sts:TagSession` on the dedicated AWS account's
  `OrganizationAccountAccessRole`, and its one access key in the
  maintainer's local profile;
- the four test GitHub Apps, one for each platform hosting environment: the
  `local-machine` one, which the `hosted-vcs-providers` environment holds
  as `VCS_GITHUB_*`, and one each for `aws`, `azure` and `gcp`, which
  step 6 creates;
- the GitHub environments and their required reviewers.

**1. The operator.** In the management account, as its administrator,
create the user and its key before the state bucket, whose policy names
it, and enter the key `create-access-key` prints into the profile:

```sh
aws iam create-user --user-name infraweave-lab-operator
aws iam create-access-key --user-name infraweave-lab-operator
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
as `arn:aws:iam::<management account>:role/aws-reserved/sso.amazonaws.com/*/AWSReservedSSO_AdministratorAccess_*`.
`init -migrate-state` offers to copy the local state into the bucket;
answer yes. The last plan then shows no changes:

```sh
cd test/terraform/cloud/state/aws
printf 'admin_principal_arns = ["<administrator ARN>"]\n' > terraform.tfvars
printf 'terraform {\n  backend "local" {}\n}\n' > backend_override.tf
AWS_PROFILE=<management administrator> terraform init
AWS_PROFILE=<management administrator> terraform plan -out=state.tfplan
AWS_PROFILE=<management administrator> terraform apply state.tfplan
rm backend_override.tf state.tfplan
AWS_PROFILE=<management administrator> terraform init -migrate-state -backend-config=bucket=infraweave-lab-tfstate
AWS_PROFILE=<management administrator> terraform plan
rm terraform.tfstate terraform.tfstate.backup
```

**3. Moving a root's local state into the bucket.** A root applied on a
local backend moves its state on the machine that holds its
`terraform.tfstate`, in the order above. The root's
backend block makes `init` offer to copy the local state; answer yes, and
the backend signs in as the `infraweave-lab` profile. Then the plan must
exit 0, with no changes, before the local copy goes:

```sh
cd test/terraform/cloud/<root>/<cloud>
terraform init -migrate-state -backend-config=bucket=infraweave-lab-tfstate
terraform plan -detailed-exitcode
rm terraform.tfstate terraform.tfstate.backup
```

with the provider's credentials of each root:

| Root | Run as |
|---|---|
| `landing-zone/aws` | `AWS_PROFILE=<management administrator>` |
| `dns/aws`, `budget-alerts/aws`, `workers-identity/aws`, `reaper-identity/aws`, `objectstore/aws`, `kek/aws` | `AWS_PROFILE=infraweave-lab`, with `landing_zone_role_arn` in the root's `terraform.tfvars`; without it the root plans in the management account as the operator, and fails with `AccessDenied` |
| `landing-zone/azure`, `dns/azure`, `budget-alerts/azure`, `workers-identity/azure`, `reaper-identity/azure`, `objectstore/azure`, `kek/azure` | `az login` |
| `landing-zone/gcp`, `dns/gcp`, `budget-alerts/gcp`, `workers-identity/gcp`, `reaper-identity/gcp`, `objectstore/gcp`, `kek/gcp` | `gcloud auth application-default login` |

**4. The environments.** `managed-cloud-platform`,
`object-storage-drivers` and `key-encryption-keys` each admit `main` and
`cloud-run/*` and name the maintainer as required reviewer, so each job
that names one waits for the maintainer's approval. In
`cloud-hosting-environments.yml` no such job waits on another, so the
`object-storage-drivers` and `key-encryption-keys` jobs and the three
`<cloud> · managed-cloud-platform` jobs are listed in one dialog, approved
together or each alone. A maintainer creates each one that is missing, then
adds the reviewer under the environment's settings:

```sh
gh api -X PUT repos/weaveplatform/infraweave/environments/<environment> \
  -F 'deployment_branch_policy[protected_branches]=false' \
  -F 'deployment_branch_policy[custom_branch_policies]=true'
for b in main 'cloud-run/*'; do
  gh api -X POST repos/weaveplatform/infraweave/environments/<environment>/deployment-branch-policies \
    -f name="$b" -f type=branch
done
```

The reaper waits on no environment and no reviewer, because it runs
unattended: each cloud's trust admits its job from `main` alone, which is
why its identities can only read and delete.

**5. Applying and writing the secrets.** For each root, in order, with
its credentials above:

```sh
infraweave-lab bootstrap landing-zone/aws --directory ~/infraweave-lab-bootstrap/landing-zone-aws
infraweave-lab bootstrap budget-alerts/aws --directory ~/infraweave-lab-bootstrap/budget-alerts-aws
infraweave-lab bootstrap budget-alerts/azure --directory ~/infraweave-lab-bootstrap/budget-alerts-azure
infraweave-lab bootstrap budget-alerts/gcp --directory ~/infraweave-lab-bootstrap/budget-alerts-gcp
infraweave-lab bootstrap objectstore/aws  --directory ~/infraweave-lab-bootstrap/objectstore-aws
AWS_PROFILE=<management administrator> infraweave-lab bootstrap state/aws --directory ~/infraweave-lab-bootstrap/state-aws
AWS_PROFILE=infraweave-lab infraweave-lab bootstrap reaper-identity/aws --directory ~/infraweave-lab-bootstrap/reaper-identity-aws
infraweave-lab bootstrap --check
```

A root already applied plans no change, skips the prompt and writes the
same secrets again.

The run-state role admits only the CI role and the reaper, so no
maintainer's credentials reach it, and its reach is proved from a CI job
that assumes it, the reaper's workflow: the job writes and removes
`runs/probe/x`, and listing `landing-zone/` and reading
`state/aws/terraform.tfstate` are refused with `AccessDenied`. Until that
workflow exists, the evidence is `aws iam simulate-principal-policy
--policy-source-arn <run_state_role_arn>`, which evaluates the role's own
policy and not the bucket's.

`--check` lists what is still missing, such as
`WORKERS_<CLOUD>_INPUTS`, which is set by hand with `gh secret set
WORKERS_AWS_INPUTS --env managed-cloud-platform < inputs.json`.

`budget-alerts/aws` needs the e-mail addresses in its `terraform.tfvars` (`notification_emails`), which stays out of the repository, and the dedicated account's `landing_zone_role_arn`. It writes no secret. `--check` also prints, per root, `<root>: applied` or `<root>: not applied (no state at <key>)`, so an unapplied root is visible; it reads the state bucket as the `infraweave-lab` profile.

`budget-alerts/azure` needs the same kind of `terraform.tfvars`: `subscription_id`, the dedicated subscription's `landing-zone/azure` `subscription_id` output, and `notification_emails`; `monthly_limit` is set there too when the subscription bills in another currency. Before the apply, `az account show --subscription <subscription_id> --query name` must name the dedicated infraweave subscription: the root applies into whatever subscription it is given. It writes no secret. Azure has no daily budget grain, so this monthly budget and the reaper are the Azure backstop.
`budget-alerts/gcp` needs `billing_account` (the billing account's ID), `project_id`, `project_number` and `federation_project_number` from `landing-zone/gcp`'s outputs, so its one budget covers the test project and the credential federation project, and the notification addresses (`notification_emails`, at most five) in its `terraform.tfvars`. The budget is created in the billing account, so the maintainer applies it with `roles/billing.costsManager` on that account. It writes no secret.

Each `kek` root creates the CI identity of `key-encryption-keys`, so the
maintainer re-runs the three after they change, each with its
credentials above, and checks them:

```sh
infraweave-lab bootstrap kek/aws --directory ~/infraweave-lab-bootstrap/kek-aws
infraweave-lab bootstrap kek/azure --directory ~/infraweave-lab-bootstrap/kek-azure
infraweave-lab bootstrap kek/gcp --directory ~/infraweave-lab-bootstrap/kek-gcp
for r in kek/aws kek/azure kek/gcp; do infraweave-lab bootstrap --check $r; done
```

`kek/aws` reads the account's GitHub OIDC provider, so it follows
`workers-identity/aws`. The plans add the identities and their grants
and change no key; the new secrets are `KEK_AWS_ROLE`,
`KEK_AWS_REGION`, `KEK_AZURE_CLIENT_ID`, `KEK_AZURE_TENANT_ID`,
`KEK_AZURE_SUBSCRIPTION_ID`, `KEK_GCP_WORKLOAD_IDENTITY_PROVIDER` and
`KEK_GCP_SERVICE_ACCOUNT`, beside the `INFRAWEAVE_TEST_*` ones.

`kek/aws` also holds the symmetric key the `awskms` key-encryption-key
provider's live test wraps with (about 1 USD a month), and widens its
role to it: re-running the root adds the key and its grant, changes no
other key, and writes the secret `INFRAWEAVE_TEST_AWSKMS_KEY`.

Each hosting environment's server, and each worker pool cloud's
launchers, run as a stable identity the other two clouds trust, each
built by a product identity module or as the product's launcher identity
example builds one, so the `workers-identity` roots apply in a fixed
order, each pass with the previous passes' outputs in its
`terraform.tfvars`, as the cloud roots' README lists for
[server identities](../../test/terraform/cloud/README.md#server-identities)
and [launcher identities](../../test/terraform/cloud/README.md#launcher-identities).
`landing-zone/gcp` comes first, with `integration_project_id` in its
`terraform.tfvars`: it creates the integration project, which holds
nothing but the service accounts the servers create, and outputs its ID
for `workers-identity/gcp`.

1. `workers-identity/aws`, which creates the server role
   `iw-workers-server` from `aws/server-identity` and the launcher role
   `iw-workers-launcher`, and turns on the account's outbound identity
   federation; `web_identity_issuer` and `server_role` are the next
   passes' inputs. With `federation_project_number`, `landing-zone/gcp`'s
   output of that name, the launcher role may ask for tokens for the
   federation project's `worker-aws` providers.
2. `workers-identity/azure`, signed in as a tenant administrator, because
   it assigns the operator application's service principal Microsoft
   Graph's `Application.ReadWrite.OwnedBy`, which needs admin consent. It
   creates the server identity from `azure/server-identity`, which holds
   no Graph permission, and the Entra operator application from
   `azure/operator-application`, single tenant and issuing v2.0 access
   tokens, whose object ID and client ID `operator_application` outputs
   for the next passes, with a federated credential for the azure server
   identity. With `aws_web_identity_issuer` and `aws_roles = { server = ... }`
   set, it adds the federated credential for the aws server role. No
   credential on the operator application or the server identity admits a
   GitHub job. It also creates the launchers' identity
   `infraweave-lab-launcher`, whose `launcher_identity` is step 4's and
   step 6's input.
3. `workers-identity/gcp`, with `integration_project_id`, both issuers,
   both server principals and `azure_operator_application_client_id`, the
   operator application's client ID, grants the platform service account
   and the installation service account `infraweave-lab-installation`
   Service Account Admin and Token Creator in the integration project
   through `gcp/integration-project`, and adds the
   `infraweave-lab-servers` pool and its `aws-server` and `azure-server`
   providers, whose servers impersonate the installation service account.
   `landing-zone/gcp`'s main project grants neither role. It always
   creates the launchers' service account `infraweave-lab-launcher`, whose
   `launcher_service_account` is step 4's input.
4. `workers-identity/aws` again, with `azure_tenant_id`,
   `azure_application_client_id`, the operator application's client ID,
   `azure_managed_identities = { server = ..., launcher =
   <launcher_identity.principal_id> }`, the same names' client IDs in
   `azure_managed_identity_client_ids`, `gcp_service_accounts = { server =
   ..., launcher = <launcher_service_account.unique_id> }` and
   `gcp_server_provider`, adds the `infraweave-azure-server` and
   `infraweave-gcp-server` roles and the `infraweave-azure-launcher` and
   `infraweave-gcp-launcher` roles from `aws/cross-cloud-role`, and the
   server role's token audience for Google.
5. `reaper-identity/aws`, with `server_role_arn`, lets the reaper delete a
   dead run's inline policy on the server role.
6. `reaper-identity/azure`, with `launcher_identity_id`, lets the reaper
   delete a dead run's federated credential on the launchers' identity.

Each module keeps the identities the roots already made under `moved`
blocks, so a pass over a root applied before the modules plans no `must be
replaced` line for a role, identity, application, service account, pool or
provider.

Before step 3, read back that the operator application step 2 created
issues v2.0 tokens, since the `azure-server` provider trusts the tenant's
v2.0 issuer:

```sh
az ad app show --id <operator_application.object_id> --query api.requestedAccessTokenVersion
```

prints `2`. After each pass, `terraform output -json server_inputs` is
that cloud's `serverIdentity` and `serverTrust`, which the maintainer adds
unchanged to its `WORKERS_<CLOUD>_INPUTS` file. A run whose hosting
environment lacks one fails preflight's `server-cloud-trust`, naming the
missing input. Likewise `terraform output -json launcher_inputs` is
that cloud's `launcherIdentity`, which goes unchanged into the same file;
the aws one also holds `hostRoleArns`, the two roles step 4 adds, so it is
read after step 4. A run with a worker pool cloud whose `launcherIdentity`,
or the `serverTrust` keys its launcher reads, is incomplete fails
preflight's `launcher-cloud-identity`, naming the missing input. `workers-identity/azure`'s
`terraform output -json grant_inputs` is the azure file's `grantPrincipal`,
the client ID of the grant principal a `cloud-credential-federation` run's
grant steps sign in as; without it the run fails while it applies the
credential federation roots, naming `grantPrincipal.clientId`. Applying
that root creates a custom directory role, which needs a Microsoft Entra
ID P1 licence in the tenant and a Privileged Role Administrator. Each
file is set again with `gh secret set WORKERS_<CLOUD>_INPUTS --env
managed-cloud-platform < inputs.json`: the secrets are `manual:`, so the
bootstrap never writes them.

`reaper-identity/azure` follows `dns/azure` and `workers-identity/azure`
and writes repository secrets, so it needs no environment. Its
`terraform.tfvars` takes `subscription_id`; `run_resource_group_names`,
`workers-identity/azure`'s `resource_group_name` and `platform_resource_group_name`;
`lab_dns_zone_id`, the resource ID of `dns/azure`'s zone
(`az network dns zone show -g <resource group> -n <zone> --query id -o tsv`
with `dns/azure`'s `dns_zone`); `workers_resource_group_name` and
`workers_location`, `workers-identity/azure`'s `resource_group_name` and
`location`; and, once `workers-identity/azure` has made the launchers'
identity, `launcher_identity_id`, that root's `launcher_identity.id`. The
maintainer applies it signed in to the subscription as an Owner, since it
creates role definitions and assignments:

```sh
infraweave-lab bootstrap reaper-identity/azure --directory ~/infraweave-lab-bootstrap/reaper-identity-azure
infraweave-lab bootstrap --check reaper-identity/azure
az role assignment list --assignee <LAB_REAPER_AZURE_CLIENT_ID> --all --query '[].{role:roleDefinitionName,scope:scope}' -o tsv
```

The last command lists `Reader` at the subscription, the delete role at
each run resource group, the record role at the zone and, given
`launcher_identity_id`, the launcher credential role at that identity, and
nothing else.

`reaper-identity/gcp` follows `dns/gcp`, `workers-identity/gcp`,
`objectstore/gcp` and `kek/gcp`. Its `terraform.tfvars` takes
`project_id` and `project_number`, `federation_project_id` and
`federation_project_number`, and `integration_project_id`,
`landing-zone/gcp`'s outputs;
`lab_dns_managed_zone`, `dns/gcp`'s `dns_managed_zone`; and
`protected_bucket_names`, a list holding `objectstore/gcp`'s `bucket`.
The maintainer applies it as a project owner:

```sh
infraweave-lab bootstrap reaper-identity/gcp --directory ~/infraweave-lab-bootstrap/reaper-identity-gcp
infraweave-lab bootstrap --check reaper-identity/gcp
gcloud policy-intelligence troubleshoot-policy iam \
  //cloudkms.googleapis.com/projects/<project>/locations/global/keyRings/infraweave-ci/cryptoKeys/signing \
  --principal-email=<LAB_REAPER_GCP_SERVICE_ACCOUNT> \
  --permission=cloudkms.cryptoKeyVersions.destroy
```

The last command, Policy Troubleshooter, needs no grant on the reaper's
account and changes no IAM. It reports the access state as not granted
(`ACCESS_STATE_NOT_GRANTED`, shown as `NOT_GRANTED`); an unknown state
proves nothing. Unlike the cloud
environments' roots, this root admits no `cloud-run/*` branch: its
provider's condition names `cloud-resource-reaper.yml` on
`refs/heads/main` alone. Because the condition names the workflow file,
renaming the file takes a re-apply of this root.

**6. The test GitHub Apps.** Every cloud run clones its source repository
through the test GitHub App of its hosting environment, and an App has one
webhook URL, so each of `aws`, `azure` and `gcp` has its own App beside
the `local-machine` one, which stays as it is; nothing is copied from it.
For each of the three:

1. In the test organization's settings (Developer settings → GitHub Apps →
   New GitHub App), register an App owned by the organization, named for
   its hosting environment, such as `infraweave-lab-aws` (no code reads
   the name), with exactly the permissions, the event subscriptions and
   the parked webhook URL of the `local-machine` App, read from that App's
   settings page, and generate a private key.
2. On a trusted machine, with the new App's ID in
   `INFRAWEAVE_TEST_VCS_USER` and its private key in
   `INFRAWEAVE_TEST_VCS_TOKEN`, derive the webhook secret and keep the
   readiness value it prints:

   ```sh
   infraweave-lab app secret --secret-file <a file that does not exist>
   ```

3. Set the App's webhook secret to the file's content, then delete the
   file.
4. Install the App on the test organization with access to all
   repositories: each run creates its own.
5. In the environment `managed-cloud-platform`, write the App's four
   secrets below, then, with the four values exported as
   `LAB_GITHUB_APP_ID`, `LAB_GITHUB_APP_PRIVATE_KEY`,
   `LAB_GITHUB_HOOK_READY` and `LAB_GITHUB_HOOK_PARKED_URL`, check that
   `infraweave-lab app check` exits 0 and that
   `infraweave-lab app restore --parked` reads the hook back as parked.

Once, for all three, write the two shared secrets. All are secrets of
`managed-cloud-platform`, never variables; `<CLOUD>` is `AWS`, `AZURE` or
`GCP`, twelve per-cloud secrets and fourteen in all:

| Secret | Where | Holds | The run reads it as |
|---|---|---|---|
| `LAB_GITHUB_APP_ID_<CLOUD>` | `managed-cloud-platform` | the App's ID | `LAB_GITHUB_APP_ID` |
| `LAB_GITHUB_APP_PRIVATE_KEY_<CLOUD>` | `managed-cloud-platform` | the App's private key | `LAB_GITHUB_APP_PRIVATE_KEY` |
| `LAB_GITHUB_HOOK_READY_<CLOUD>` | `managed-cloud-platform` | the readiness value `app secret` printed | `LAB_GITHUB_HOOK_READY` |
| `LAB_GITHUB_HOOK_PARKED_URL_<CLOUD>` | `managed-cloud-platform` | the App's parked webhook URL | `LAB_GITHUB_HOOK_PARKED_URL` |
| `LAB_GITHUB_ORGANIZATION` | `managed-cloud-platform` | the test organization's login, shared by the four Apps | `LAB_GITHUB_ORGANIZATION` |
| `LAB_GITHUB_ADMIN_TOKEN` | `managed-cloud-platform` | the token that creates and deletes run repositories, which is no App's credential | `LAB_GITHUB_ADMIN_TOKEN` |

`test/terraform/cloud/bootstrap.yaml` lists each cloud's four App secrets
as manual secrets of `workers-identity/<cloud>`, and the two shared ones
of `workers-identity/aws`, so `infraweave-lab bootstrap --check` reports
each one missing until it is written. The admin token is a fine-grained
personal access token whose resource owner is the test organization, for
all its repositories, with the repository permissions Administration:
read and write, which creates and deletes a run's repository, Contents:
read and write, which pushes the gherkin feature scenarios' branches, and Metadata: read.

A run's job sets the four App variables from its own hosting
environment's secrets, so the tool never chooses an App, and
`infraweave-lab preflight` fails naming the App when one is not set up,
not installed for every repository, or leased.

**Destroying a root.** There is no destroy command. A maintainer
destroys a root by hand, in the reverse of the order above:

```sh
cd test/terraform/cloud/<root>/<cloud>
terraform init -backend-config=bucket=infraweave-lab-tfstate
terraform plan -destroy -out=destroy.tfplan
terraform apply destroy.tfplan
```

`state/aws` refuses to destroy its bucket (`prevent_destroy`), which
holds every root's state and its versions.

## Renaming a root's state key

A root's backend key is `<root>/<cloud>/terraform.tfstate`, so renaming a
root's directory moves its state. A state file does not record its key, so
copying the object is a complete move; `terraform init -migrate-state` is
not used because `bootstrap` initializes in a fresh private directory each
time. The bucket is versioned, so a copy loses nothing. Between the copy
and the merge the old key is the one `main` reads, and after the merge the
new one, so no checkout reads a missing state. Do not apply any root under
its old name from `main` between steps 2 and 6: the copy would go stale.

The example moves the Google Cloud roots to `gcp`. Run it from a checkout
of the branch that renames them, before the merge, with the `infraweave-lab`
AWS profile signed in as the operator. `ROOTS` lists the roots in apply
order.

```sh
ROOTS=(landing-zone dns workers-identity objectstore kek budget-alerts)
BUCKET=infraweave-lab-tfstate
```

1. Move the untracked variables files, which `git mv` does not carry, and
   remove the emptied old directories:

   ```sh
   for r in "${ROOTS[@]}"; do
     mv test/terraform/cloud/$r/google/terraform.tfvars test/terraform/cloud/$r/gcp/terraform.tfvars
     rmdir test/terraform/cloud/$r/google
   done
   ```

2. Copy each state to its new key, leaving the old key in place:

   ```sh
   for r in "${ROOTS[@]}"; do
     aws s3 cp s3://$BUCKET/$r/google/terraform.tfstate s3://$BUCKET/$r/gcp/terraform.tfstate --profile infraweave-lab --region eu-north-1
   done
   ```

3. Bootstrap each root under its new name. The printed plan summary must
   say no changes; if it shows any change, stop, do not type the root's
   name, and report the summary. Typing the name applies nothing and
   writes the secrets under their new names:

   ```sh
   for r in "${ROOTS[@]}"; do infraweave-lab bootstrap $r/gcp; done
   ```

4. Write the manual secret from the file `WORKERS_GOOGLE_INPUTS` was
   written from:

   ```sh
   gh secret set WORKERS_GCP_INPUTS --env managed-cloud-platform < <inputs file>
   ```

5. Check that no secret is missing:

   ```sh
   for r in "${ROOTS[@]}"; do infraweave-lab bootstrap $r/gcp --check; done
   ```

6. Merge the pull request. From here `main` reads only the new keys and
   the new secrets.
7. Delete the old secrets:

   ```sh
   for s in WORKERS_GOOGLE_WORKLOAD_IDENTITY_PROVIDER WORKERS_GOOGLE_SERVICE_ACCOUNT WORKERS_GOOGLE_INPUTS; do
     gh secret delete $s --env managed-cloud-platform
   done
   for s in OBJECTSTORE_GCS_BUCKET OBJECTSTORE_GCS_WORKLOAD_IDENTITY_PROVIDER OBJECTSTORE_GCS_WRITER OBJECTSTORE_GCS_DELETER; do
     gh secret delete $s --env object-storage-drivers
   done
   ```

8. Delete the old state objects and any lock file beside them:

   ```sh
   for r in "${ROOTS[@]}"; do aws s3 rm s3://$BUCKET/$r/google/ --recursive --profile infraweave-lab --region eu-north-1; done
   ```

9. Check once more, and confirm no old key is left:

   ```sh
   for r in "${ROOTS[@]}"; do infraweave-lab bootstrap $r/gcp --check; done
   aws s3 ls s3://$BUCKET/ --recursive --profile infraweave-lab | grep '/google/'
   ```

   The last command prints nothing.

## Renaming an environment

A root's environment is both where `bootstrap` writes its secrets and,
for AWS and Azure, the token subject its trust admits. Secrets cannot be
read back from GitHub, so a renamed environment gets its generated
values only from `bootstrap` and its manual ones only from the
maintainer. Between the merge and the applies no cloud workflow signs
in, so the applies follow the merge the same day, in this order:

1. Create the new environment as step 4 of the runbook says, with the
   old one's required reviewers.
2. Merge the pull request that renames it.
3. Bootstrap each root whose `environment:` changed, then check it:
   `infraweave-lab bootstrap <root>/<cloud>` and
   `infraweave-lab bootstrap --check <root>/<cloud>`. The plan changes
   only the trust and the descriptions that name the environment: the
   AWS roles' trust policies, the Azure federated credentials (replaced,
   as their name holds the environment) and the Google Cloud workload
   identity provider and its bindings.
4. Re-enter the manual secrets: `gh secret list --env <old environment>`
   compared with the root's `manual:` in `bootstrap.yaml`.
5. Dispatch the environment's workflow from `main` and approve it.
6. Delete the old environment.

## Running from a cloud-run branch

A branch named `cloud-run/<anything>` may dispatch a cloud workflow:
the cloud environments' deployment branch rule admits `main` and
`cloud-run/*`, and each cloud's trust admits a job in the environment
from either. The environment's reviewer approves the run as on `main`.
`cloud-hosting-environments.yml` refuses any other branch in its first
step, naming the rule. A branch run posts no commit status, publishes no
`-cover` image and writes no coverage baseline or selection map: those
steps and jobs run on `main` alone.
Anyone with write access can create such a branch, so the approval is
the control. The reaper waits on no environment, and each cloud's trust
admits its job from `main` alone.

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
