# scim-protocol-compliance

## What it proves

That the SCIM v2 service provider passes a generic SCIM client's
compliance checks. scim2-tester, through scim2-cli, checks `/scim/v2`:
discovery of the service provider configuration, schemas and resource
types, then create, read, replace, PATCH and delete of users and groups,
each with generated values. Every check passes but those
`test/scim-compliance/departures.json` records, each group with the <!-- vocabulary:allow -->
reason the service provider departs from it.

**Kind.** `TestAcc`: `TestAccFeatures` runs the
`@scim-protocol-compliance` gherkin feature scenario,
`features/auth/scim_compliance.feature`, against the process target, and
needs Docker and scim2-cli on the runner.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/scim-protocol-compliance.yaml` | `local-testcontainers` | runs |

## Run trigger cadence

`pull-request`, when a path the workflow lists changes, `manual-dispatch`
and `developer-machine`.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | `scim-protocol-compliance.yml`, when the pull request changes the SCIM server adapter (`internal/access/internal/adapters/scimserver/`), the SCIM core (`internal/access/internal/core/scim/`), the SCIM store files and migrations, the feature file, its steps, `test/scim-compliance/` or the workflow itself | <!-- vocabulary:allow -->
| `manual-dispatch` | the same, always |
| `main-publish`, `nightly-if-changed`, `weekly-if-changed` | nothing |

The workflow's own path filter selects it; `infraweave-lab plan` does not.
The `scim-protocol-compliance` tag group of the gherkin placement places
the gherkin feature scenario before the parallel job partitions, so no
parallel job partition of
[`product-feature-acceptance`](product-feature-acceptance.md) runs it.

## Provisioned test infrastructure and prerequisites

[`local-testcontainers`](provisioned-test-infrastructure.md#local-testcontainers)
on `ubuntu-latest` with Docker: PostgreSQL and the in-process OIDC
issuer the gherkin feature scenario's tags name. scim2-cli and
scim2-tester are installed into a virtual environment from
`test/scim-compliance/requirements.txt`, which pins them and every <!-- vocabulary:allow -->
dependency by hash, so a changed or substituted package fails the
install. `INFRAWEAVE_ACCEPT_SCIM_TESTER` names the `scim2` executable;
unset, the step looks for `scim2` on `PATH`, and without one the step
fails, naming the variable.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile scim-protocol-compliance
make accept CAPABILITY_PROFILE=scim-protocol-compliance
```

In CI, the job `local-machine · scim-protocol-compliance` of
`scim-protocol-compliance.yml` calls
`make accept CAPABILITY_PROFILE=scim-protocol-compliance`.

## System under test

Two `infraweave all` replicas on one PostgreSQL database, built from the
checkout. The gherkin feature scenario enables the home organization's
OIDC provider, creates its SCIM client, trades the client's credentials
for a bearer token and runs the tester against `/scim/v2` with it. The
tester sends its checks back to back, so the servers' standard budget
covers them all.

## Evidence

The tester's `report.jsonl`, one JSON line per check, and `summary.txt`,
uploaded whatever the outcome as `scim-protocol-compliance-report` and
kept 30 days. The job summary counts the checks by outcome and lists the
failed ones. After a failure, `test/acceptance/out` is uploaded as
`scim-protocol-compliance-evidence`.

## Cleanup and readback

The run's one go test invocation removes its own containers; a runner's
containers end with the runner.

## Pass, skip and fail rules

- Pass: every check passes, or fails only where `departures.json`
  records a departure.
- Fail: any other failed check, a missing scim2-cli, or a failed step.
- The job is informational: the quality gate does not need it, so a
  failing check shows on the pull request without blocking its merge.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- SELECTION-07 ([#1229](https://github.com/weaveplatform/infraweave/issues/1229)):
  selected through the plan, with scim2-cli from a pinned container.
