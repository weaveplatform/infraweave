# VCS test labs

The repositories that decision 0016's scheduled `vcs-provider-integration` job
(`.github/workflows/vcs-provider-integration.yml`) runs against, as one Terraform root per
VCS provider. `infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration
--version-control-provider <provider>` applies its
provider's root, runs that provider's `TestE2E<Provider>SourceContract`, then its
`@vcs-provider-integration` sources, webhooks and feedback features in that order, and
destroys the root, pass or fail. Each feature runs on a Docker services
deployment of its own, which [the shared Terraform services
root](../local-docker-services/) provisions and destroys.
[vcs-provider-integration.md](../../../docs/testing/vcs-provider-integration.md) and
[infraweave-lab.md](../../../docs/testing/infraweave-lab.md#hosted-vcs-providers)
describe the run. Nothing here is part of infraweave or its reference
deployments.

| Root | Creates |
|---|---|
| `github` | two private repositories in the lab organization, which the lab App, installed on all its repositories, reaches |
| `gitlab` | on the container the job starts: a group, two private projects, and a user who is the group's Maintainer, whose personal access token with `api`, expiring in two days, is the integration's (GitLab refuses a group access token's bot a project access token); on gitlab.com, for a cloud run: the run's group, named as a run repository is, as a subgroup of `parent_group`, and two private projects in it, with the `token` handed in as the integration's |
| `bitbucket-cloud` | two private repositories in the lab workspace's project |
| `azure-devops` | two repositories in the lab project |
| `bitbucket-data-center` | on the container the job starts: a project, two repositories, and the integration's project access token with project admin, expiring in a day |
| `github-run-sources` | for a cloud run, not this job: one private repository in the lab organization, `infraweave-lab-<owner>-sources`, which the cloud hosting environment's lab App, installed on all its repositories, reaches; see below |

Every repository is named `infraweave-lab-<Unix time>-<run ID>`, from the
`suffix` variable, and the second ends `-other`. Each repository's
`local-exec` provisioner runs `infraweave-lab seed-repository`, the
executable the `lab_executable` variable names, which pushes the same
fixed history to each: a base commit, an annotated tag `v1`, `main`'s
head and a `dev` branch. Its dates are fixed, so the commit hashes are
the constants in `internal/vcs/adapters/labrepo`, which
`hostedvcsproviders.TestUnitSeedPushesTheHistoryLabrepoNames` checks.

The integration reaches both repositories. A run's token must reach only
the first:
- **GitHub, GitLab, Bitbucket Data Center:** the token is minted for the
  run and narrowed to the first repository.
- **Bitbucket Cloud, Azure DevOps:** these mint no narrower token, so a
  run borrows the integration's, which reaches both.

Each root declares `backend "local" {}`, so its state lives in the run's
private stage directory, where the destroy reads it; the run refuses to
initialize a root whose state Terraform would keep elsewhere. Each
root's `owner.tf` records the run's owner, `iw-lab-` and a unique
suffix, in its state: the run destroys a root only once its state names
the run's owner. Before applying, the run sweeps a hosted provider's lab
repositories more than a day old that a run whose destroy never ran left
behind, reading the age from the name.

## The lab accounts

The maintainer creates each lab once. Each lab holds nothing but these
repositories.

- **GitHub:**
  - an organization;
  - an owner's classic token with `repo` and `delete_repo`, or a
    fine-grained token on the organization with repository
    Administration write;
  - a GitHub App owned by the organization, registered through the API
    as the lab account's default GitHub App integration, with the permissions
    [its webhook setup](#one-time-github-app-webhook-setup-and-key-rotation)
    lists, installed on all the organization's repositories; the lab holds
    nothing else for it to reach. The lab opens and comments on pull
    requests and reads check runs with a token of this installation, so the
    owner's token needs neither permission.
- **GitLab:** nothing on the local machine. GitLab.com offers group and
  project access tokens only on paid tiers, so a local run starts GitLab
  Community Edition, which offers them on every tier, and makes its
  administrator's token and HTTPS certificate. A cloud run, whose
  deployment cannot reach the runner's container, uses gitlab.com: a
  group for the lab and a user who owns it, whose personal access token,
  scope `api`, is the secret `LAB_GITLAB_TOKEN` and the group's full path
  the secret `LAB_GITLAB_GROUP`, both secrets of `managed-cloud-platform`,
  which the cloud runs read, one group and token for the three cloud
  hosting environments. The reaper sweeps the group with its own token.
  gitlab.com caps a personal access token's life at a year,
  so the maintainer renews it before it expires.
- **Bitbucket Cloud:** a workspace with a project, and an Atlassian
  account's API token with repository admin/delete/read/write and pull request
  read/write scopes on it. Repository hooks also require
  `read:webhook:bitbucket`, `write:webhook:bitbucket` and
  `delete:webhook:bitbucket` on that existing token.
- **Azure DevOps:** an organization with a project, and a personal access
  token with Code (full). The token's owner must also have the project's
  **View subscriptions** and **Edit subscriptions** permissions; Project
  Administrators have both by default. See Microsoft's
  [service-hook permissions guidance](https://learn.microsoft.com/en-us/azure/devops/service-hooks/overview?view=azure-devops#q-what-permissions-do-i-need-to-set-up-a-subscription).
- **Bitbucket Data Center:** a licence; a developer licence will do. The
  run makes the system administrator's password and the HTTPS certificate.

## Secrets

### One-time GitHub App webhook setup and key rotation

The dedicated lab App has no consumers outside this lab. Give it Checks,
Pull requests, Issues and Deployments write, Contents and Metadata read, and
Organization members read. Subscribe to `push`, `pull_request`,
`pull_request_review`, `issue_comment`, `check_run`, `repository` and
`organization`; installation events need no subscription. Approve the updated
permissions on the installation before running the lab.

Activate its webhook once, with a maintainer-controlled HTTPS parking URL,
JSON content type and certificate verification enabled. Activation and event
subscriptions are registration settings; the hook-configuration REST endpoint
does not expose them. This permanent App hook is restored after a lab, not
deleted. Never use an App whose previous secret or other consumers are unknown.

The signing secret is derived from the **existing dedicated App private key**;
there is no additional long-lived workflow secret. `infraweave-lab app`
parses and validates RSA, canonicalizes PKCS1 or PKCS8 PEM to PKCS8 DER, then
derives 32 bytes with HKDF-SHA256, no salt, and the context
`infraweave/vcs-provider-integration/github-app-webhook/v2/<canonical numeric App ID>`. The secret
is the 64 lowercase hex characters of those bytes. Readiness is `v2:` followed
by SHA256 of that same context, a zero byte and the PKIX public-key DER. The
separately printed public-key fingerprint is SHA256 of the PKIX DER alone.

On a trusted local machine, put the existing App ID and PEM key into
`INFRAWEAVE_TEST_VCS_USER` and `INFRAWEAVE_TEST_VCS_TOKEN` without printing them,
then run:

```sh
GOWORK=off go run ./tools/infraweave-lab app secret --secret-file /private/local/lab-hook-secret
```

The requested file must not exist: files and symlinks are refused. It is created
with mode 0600. The command makes no API calls and prints only public metadata.
Use a private local editor to enter that file's value as the dedicated App's
webhook secret, then remove the file. Set the `hosted-vcs-providers` environment **variable**
`VCS_GITHUB_HOOK_READY` to the printed readiness value, and
`VCS_GITHUB_HOOK_PARKED_URL` to the exact configured parking URL, only after completing the
setup. This attests the operator setup; an actual signed delivery proves that
GitHub uses the matching secret. Do not store the derived secret in another
environment secret, Terraform source, workflow output or log.

Changing the App ID, private key or derivation version requires repeating this
procedure and updating readiness together. Re-encoding the same private key
does not. Missing or mismatched readiness fails before any App hook mutation.
Runtime refuses acquisition unless the current URL/media/TLS exactly match that
parking baseline, so a lost previous cleanup cannot become a new baseline.
Runtime supplies the same secret explicitly to each served integration create,
but **never sends a `secret` member to GitHub**, even as null, empty or a masked
value. Its separate PATCH document contains only URL, content type and TLS
verification. A private cleanup journal precedes mutation; uncertain responses
still attempt restoration using fresh bounded cleanup time. Cleanup refuses a
current configuration belonging to another session and keeps its journal for
the workflow's always-cleanup step. Workflow concurrency serializes the App;
GitHub provides no atomic compare-and-swap for this endpoint. Abrupt runner loss
can prevent both in-process and workflow cleanup, so the parking baseline and
retained private journal remain the recovery contract.

### Existing environment credentials

They are the `hosted-vcs-providers` environment's secrets and variables: a credential,
or a value as private as one, is a secret, set with
`gh secret set --env hosted-vcs-providers`, which the run keeps out of its evidence and
masks in the job's log; a name of the lab's organization, workspace or
project is a variable, set with `gh variable set --env hosted-vcs-providers`, which the
evidence and the log keep, so a repository name that contains it stays
readable. Give the environment a deployment branch rule that admits only
`main`. A provider with any of them unset fails, naming those it lacks;
Bitbucket Data Center alone, which the suite file lists as optional, is
skipped without its licence, and the run's summary reports it skipped,
never passed. Each provider's package declares what it reads and which
are secrets, and `TestUnitTheVersionControlProviderMatrixIsTheRegistry` holds
`vcs-provider-integration.yml` to them.

| Provider | Setting | Kind | What it holds |
|---|---|---|---|
| GitHub | `VCS_GITHUB_ORGANIZATION` | variable | the organization's login |
| | `VCS_GITHUB_ADMIN_TOKEN` | secret | the owner's token |
| | `VCS_GITHUB_APP_ID`, `VCS_GITHUB_APP_PRIVATE_KEY` | secret | the App's ID and PEM private key |
| | `VCS_GITHUB_HOOK_READY`, `VCS_GITHUB_HOOK_PARKED_URL` | variable | the hook's readiness value and parking URL |
| Bitbucket Cloud | `VCS_BITBUCKET_CLOUD_WORKSPACE`, `VCS_BITBUCKET_CLOUD_PROJECT_KEY` | variable | the workspace and its project |
| | `VCS_BITBUCKET_CLOUD_EMAIL`, `VCS_BITBUCKET_CLOUD_API_TOKEN` | secret | the account's e-mail and API token |
| Azure DevOps | `VCS_AZURE_DEVOPS_ORGANIZATION_URL`, `VCS_AZURE_DEVOPS_PROJECT` | variable | `https://dev.azure.com/<organization>` and the project |
| | `VCS_AZURE_DEVOPS_PAT` | secret | the personal access token |
| Bitbucket Data Center | `VCS_BITBUCKET_DATA_CENTER_LICENSE` | secret | the licence |

## Running a lab by hand

### Verification phases and cleanup

The run opens one checksum-pinned, account-free cloudflared quick tunnel
before a hosted provider's servers start. Its temporary URL is their public
origin; only the canonical POST webhook path is forwarded to the current
scenario. GitLab CE and licensed Bitbucket Data Center instead reach that
webhook-only listener directly on the runner's Docker bridge. The dedicated
GitLab container permits local hook destinations; this does not change a hosted
GitLab installation. The latest tool/image pins live in `test/deps`; the
dependency refresh workflow updates cloudflared from its official release
checksums alongside the other tools.

The immutable source/credential contract and `vcs/sources.feature` finish before
any webhook scenario mutates `main`. A scenario creates its own integration
through the served API, immediately captures the admin-only hook URL and signing
material, and supplies them through a private Terraform variable file. The
four repository-hook roots keep their optional hooks absent until `hook_url`
is supplied; GitHub uses its separate owned App-hook lease. Source scopes and
credentials are verified independently of those native webhook/feedback effects.

Each provider's webhook case performs genuine Git pushes, proves one tracked
and one proposed run, checks tracked-commit movement, opens a native pull request
without another run, and posts an ordinary pull request comment whose verified
delivery is stored without starting a run. Real launchers use the pinned
Terraform release to plan/apply a built-in `terraform_data` resource. The relay
briefly holds their first reports so native checks can be observed before and
after completion. The feedback case enables `feature:add_plan_pr_comment`,
plans twice on the open request, reads exactly one native comment per run and
checks GitHub's actual minimization state for the previous plan. No comment
commands, action buttons, deployment or environment proofs are part of this lab.

GitHub's individual check retains its per-run resource ID; Bitbucket retains its
native named key. GitLab and Azure may retain native POST history for the same
logical named context, so the lab asserts the latest context's owner and result,
never an older successful history row or a fabricated one-row-per-run guarantee.
GitHub reads filter the current App and reject duplicate owned check resources.

Only the absent optional Data Center licence is a skip, with an explicit
summary reason. A missing secret, a tunnel that does not open, and
authentication, permission, native assertion and cleanup failures fail
and use the provider-issue reporting. An established tunnel's unexpected
exit also fails. A fresh private session has a random identity and
complete readiness/stop/result receipts: cleanup asks the run's tunnel to
stop its actual child, then checks the terminal result written after both
process and stream-reader joins. It never signals a persisted PID or
adopts stale files.

After each scenario the hook is removed, or the permanent App hook is restored
to its attested parking baseline. Independent cleanup deadlines bound Terraform
and App restoration. On every exit the run restores the App's hook from the
scenarios' journals, detaches repository hooks a failed scenario left,
destroys the disposable repositories, reads back that none remains and
closes its tunnel and local container; `infraweave-lab down` resumes that
cleanup from the run's journals after a cancelled job. Variable files, local Terraform
state, captured tool diagnostics and cleanup journals are private; no secret or
masked secret is copied into an App PATCH or public failure message.

The environment's main-only deployment rule can prevent a pre-merge dispatch.
In that case the code PR references the ticket rather than closing it: a new
successful main lab run on every configured provider is still required evidence,
and the earlier source-only run does not satisfy these webhook/feedback proofs.

### Running a provider locally

State is local and ignored, and the provider lock files are committed.
GitLab needs only Docker:

```sh
GOWORK=off go run ./tools/infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration \
  --version-control-provider gitlab --directory /tmp/gitlab-lab
```

A hosted provider needs its `LAB_*` variables, the ones `vcs-provider-integration.yml`
sets from the environment's secrets, and a Linux runner: the pinned
cloudflared is a Linux build. `--tags` narrows the features' scenarios,
which run on their own deployments in the order the platform sets. The
run directory keeps the provider root's stage in `provider/terraform`
and each feature's records in its own directory;
`infraweave-lab down --directory /tmp/gitlab-lab` removes what an
interrupted run left. `LAB_CA_BUNDLE` can select the host trust bundle
that a container's CA joins; on macOS the platform reads
`/etc/ssl/cert.pem`.

`make terraform-validate-hosted-vcs-providers` validates every root against its lock file;
`make terraform-validate-cloud-roots` does the same for `test/terraform/cloud`.

## The cloud run's sources

`github-run-sources` is a per-run root of the managed cloud platform: a
cloud run applies it as its `run-sources` stage, after the hosting
deployment is ready, with the S3 backend of the run's other roots, and
destroys it first at teardown. Its one repository is named for the run's
owner, as the run's journal, its teardown's readback and the reaper
derive it, and is always private. The gherkin feature scenarios push
their files to it as branches of their own, and the deployment clones it
through the lab App of the run's hosting environment.

A cloud run reads what it needs from two places:

- the secrets `LAB_GITHUB_ORGANIZATION`, the lab organization's login,
  and `LAB_GITHUB_ADMIN_TOKEN`, the token this root creates and destroys
  the repository with, which is no App's credential, in the environment
  `managed-cloud-platform`; the reaper sweeps the organization with its
  own token;
- in the environment `managed-cloud-platform`, one App set for each cloud
  hosting environment:
  `LAB_GITHUB_APP_ID_<CLOUD>`, `LAB_GITHUB_APP_PRIVATE_KEY_<CLOUD>`,
  `LAB_GITHUB_HOOK_READY_<CLOUD>` and `LAB_GITHUB_HOOK_PARKED_URL_<CLOUD>`,
  with `<CLOUD>` `AWS`, `AZURE` or `GCP`.

The `github` root's App, `VCS_GITHUB_*` of `hosted-vcs-providers`, is the
`local-machine` one and serves no cloud run.
[bootstrap.md](../../../docs/testing/bootstrap.md#runbook) says how the
three cloud Apps are created.
