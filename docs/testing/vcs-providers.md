# VCS providers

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

`@vcs-lab` places a scenario in the `vcs-lab` partition, which no pull
request runs. Inside it, `@lab:<provider>` (`@lab:github`, `@lab:gitlab`,
`@lab:bitbucket-cloud`, `@lab:bitbucket-dc`, `@lab:azure-devops`) names
the provider whose repositories the scenario or example reaches. It
places nothing: `test/lab/suites/partitions.yaml` exempts the `@lab:`
prefix, and a provider's run selects the scenarios tagged with its
`@lab:<provider>`.

**Kind.** `TestE2E`, on outside infrastructure: the live providers.

## Trigger and cadence

Nightly on `main` (`43 3 * * *`), only when something the suite covers
changed since the last nightly pass, and on dispatch.

## Selection

| Where | What runs |
|---|---|
| Pull request | never: pull requests run the provider fakes in the `integrations` partition |
| Push to `main` | nothing |
| Nightly | all five providers, one job each, when a covered package, a `@vcs-lab` feature, the suite file or a `test/terraform/vcs` root changed; otherwise nothing |
| Weekly | nothing |

## Platform and prerequisites

The `vcs` platform applies `test/terraform/vcs/<provider>` (`github`,
`gitlab`, `bitbucketcloud`, `bitbucketdc`, `azuredevops`), which creates
two private repositories named `infraweave-lab-<Unix time>-<run>`, and
`seed.sh` pushes one fixed history to each. Each run of the `vcs` suite,
one per provider, applies one fresh `dockerservices` deployment.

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
infraweave-lab run vcs --provider gitlab --directory /tmp/vcs-gitlab
```

The `vcs-lab.yml` workflow calls it once per provider. Use `github`,
`gitlab`, `bitbucket-cloud`, `bitbucket-dc` or `azure-devops` for `--provider`.

## System under test

Servers A and B from the build, as the process target, on the run's
`dockerservices` deployment, reached by the real provider through the
webhook path. `TestE2EFeatures` runs the provider's `@vcs-lab`
scenarios, which create everything in the run space; on this process
target `{space}` is the top space.

## Evidence

Each provider uploads `result.json` and `cleanup.json`, the per-feature
Cucumber reports and the `TestE2E<Provider>Lab` log. The passing nightly
publishes a VCS coverage profile keyed to its revision. Pull request
coverage retains its unchanged Go source blocks, which `publish` carries
into `main`'s coverage baseline.

## Cleanup and readback

Before applying, a sweep deletes any `infraweave-lab-` repository older
than a day, reading its age from the name. Every exit path restores the
GitHub App's hook or removes repository hooks, destroys the root, stops
the tunnel and the containers, and reads back that no owned repository or
hook remains.

GitHub preflight checks the live hook's parked URL, content type and TLS
settings against the maintainer's configuration. The App registration
controls activation, and the signed webhook scenarios confirm delivery.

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

Free GitHub-hosted runners, and the test organization, workspace and
project the maintainer provides once on each provider. The environment's
branch rule is the only approval.

## Owning tickets

- #1027: the `vcs` platform in Go, its provider registry, the optional
  provider rule, the `TestE2E<Provider>Lab` names, and `vcs-lab.yml`
  calling `infraweave-lab run vcs` with no shell or Python. It starts
  once #1033 has landed and `main` is green.
- #1033: the `vcs-lab.yml` workflow name and the Go runner for VCS features.
