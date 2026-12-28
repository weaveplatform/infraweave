# infraweave

[![main](https://img.shields.io/github/actions/workflow/status/weaveplatform/infraweave/selection-maps.yml?branch=main&label=main&logo=github)](https://github.com/weaveplatform/infraweave/actions/workflows/selection-maps.yml?query=branch%3Amain)
[![Release](https://img.shields.io/github/v/release/weaveplatform/infraweave?include_prereleases&sort=semver)](https://github.com/weaveplatform/infraweave/releases)
[![Go Version](https://img.shields.io/github/go-mod/go-version/weaveplatform/infraweave?logo=go)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/weaveplatform/infraweave/pkg/sdk.svg)](https://pkg.go.dev/github.com/weaveplatform/infraweave/pkg/sdk)
[![License](https://img.shields.io/github/license/weaveplatform/infraweave)](LICENSE)
[![OpenAPI](https://img.shields.io/badge/OpenAPI-3.0.3-6BA539?logo=openapiinitiative&logoColor=white)](api/api.openapi.yaml)
[![FIPS 140-3](https://img.shields.io/badge/FIPS%20140--3-certified%20Go%20module-0A66C2)](docs/research/decisions/0013-secrets-at-rest.md#fips-140-3)

infraweave is a containerised, self-hosted platform for running infrastructure
and configuration as code as a team. It runs Terraform, OpenTofu and
Terragrunt today. Pulumi, AWS CloudFormation, Kubernetes manifests and
Ansible are next, under the same stacks, policies and audit trail.
- **Stacks:** they plan and apply from your repositories.
- **Policies:** they decide what may run and who may approve it.
- **Cloud credentials:** runs borrow them without a stored key.
- **Worker pools:** they execute the work next to the infrastructure it changes.

Everything infraweave does is an operation of one REST API described by
OpenAPI 3, so a script, a pipeline, the Go SDK and the `infraweavectl` CLI
all drive it the same way.

> [!NOTE]
> infraweave has not published its first release yet. The API and the
> configuration may still change between commits on `main`. Follow
> [the build status](docs/implementation/plan.md#build-status) for what each
> phase delivers.

## Why infraweave

- **One control plane for every infrastructure tool.** Teams running
  Terraform, OpenTofu, Terragrunt and, as they land, Pulumi, CloudFormation,
  Kubernetes and Ansible get one way to:
  - review a change;
  - approve it;
  - apply it;
  - see who did what.
- **Every change reviewed like code.** A push to a tracked branch plans the
  stack and reports the change on the commit or merge request, and merging
  applies it. Every run keeps its plan, its log and its approvals, so an
  auditor's question has an answer in the run itself.
- **Guardrails that explain themselves.**
  - Rego policies decide who signs in, which pushes start runs, whether a plan may apply, who must approve it and what a run may initialize.
  - Every decision is recorded with the input it saw.
  - A policy can be simulated against real recorded inputs before it is enforced.
- **No standing cloud keys.**
  - infraweave is an OpenID Connect identity provider.
  - AWS, Google Cloud, Azure, Vault and Kubernetes trust it directly, so a run assumes a short-lived role for its stack.
  - No long-lived secret sits in a variable waiting to leak.
- **Runs inside your network.** Private worker pools run on your Docker
  hosts or your Kubernetes clusters. A run reaches private endpoints without
  you opening them to the internet, and the server can be held to admit only
  signed runs.
- **Drift caught before it bites.** Scheduled proposed runs compare live
  infrastructure with its code and surface the difference, or reconcile it.
  Stack dependencies apply in order and pass outputs downstream.
- **Self-service without handing out admin.**
  - **Spaces:** nest, so a platform team publishes shared contexts and policies once.
  - **Roles and bindings:** delegate stacks to the teams that own them.
  - **Teams:** sign in through your identity provider with SSO, SCIM and MFA.
- **Your data, your keys, your cloud.** infraweave needs only PostgreSQL and
  an object store, so it runs in any cloud, on premises or air-gapped.
  - **Every secret** is sealed under a key encryption key you hold: locally, or in AWS KMS, Google Cloud KMS, Azure Key Vault or Vault Transit.
  - **Rotation** is built in.
  - **Builds** use the certified FIPS 140-3 Go Cryptographic Module.
- **Automation-first.** The console, the CLI and the Go SDK all use the
  public REST API, and none of them has a private route. So anything you can
  do by hand, a pipeline can do too.

## How it works

```mermaid
flowchart LR
  vcs["Version control<br/>GitHub · GitLab · Bitbucket · Azure DevOps"]
  you["People and pipelines<br/>REST API · Go SDK · CLI"]
  subgraph platform["infraweave"]
    api["API server"]
    sched["Scheduler<br/>queues · cron · drift"]
  end
  pg[("PostgreSQL")]
  obj[("Object store<br/>S3 · Cloud Storage · Blob · filesystem")]
  kms["Key encryption key<br/>local · KMS · Key Vault · Vault"]
  subgraph pools["Worker pools, in your network"]
    docker["Docker launcher"]
    k8s["Kubernetes controller"]
  end
  clouds["Clouds and services<br/>AWS · Google Cloud · Azure · Vault · Kubernetes"]

  vcs -- signed webhooks --> api
  api -- commit checks --> vcs
  you --> api
  api --- pg
  sched --- pg
  api --- obj
  api --- kms
  pools -- poll for work, stream logs --> api
  pools -- OIDC token for a short-lived role --> clouds
```

- **One binary:** `infraweave` runs in one mode per role:
  - `serve`, the API;
  - `scheduler`, the queues, cron and drift;
  - `all`, both in one process for a small installation.
- **Stateless roles:** both scale out behind a load balancer. Rate limits and idempotency keys are shared through PostgreSQL.
- **Workers:** they make only outbound connections to the server. A pool can sit in a private network with nothing listening.
- **Operations:** liveness, startup and readiness probes, JSON logs and OpenTelemetry metrics are built in.

## Capabilities

| Area | What you get | Status |
|---|---|---|
| Stacks and runs | Tracked, proposed and task runs; triggers; run timers; approvals and stop requests; stack outputs | Available |
| Managed state | Each stack's Terraform state with versions, locks and rollback, or a backend the stack names | Available |
| Version control | GitHub (github.com and Enterprise Server), GitLab, Bitbucket Cloud, Bitbucket Data Center and Azure DevOps, with signed webhooks and commit checks | Available |
| Policies | Rego for login, Git push, initialization, plan, approval, trigger, notification, task and intent decisions, with sampling and simulation | Available |
| Scheduling and drift | Scheduled runs, tasks and deletions; drift detection and reconciliation; stack dependencies with output passing | Available |
| Identity and access | Organizations, accounts and spaces; roles and bindings; SSO through OIDC, SAML or GitHub OAuth; SCIM provisioning; MFA; API keys; an OAuth 2.1 server for MCP clients | Available |
| Secrets at rest | Envelope encryption under a local, AWS, Google Cloud, Azure or Vault key, with rotation and rewrap | Available |
| Worker pools | Private pools on Docker with `infraweave launcher`; the Kubernetes worker controller and [its Helm chart](deploy/helm/infraweave-workers/README.md); a public pool; signed-run admission | In progress |
| Cloud credentials | OIDC federation for AWS, Google Cloud, Azure, Vault and Kubernetes, with per-account subject templates and rotating signing keys | In progress |
| More infrastructure tools | Pulumi, AWS CloudFormation, Kubernetes and Ansible runs | In progress |
| Module and provider registry | Private Terraform modules and providers, with versions and GPG keys | Planned |
| Notifications and audit | Notification policies with an inbox, signed webhooks and pull request comments; live streams of run logs, run states and worker pool queues; Slack, Microsoft Teams and a full audit trail | In progress |
| Blueprints and templates | Self-service stack creation from approved patterns | Planned |
| Resources and search | Every managed resource across stacks, searchable, with scans | Planned |
| Flows | Visual, event-driven automation built on the same events as runs | Planned |
| AI assistance | Infra Assistant, run summaries, natural-language Intent and an MCP server, on the model provider you choose | Planned |
| Console | A web interface over the same public API | Planned |
| Terraform provider | Manage infraweave itself as code | Planned |
| Reference deployments | Packaged installs for Kubernetes and each major cloud | Planned |

[The feature catalogue](docs/implementation/tiers.md) lists every feature,
and [the implementation plan](docs/implementation/plan.md) says which phase
delivers it.

### Infrastructure-as-code tools

| Tool | Status |
|---|---|
| Terraform | Runs |
| OpenTofu | Runs |
| Terragrunt | Runs |
| Pulumi | Accepted as a stack's vendor by the API; runs planned |
| AWS CloudFormation | Accepted as a stack's vendor by the API; runs planned |
| Kubernetes | Accepted as a stack's vendor by the API; runs planned |
| Ansible | Accepted as a stack's vendor by the API; runs planned |

## Built to be trusted

A platform that applies changes to production has to be more reliable than
the changes it applies. Every pull request to infraweave proves the
following before it can merge:
- **The API matches its contract.** The served OpenAPI document is checked operation by operation against infraweave's capability reference, and every deliberate difference is recorded with its reason.
- **Real dependencies, not mocks.** Acceptance tests run against real PostgreSQL, object store emulators, Docker worker pools and a k3s cluster in containers. The five version control providers are exercised live every night a change could affect them.
- **Coverage is enforced:** at least 95% in total and 90% in every package, merged across every operating system and the acceptance runs.
- **FIPS-only runs.** The tests also run under `GODEBUG=fips140=only`, where any algorithm outside FIPS 140-3 fails the build.

[The definition of done](docs/implementation/definition-of-done.md) lists
every check, and [the testing docs](docs/testing/README.md) say what each
test proves and when it runs.

## Getting started

You need Docker, for PostgreSQL, and [Go](https://go.dev/dl/) at the version
`go.mod` names, to build the binary. A server image is published as
`ghcr.io/weaveplatform/infraweave` from the first release.

1. Start PostgreSQL:

   ```sh
   docker run -d --name infraweave-postgres -p 127.0.0.1:5432:5432 \
     -e POSTGRES_USER=infraweave -e POSTGRES_PASSWORD=infraweave \
     -e POSTGRES_DB=infraweave postgres:18
   ```

2. Build `infraweave` and generate a local key encryption key:

   ```sh
   go build -o bin/infraweave ./cmd/infraweave
   bin/infraweave secrets generate-kek kek.b64
   ```

3. Write `infraweave.yaml`:

   ```yaml
   server:
     public_url: http://localhost:8080
   database:
     url: postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable
   objectstore:
     driver: fs
     fs:
       root: ./objects
       url: http://localhost:8080
   secrets:
     kek:
       provider: local
       local:
         key_file: ./kek.b64
   ```

4. Run the API and the scheduler in one process, and check that it is ready:

   ```sh
   bin/infraweave all --config infraweave.yaml
   curl localhost:9090/readyz
   ```

The API listens on `:8080` under `/api/v1`, and the probes on `:9090`.
- **First organization:** add an operator key and follow [bootstrapping an installation](docs/implementation/configuration.md#bootstrapping-an-installation).
- **Every other setting:** [configuration](docs/implementation/configuration.md) gives each one's flag, environment variable and default.

## Clients

| Client | Where |
|---|---|
| The REST API | [`api/api.openapi.yaml`](api/api.openapi.yaml), served under `/api/v1`; the operator API, [`api/operator.openapi.yaml`](api/operator.openapi.yaml), under `/operator/v1` |
| Go SDK | [`pkg/sdk`](pkg/sdk): bearer tokens, idempotency keys, retries, pagination and a typed error per problem |
| CLI | `infraweavectl`, built from [`cmd/infraweavectl`](cmd/infraweavectl) |

## Documentation

| Topic | Where |
|---|---|
| Where to start in the docs | [`docs/README.md`](docs/README.md) |
| Vocabulary | [`GLOSSARY.md`](GLOSSARY.md) |
| Why it is built the way it is | [Decision records](docs/research/decisions/README.md) |
| What is built, and what is next | [The implementation plan](docs/implementation/plan.md) and the [feature catalogue](docs/implementation/tiers.md) |
| Configuration | [`docs/implementation/configuration.md`](docs/implementation/configuration.md) |
| Repository layout | [`docs/implementation/repo-layout.md`](docs/implementation/repo-layout.md) |
| How it is tested | [`docs/testing/`](docs/testing/README.md) |

## Development

`make help` lists every target. The ones used most:

| Target | What |
|---|---|
| `make test` | Every unit test, with the race detector and coverage, replaying unchanged packages from Go's test cache |
| `make accept` | The acceptance features a change selects, against real dependencies in Docker |
| `make lint` | golangci-lint, the only Go linter |
| `make generate` | Bundles the OpenAPI fragments and regenerates the servers and clients |
| `make gate` | Everything a pull request can run, in full and uncached |

Pull requests must pass the quality gate described under
[Built to be trusted](#built-to-be-trusted).
- **Commits and pull request titles** follow [Conventional Commits](https://www.conventionalcommits.org), from which release-please writes the changelog.
- **Pull requests** merge by squash.

## Licence

infraweave is released under the [MIT License](LICENSE).

The committed API references include third-party MIT-licensed material; see
`api/reference/spacelift/NOTICE` and `api/reference/spacelift-flows/NOTICE`.
