# VCS providers

Status: target strategy, owned by LAB-07 #1026, LAB-08 #1027 and LAB-14 #1033; today `infraweave-lab.yml` runs the five providers nightly through shell steps and `labctl.py`, and a provider without its secrets, or whose tunnel does not open, passes having run nothing.

## What it proves

That the provider fakes still match the real services. For each of
GitHub, GitLab, Bitbucket Cloud, Bitbucket Data Center and Azure DevOps:

- the provider's `Source`, through `sourcetest`, in
  `TestE2E<Provider>Lab` (`TestE2EGitHubLab`, `TestE2EGitLabLab`,
  `TestE2EBitbucketCloudLab`, `TestE2EBitbucketDCLab`,
  `TestE2EAzureDevOpsLab`);
- the reach of each run's source credential;
- the `@vcs-lab` scenarios: sources, signed webhooks, native feedback and
  Terraform runs from VCS, through `infraweave`.

**Kind.** `TestE2E`, on outside infrastructure: the live providers.

## Trigger and cadence

Nightly on `main` (`43 3 * * *`), and on dispatch.

## Selection

| Where | What runs |
|---|---|
| Pull request, merge queue | never: pull requests and the queue run the provider fakes in the `integrations` partition |
| Nightly | all five providers, one job each |
| Weekly | nothing |

## Platform and prerequisites

The `vcsplatform` applies `test/terraform/vcs/<provider>` (`github`,
`gitlab`, `bitbucketcloud`, `bitbucketdc`, `azuredevops`), which creates
two private repositories named `infraweave-lab-<Unix time>-<run>`, and
`seed.sh` pushes one fixed history to each. Each scenario batch runs on a
fresh `dockerservices` deployment.

- **Credentials.** Secrets of the `vcs-lab` environment, which admits only
  `main`: `VCS_GITHUB_*`, `VCS_BITBUCKET_CLOUD_*`, `VCS_AZURE_DEVOPS_*` and
  the Bitbucket Data Center licence. No provider federates OIDC.
- **Containers.** GitLab CE (`ImageGitLabCE`) on every run; Bitbucket Data
  Center (`ImageBitbucketDC`) when its licence is set.
- **Webhook path.** GitHub, Bitbucket Cloud and Azure DevOps deliver
  through a pinned, checksum-verified `cloudflared` quick tunnel to
  `127.0.0.1:8765`. GitLab CE and Bitbucket Data Center call the listener
  through the Docker bridge gateway.
- **Optional.** The suite file declares Bitbucket Data Center optional.
  Every other provider, its secrets and its tunnel are required.

## Entry point

```sh
infraweave-lab run vcs --provider github|gitlab|bitbucketcloud|bitbucketdc|azuredevops
```

## System under test

Servers A and B from the build, as the process target, on the run's
`dockerservices` deployment, reached by the real provider through the
webhook path. `TestE2EFeatures` runs the `@vcs-lab` scenarios.

## Evidence

Per provider: the run's `run.json` with the revision, attempt and
outcome of each step, the Cucumber report and the `TestE2E<Provider>Lab`
log, with every value derived from a secret masked.

## Cleanup and readback

Before applying, a sweep deletes any lab repository older than a day,
reading its age from the name. Every exit path restores the GitHub App's
hook or removes repository hooks, destroys the root, stops the tunnel and
the containers, and reads back that no owned repository or hook remains.

## Pass, skip and fail rules

- Pass: the source contract and every selected scenario pass, and cleanup
  readback is clean.
- Fail: a required provider's secret is missing, its tunnel does not open,
  or any test or cleanup fails. A missing prerequisite never skips.
- Skip: only Bitbucket Data Center without its licence. The summary
  reports it as skipped, with the reason, never as passed.
- A failure opens an issue for the provider, or comments on the open one.
  It never blocks a merge.

## Cost and approval

Free GitHub-hosted runners, and the lab organization, workspace and
project the maintainer provides once. The environment's branch rule is
the only approval.

## Owning tickets

- LAB-07 #1026: the tunnel, GitHub App and PKI commands.
- LAB-08 #1027: the `vcsplatform`, its provider registry, the optional
  provider rule and the `TestE2E<Provider>Lab` names.
- LAB-14 #1033: the workflow calls `infraweave-lab`, and an optional skip
  reports as skipped.
