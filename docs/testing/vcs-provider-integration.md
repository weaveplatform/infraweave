# vcs-provider-integration

## What it proves

That the provider fakes still match the real services. For each of
GitHub, GitLab, Bitbucket Cloud, Bitbucket Data Center and Azure DevOps:

- the provider's `Source`, through `sourcetest`, in
  `TestE2E<Provider>SourceContract` (`TestE2EGitHubSourceContract`, `TestE2EGitLabSourceContract`,
  `TestE2EBitbucketCloudSourceContract`, `TestE2EBitbucketDataCenterSourceContract`,
  `TestE2EAzureDevOpsSourceContract`);
- the reach of each run's source credential;
- the `@vcs-provider-integration` gherkin feature scenarios: sources, signed webhooks, native feedback and
  Terraform runs from VCS, through `infraweave`.

`@vcs-provider-integration` places a gherkin feature scenario in the
`vcs-provider-integration` placement tag group, which no pull request
runs. Inside it, `@version-control-provider:<provider>`
(`@version-control-provider:github`, `@version-control-provider:gitlab`,
`@version-control-provider:bitbucket-cloud`,
`@version-control-provider:bitbucket-data-center`,
`@version-control-provider:azure-devops`) names the provider whose
repositories the gherkin feature scenario reaches. It places nothing:
`test/lab/hosting-environments/gherkin-placement.yaml` lists the
`@version-control-provider:` prefix under `nonPlacingTags`, and a
provider's run selects the gherkin feature scenarios tagged with its
`@version-control-provider:<provider>`.

**Kind.** `TestE2E`, on outside infrastructure: the live providers.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/vcs-provider-integration.yaml` (five version control providers; `bitbucket-data-center` optional) | `hosted-vcs-providers` | runs |
| `aws` | `test/lab/hosting-environments/aws/vcs-provider-integration.yaml` (`github`, `gitlab`, `bitbucket-cloud`, `azure-devops`) | `managed-cloud-platform` | runs |
| `azure` | `test/lab/hosting-environments/azure/vcs-provider-integration.yaml` (`github`, `gitlab`, `bitbucket-cloud`, `azure-devops`) | `managed-cloud-platform` | runs |
| `gcp` | `test/lab/hosting-environments/gcp/vcs-provider-integration.yaml` (`github`, `gitlab`, `bitbucket-cloud`, `azure-devops`) | `managed-cloud-platform` | runs |

The rest of this page describes `local-machine`, but for
[On a cloud hosting environment](#on-a-cloud-hosting-environment).

## On a cloud hosting environment

Each cloud hosting environment runs `vcs-provider-integration` on the
cloud deployment that [`cross-cloud-workers`](cross-cloud-workers.md)
describes, as one capability profile of its whole run. Its file declares
the `version-control-provider` dimension: `github`, `gitlab`,
`bitbucket-cloud` and `azure-devops`. `gitlab` runs on gitlab.com in
place of the runner's container, as below. Bitbucket Data Center runs on
`local-machine` alone:
it is a container on the runner, which no cloud deployment reaches, and
a cloud run refuses it before it provisions anything.

The providers run one after the other, each one phase of the capability
profile's result named for the provider, every one even after another
failed. For each provider:

- `environment.yaml` lists its root under
  `test/terraform/hosted-vcs-providers` as a `version-control-provider`
  root, journalled under the provider's name. The run applies it as a
  stage of the cloud run, its state kept on the local backend with a copy
  in the run-state store, since the gherkin feature scenarios apply the
  root again from its data directory.
- No quick tunnel opens and no Docker services start: the provider
  delivers its webhooks to the deployment's public URL, which is the vcs
  section's `publicUrl`; `webhookListen` is empty, and the hook journals
  are in the provider's directory below the capability profile's.
- Each feature file runs against the deployment's manifest, with the
  tag expression `(@target:deployed) and @version-control-provider:<provider>`.
- The provider's own cleanup destroys its root before the next provider
  starts; a teardown destroys whatever one left before the workers and
  the hosting deployment.

`gitlab` is GitLab Community Edition in a container on `local-machine`
and the test group on gitlab.com on a cloud hosting environment, chosen
by whether the run is attached to a cloud deployment, never by a variable
alone. On gitlab.com no container starts and no token is minted: the
root makes the run's group, named as a run repository is, as a subgroup
of `LAB_GITLAB_GROUP`, and its two projects in it, and hands on
`LAB_GITLAB_TOKEN`, the personal access token, scope `api`, of a user who
owns the test group. The test group is on GitLab Free (its Billing page
reads "Your group is on GitLab Free"). GitLab.com grants group and project
access tokens on Premium and Ultimate alone, so on gitlab.com
`TestE2EGitLabSourceContract` exercises the lent-token path: `Mint` is
`ErrFreeTier` and the run is lent `LAB_GITLAB_TOKEN`, which reads both of
the run's projects. The container is self-managed, which mints on any
licence, so on `local-machine` the test exercises minting: the run's
project access token reads its project alone, and nothing once revoked.
A free user may make subgroups of a group they own, never a top-level
group. The three cloud hosting environments share the group,
so the sweep deletes only its own subgroups named as run repositories
that are more than a day old, reading the age from the name. The
readback reads the run's projects and its group by path; GitLab renames
what it marks for deletion, so a marked one reads back as gone, as it
does in the container. The `gitlab-token` prerequisite reads the group
with the token before a run that selects `vcs-provider-integration`
provisions anything.

Preflight names every `LAB_*` variable a provider lacks, so a run that
cannot reach a provider fails before it provisions anything. Every
cloud run reads the two gitlab.com and the seven Bitbucket Cloud and
Azure DevOps secrets of `managed-cloud-platform` that
[bootstrap](bootstrap.md#the-shared-test-account-secrets) lists, beside
the GitHub ones it already reads; the reaper sweeps with
[its own credentials](bootstrap.md#the-reapers-credentials). `--version-control-provider <provider>` with
`--capability-profile vcs-provider-integration` narrows the run to one
provider; a value the file does not declare is refused before anything
is provisioned:

```sh
infraweave-lab run --hosting-environment aws --capability-profile vcs-provider-integration \
  --version-control-provider github --dry-run
```

## Run trigger cadence

`nightly-if-changed` on `main` (`43 3 * * *`), only when something the
capability profile covers changed since the last nightly pass, and
`manual-dispatch`, which always runs. The cloud hosting environments'
rows would run `weekly-if-changed`, `pre-release` and `manual-dispatch`.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never: pull requests run the provider fakes in the `integrations` parallel job partition |
| `main-publish` | nothing |
| `nightly-if-changed` | all five providers, one job each, when a covered package, a `@vcs-provider-integration` feature, the capability profile file or a `test/terraform/hosted-vcs-providers` root changed; otherwise nothing |
| `weekly-if-changed` | nothing |

## Provisioned test infrastructure and prerequisites

[`hosted-vcs-providers`](provisioned-test-infrastructure.md#hosted-vcs-providers)
applies the provider's root under `test/terraform/hosted-vcs-providers`
(`github`, `gitlab`, `bitbucket-cloud`, `bitbucket-data-center`, `azure-devops`),
which creates two private repositories named
`infraweave-lab-<Unix time>-<run>` and `…-other`, and `infraweave-lab seed-repository`
pushes one fixed history to each. Each run, one per provider,
runs its three features in order, `sources`, `webhooks`, then `feedback`,
each on a fresh `local-docker-services` deployment of its own: the features
share one webhook listener, and the source-history checks must finish
before a webhook gherkin feature scenario changes `main`.

- **Credentials.** Secrets of the `hosted-vcs-providers` environment, which admits only
  `main`: `VCS_GITHUB_*`, `VCS_BITBUCKET_CLOUD_*`, `VCS_AZURE_DEVOPS_*` and
  the Bitbucket Data Center licence. No provider federates OIDC.
- **Containers.** GitLab CE (`ImageGitLabCE`) on the local machine (a
  gitlab.com test group on a cloud hosting environment); Bitbucket Data
  Center (`ImageBitbucketDC`) when its licence is set. Each is the run's
  own, named after its owner and bound to the runner's loopback, and
  serves a certificate the run issues; the run makes its administrator's
  credentials.
- **GitHub App.** The App is the `local-machine` hosting environment's
  own test GitHub App; each cloud hosting environment has another, so this
  workflow and the cloud runs never contend for one webhook. Before a
  GitHub run, its preflight checks the App's setup and reads the App's
  live webhook configuration: one that is not the parked URL fails the
  run, naming both ways to park it. The run leases the hook for its
  gherkin feature scenarios and parks it again from its journals; when
  the journals are gone, `infraweave-lab app restore --parked` parks it.
  There are four test GitHub Apps, all in the test organization and
  installed on all its repositories:

  | App | Serves | Secrets |
  |---|---|---|
  | the `local-machine` App | this workflow, unchanged | `VCS_GITHUB_*` of `hosted-vcs-providers` |
  | the `aws` App | the `aws` hosting environment's cloud runs | `LAB_GITHUB_*_AWS` of `managed-cloud-platform` |
  | the `azure` App | the `azure` hosting environment's cloud runs | `LAB_GITHUB_*_AZURE` of `managed-cloud-platform` |
  | the `gcp` App | the `gcp` hosting environment's cloud runs | `LAB_GITHUB_*_GCP` of `managed-cloud-platform` |

  A cloud run clones its private source repository through its hosting
  environment's App. Running a cloud hosting environment by hand with the
  `local-machine` App's values contends with this workflow for that
  App's webhook.
- **Webhook path.** GitHub, Bitbucket Cloud and Azure DevOps deliver
  through a pinned, checksum-verified `cloudflared` quick tunnel to
  `127.0.0.1:8765`. trycloudflare.com refuses quick tunnels for a while
  once asked for many, as the provider jobs that start together do, so a
  session that ends without opening is started again, up to three
  sessions. A tunnel that does not open then fails the run and keeps its
  last session's `tunnel-cloudflared.log` in the run's `evidence`, where
  cloudflared says why it ended; the error names the file but repeats none
  of cloudflared's lines. A provider resolves the tunnel's hostname
  through its own resolver, and for minutes after cloudflared prints it
  one can find nothing: GitHub then delivers nothing, and Bitbucket Cloud
  refuses the hook with `Not an allowed webhook destination: URL
  resolution failed`. So before any hook is set or leased, the run waits
  up to 10 minutes (`tunnel.ReachBound`) until the hostname resolves
  through the DNS-over-HTTPS APIs of both 1.1.1.1 and 8.8.8.8, never the
  runner's own resolver, and a probe sent to the public URL is recorded
  by a listener `infraweave-lab` holds on `127.0.0.1:8765`. A status from
  Cloudflare's edge alone proves nothing. A tunnel that is not proved
  reachable within the bound fails the run, naming its hostname and each
  check that never passed; the hostname, like the URL, is redacted from
  the run's records and masked in the job's log. A gherkin feature scenario still applies a Bitbucket Cloud
  hook again while Bitbucket refuses it with that error, for up to the
  same 10 minutes; any other hook failure fails at once. GitLab CE and
  Bitbucket Data Center call the listener through the Docker bridge
  gateway.
- **Optional.** The capability profile file declares Bitbucket Data Center optional.
  Every other provider, its secrets and its tunnel are required.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration \
  --version-control-provider github|gitlab|bitbucket-cloud|bitbucket-data-center|azure-devops
infraweave-lab down --directory <the run's directory>
```

The job
`local-machine · vcs-provider-integration · version-control-provider=<provider>`
of `vcs-provider-integration.yml` calls it once per provider. Its one other shell step, `Read the pinned
Terraform release`, reads the Terraform version `test/deps/tools.go` pins
with `sed` for `hashicorp/setup-terraform`; `down` resumes a cleanup a cancelled job left.
Each provider is a package under `internal/devtools/lab/hostedvcsproviders`,
registered in infraweave-lab's registry;
[infraweave-lab.md](infraweave-lab.md#hosted-vcs-providers) says how to add
one.

## System under test

Servers A and B from the build, as the process target, on the run's
`local-docker-services` deployment, reached by the real provider through the
webhook path. `TestE2EFeatures` runs the provider's `@vcs-provider-integration`
gherkin feature scenarios, which create everything in the run space; on this process
target `{space}` is the top space.

### The two targets

Every `@vcs-provider-integration` gherkin feature scenario carries exactly
one of `@target:deployed` and `@target:process-only`, which
`TestUnitEveryHostedProviderScenarioIsDeployedOrNamedProcessOnly` checks.
One text serves both targets: names carry `{prefix}` and live in `{space}`,
which on the process target expand to today's empty prefix and the top
space.

- **Process target.** The run's ingress listens on `vcs.webhookListen`
  and forwards the provider's webhooks, which reach it at `vcs.publicUrl`,
  to server A; the gherkin feature scenario's launcher runs the stack's worker behind the
  relay.
- **Deployed target.** The manifest's `vcs.webhookListen` is empty, which
  `deployment.Decode` accepts only when the capability profile targets a
  deployed server, and `vcs.publicUrl` is the deployed server's own public
  URL, `platform.publicUrl`: the provider delivers to the server, and the
  setup starts no listener and gives the servers no settings and no CA:
  the deployed server trusts what its deployment trusts, and hosted
  gitlab.com's CA file is the system's roots. The live
  stack runs on attached pool 1 of the first worker pool cloud the
  manifest's `workers` section names, by the pool ID its WorkerPool
  resource's `status.poolID` records: the section names the resource,
  and the server binds a stack only to a pool ID. A refused integration
  or stack fails the step with the server's answer. The live integration is the
  account's default only in the top space, where a default lives, so in a
  deployed run space it is a further integration. The GitHub App's
  webhook lease is the same on both targets: the setup leases the App's
  hook, pointing it at the integration's endpoint under the public URL,
  journals the lease under `vcs.hookJournals`, and restores it after the
  gherkin feature scenario.

The steps reach the server only through its public API and the provider
through the provider's API. Where a step holds more on the process
target, the extra fact comes from the database or the process:

| Step | Process target | Deployed target |
|---|---|---|
| `the live native check for run "<run>" is pending before its worker reports` | holds the worker's reports through the relay until the check reads pending | reads the check until it is pending, or the provider's own record shows it pending first: a GitHub check run started before it completed, a GitLab or Azure DevOps status history with a pending status for the run, a Bitbucket Cloud build status created before its last update |
| `the live native check for run "<run>" reaches success in its original resource` | waits for the event sink and the report jobs in the database first | reads the check until it succeeds |
| `the live native check for run "<run>" reaches its failed outcome` | as for success | reads the discarded run's check until it fails |
| a GitHub check's binding to its stack | its external ID, the stack's own ID, from the database, and its details URL | its details URL, the run's URL, whose stack `GET /runs/{id}/stack` answers |
| the step that opens the pull request without another run | the same | waits until the deliveries API lists every new delivery `SETTLED`, the request's among them, then counts the stack's runs through the run search |
| `an ordinary live pull request comment is stored and starts no run` | also finds the stored body holding the comment's marker and checks its signature | as for the pull request; a delivery is listed only once verified |
| `the live run "<run>" retains these policy owners and receipts:` | also holds the database's flag owners to the table | the run's receipts from `GET /runs/{id}`: each row's policy, by `policySlug`, the only one whose receipts raise its flag |

A delivery is `SETTLED` once every job it dispatched has finished, so
none of its stack evaluations can still create a run.

The hosted providers' examples of `provider_webhooks.feature` and
`provider_feedback.feature`, and every `@vcs-provider-integration`
gherkin feature scenario of `sources.feature`, are `@target:deployed`.
The GitHub source gherkin feature scenario's integration is the
account's default, in the top space; the gherkin feature scenario's
cleanup deletes it after its stack. Bitbucket Data Center keeps no build status history, so on a deployed
target its check must be seen pending.

## Evidence

Per provider: the run's `result.json`, with the revision, each phase's
outcome and census, or the reason a run was skipped; `cleanup.json`, with
what the cleanup removed and read back; the provider root's Terraform
log; the `TestE2E<Provider>SourceContract` log; and each feature's own records. A failed
gherkin feature scenario also keeps the listener's deliveries and connection counts
(`listener-connections.json`: connections accepted, and those that closed
before a request byte arrived, so a connection GitLab dropped differs from one
it never made), GitLab's hook events and Sidekiq metrics,
`gitlab-hook-errors.json` (for each hook event GitLab recorded without an HTTP
status, such as `internal error`: the hook log's `internal_error_message`, read
in GitLab's database with `gitlab-psql` from `web_hook_logs_daily`, and the
lines of `exceptions_json.log`, `application_json.log` (`WebHook Error`) and
Sidekiq's log that name a web hook; each container read has its own deadline,
so a slow one costs no other, and a read that fails is recorded in the file;
Sidekiq's metrics are read before the container reads), and Bitbucket Cloud's `bitbucket-hook-requests.json`: each
hook's URL, state and events. Bitbucket Cloud's REST API serves no hook
request history, so the file says so; the hook has its history enabled, and
the repository's webhooks page shows it under View requests. On Azure DevOps a failed gherkin feature scenario keeps
`azure-devops-hook-notifications.json`: each service hook subscription that
delivers to the gherkin feature scenario's listener or that the hooks root
created (the hooks root's Terraform address, event type, status and when Azure
DevOps last modified it, resource version, the repository and project it
filters on, and the newest notification's result, or `none`) with the
notifications Azure DevOps recorded for it (created and modified times, event
type, status, result, attempts, the listener's response and Azure DevOps's
error message and detail; never the request, its body or the basic-auth
secret). A subscription the hooks root created that the organization's listing
lacks is read by its ID, and one Azure DevOps answers 404 for is kept with
`absent: true`, so a subscription Azure DevOps deleted is told from one that
never matched the event. Each read has its own
deadline and a read that fails is recorded in the file, so Azure DevOps
never sending an event is told from sending it late or failing to. A gherkin feature scenario that
posted an ordinary comment also keeps `native-comment.json`: its marker and the
creation time the provider stamped (Azure DevOps only), to read the
notification times against. Every failed gherkin feature scenario that
started a server also keeps `queue-jobs.json`, read from the
database its servers use: each queue job that has not succeeded, with its
kind, state, attempt, `run_at`, `lease_until` and last error, and the
`pg_stat_activity` sessions waiting on a lock, with the sessions blocking them
and their `pg_locks` rows; a read that fails is recorded in the file instead.
A provider call that fails or takes longer than five seconds leaves a
`provider call slow or failed` line in `server.stdout`, with the provider, the
route template (for a raw Git repository, its smart HTTP route), the status
and the duration, so a report job stalled on a
provider names the call. Every phase
delivered through the quick tunnel that fails keeps `tunnel-cloudflared.log`
(cloudflared's redacted, bounded output) and `tunnel-metrics.txt` (one
scrape of its request, error and edge-connection series), which tell a
webhook the provider never sent from one the tunnel lost. Every
value the run treats as a credential is redacted from them and masked in
the job's log. The job summary has one line per provider: passed, skipped
or failed. The runs' coverage replaces the `local-machine/vcs-provider-integration` entry of
`main`'s coverage baseline.
When `main`'s head commit has no baseline, as a documentation-only or
release-only merge leaves, the coverage job skips the merge with a notice
naming the commit and the run's result is its provider legs'.

## Cleanup and readback

Before applying, a hosted provider's sweep deletes any `infraweave-lab-`
repository older than a day, reading its age from the name; Azure DevOps
also purges them from the project's recycle bin. Every exit path removes
each feature's deployment, restores the GitHub App's hook or detaches the
repository hooks a failed gherkin feature scenario left, destroys the root, stops the
tunnel and the containers, and reads back that no owned repository or
hook remains. A repository that still answers is asked again every five
seconds for up to two minutes, since GitHub answers for a repository a
while after deleting it; one that outlives that is deleted, read back
again, and still fails the run. Bitbucket Cloud can answer 404 for a
repository it holds, so its readback also counts a repository the
workspace's listing still names. GitLab removes a project for good only once it is marked
for deletion, so its readback marks a project first, then removes it by
its id under the path GitLab renamed it to;
on Azure DevOps it purges the run's repositories from the recycle bin and
deletes the service hook subscriptions that deliver to the run. The
cleanup reads the run from its journals, so `infraweave-lab down` in
another process resumes where a run stopped. GitLab and Bitbucket Data
Center serve the run from its own container, so once a cleanup has
removed the container its absence is the readback: their repositories and
hooks went with it, and the job's `down` after a finished run passes
without asking an API that no longer answers.

A provider's server errors and failed connections are retried four times,
from five seconds apart; an apply or destroy of its root that fails with a
server error, a reset connection or a rejected push, three times, from
thirty seconds apart. So is an apply whose provider lost a repository it
created, reporting "Root object was present, but now absent": Bitbucket
Cloud can answer 404 to the read straight after a create, and the next
attempt imports, through the root's `adopt` variable, each run repository
the workspace holds and the state lacks rather than creating it again.

## Pass, skip and fail rules

- Pass: the source contract and every selected gherkin feature scenario pass, and cleanup
  readback is clean.
- Fail: a required provider's secret is missing, its tunnel does not open,
  or any test or cleanup fails. A missing prerequisite never skips.
- Skip: only Bitbucket Data Center without its licence. The summary
  reports it as skipped, with the reason, never as passed.
- A failure opens an issue for the provider, or comments on the open one.
  It never blocks a merge.

## Cost and approval

Free GitHub-hosted runners, and the test organization, workspace and
project the maintainer provides once on each provider. The environment's
branch rule is the only approval.

## Owning tickets

- STABILISE-15 ([#1348](https://github.com/weaveplatform/infraweave/issues/1348)):
  GitLab's error for each failed webhook delivery.
- STABILISE-16 ([#1376](https://github.com/weaveplatform/infraweave/issues/1376)):
  a timed-out queue job's failure and slow provider calls.
- STABILISE-17 ([#1377](https://github.com/weaveplatform/infraweave/issues/1377)):
  Azure DevOps's notification history for each service hook.
- STABILISE-28 ([#1741](https://github.com/weaveplatform/infraweave/issues/1741)):
  the state of each service hook subscription the hooks root created.
- SELECTION-09 ([#1197](https://github.com/weaveplatform/infraweave/issues/1197)):
  scheduled-run change detection derived from the capability profile file.
- CLOUD-19a ([#1266](https://github.com/weaveplatform/infraweave/issues/1266)) to
  CLOUD-19c ([#1268](https://github.com/weaveplatform/infraweave/issues/1268)):
  the `aws`, `azure` and `gcp` rows, on a cloud deployment.
