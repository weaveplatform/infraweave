# scim-protocol-compliance

## What it proves

That the SCIM v2 service provider passes a generic SCIM client's
compliance checks. scim2-tester, through scim2-cli, checks `/scim/v2`:
discovery of the service provider configuration, schemas and resource
types, then create, read, replace, PATCH and delete of users and groups,
each with generated values. Every check passes but those
`test/acceptance/internal/steps/auth/scim_departures.json` records, each
group with the reason the service provider departs from it. The step
package embeds the file.

**Kind.** `TestAcc`: `TestAccFeatures` runs the
`@scim-protocol-compliance` gherkin feature scenario,
`features/auth/scim_protocol_compliance.feature`, against the process
target, and needs Docker on the runner.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/scim-protocol-compliance.yaml` | `local-testcontainers` | runs |

## Run trigger cadence

`pull-request`, when the test selection selects it, and `developer-machine`.
`main-publish` runs it only as `pull-request` does, in the gate the
Publish workflow runs on a pushed commit no passing pull-request run
tested.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | `local-machine/scim-protocol-compliance` when `infraweave-lab select-tests` selects it: a package the features' test binary or a shipped binary under `cmd/` links, among them the SCIM server adapter, the SCIM core, the SCIM store and the step package with its embedded departures, a file the features' test binary read, the feature file, or the `local-testcontainers` package changes |
| `main-publish` | what `pull-request` runs, when the Publish workflow runs the gate on a pushed commit no passing pull-request run tested |
| `nightly-if-changed`, `weekly-if-changed` | nothing |

No path filter selects it. The `scim-protocol-compliance` tag group of
the gherkin placement places the gherkin feature scenario before the
parallel job partitions, so no parallel job partition of
[`product-feature-acceptance`](product-feature-acceptance.md) runs it.

## Provisioned test infrastructure and prerequisites

[`local-testcontainers`](provisioned-test-infrastructure.md#local-testcontainers)
on `ubuntu-latest` with Docker: PostgreSQL and the in-process OIDC
issuer the gherkin feature scenario's tags name. scim2-cli runs from
`deps.ImageSCIM2CLI`, the `ghcr.io/python-scim/scim2-cli` image
`test/deps/images.go` pins by the digest of its multi-platform index and
`deps-refresh.yml` moves to its newest release; nothing is installed on
the runner. The step pulls the image when absent and runs one container
of it on the network `Launchers.Network` answers: the host's on Linux, a
forwarder's elsewhere, so the replica's loopback address reaches it
unchanged. The bearer token travels in the container's environment as
`SCIM_CLI_HEADERS`, never on its command line, and the report is read
from its standard output, so nothing is mounted.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile scim-protocol-compliance
make accept CAPABILITY_PROFILE=scim-protocol-compliance
```

In CI, the `quality-gate.yml` job `local-machine · scim-protocol-compliance`
of the capability-profiles matrix runs the first command with `--fips`,
as its matrix siblings do.

## System under test

Two `infraweave all` replicas on one PostgreSQL database, built from the
checkout. The gherkin feature scenario enables the home organization's
OIDC provider, creates its SCIM client, trades the client's credentials
for a bearer token and runs the tester against `/scim/v2` with it. The
tester sends its checks back to back, so the servers' standard budget
covers them all.

## Evidence

The tester's `report.jsonl`, one JSON line per check, and `summary.txt`,
under `evidence/scim-protocol-compliance/` of the run directory, with the
run's `result.json`, `readiness.json` and `cleanup.json`. CI uploads them
whatever the outcome as `evidence-local-machine-scim-protocol-compliance`,
the coverage as `cover-local-machine-scim-protocol-compliance` and the
recorded reads as `reads-local-machine-scim-protocol-compliance`. The
step's output prints the tester's summary and the line
`scim2-tester ran N checks; M failed as recorded departures`.

## Cleanup and readback

The step removes the tester's container and its forwarder whatever the
outcome, and the run's one go test invocation removes its own
containers.

## Pass, skip and fail rules

- Pass: every check passes, or fails only where `scim_departures.json`
  records a departure.
- Fail: any other failed check, a report of no check, a tester exit other
  than 0 or 1, an image that does not pull, or a failed step.
- The job is a job of the quality gate, which needs it whenever the test selection
  selects it.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- SELECTION-07 ([#1229](https://github.com/weaveplatform/infraweave/issues/1229)):
  selected through the test selection as a job of the quality gate, with scim2-cli
  from a digest-pinned container.
