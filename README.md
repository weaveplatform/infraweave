# infraweave

[![main](https://img.shields.io/github/actions/workflow/status/weaveplatform/infraweave/selection-maps.yml?branch=main&label=main&logo=github)](https://github.com/weaveplatform/infraweave/actions/workflows/selection-maps.yml?query=branch%3Amain)
[![Release](https://img.shields.io/github/v/release/weaveplatform/infraweave?include_prereleases&sort=semver)](https://github.com/weaveplatform/infraweave/releases)
[![Go Version](https://img.shields.io/github/go-mod/go-version/weaveplatform/infraweave?logo=go)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/weaveplatform/infraweave/pkg/sdk.svg)](https://pkg.go.dev/github.com/weaveplatform/infraweave/pkg/sdk)
[![License](https://img.shields.io/github/license/weaveplatform/infraweave)](LICENSE)
[![OpenAPI](https://img.shields.io/badge/OpenAPI-3.0.3-6BA539?logo=openapiinitiative&logoColor=white)](api/api.openapi.yaml)
[![FIPS 140-3](https://img.shields.io/badge/FIPS%20140--3-certified%20Go%20module-0A66C2)](docs/research/decisions/0013-secrets-at-rest.md#fips-140-3)

infraweave is a containerised self-hosted platform for running infrastructure and configuration as code, as a
team. Stacks plan and apply from your repositories, policies decide what may
run and who may approve it, runs borrow cloud credentials without a stored
key, and worker pools execute the work next to the infrastructure it
changes. Everything it does is an operation of one REST API described by
OpenAPI 3, so a script, a pipeline, the Go SDK and the `infraweavectl` CLI
all drive it the same way.

> [!NOTE]
> infraweave has not published its first release yet. The API and the
> configuration may still change between commits on `main`; follow
> [the build status](docs/implementation/plan.md#build-status) for what each
> phase delivers.

## Overview

infraweave brings the capabilities of [Spacelift](https://spacelift.io)
(stacks, runs, policies, contexts, drift detection and worker pools) to an
installation you run yourself, on PostgreSQL and the object store you
already have. Where Spacelift exposes GraphQL, infraweave serves REST: every
one of Spacelift's GraphQL root fields is mapped to a REST route in a
machine-checked reference, and infraweave's own API is measured against that
reference on every pull request, so capability parity is something the build
proves rather than claims
([decision 0001](docs/research/decisions/0001-rest-first-spacelift-surface.md)).

## Use cases

- **Infrastructure changes through pull requests**
  Each push to a tracked branch plans the stack and reports the change on the
  commit; merging applies it. Every run keeps its plan, its log and who
  approved it.

- **Guardrails as code**
  Policies written in Rego decide who signs in, which pushes trigger runs,
  whether a plan may apply, who must approve it and where notifications go,
  and each decision is recorded with its inputs.

- **Short-lived cloud credentials**
  The installation is an OIDC identity provider. AWS, Google Cloud, Azure,
  Vault and Kubernetes trust it directly, so runs assume roles without a
  long-lived key in a variable.

- **Drift detection**
  Scheduled proposed runs compare live infrastructure with its code and
  surface the difference, or reconcile it, before someone else trips over it.

- **Runs where your infrastructure lives**
  Private worker pools run inside your network, on Docker hosts or on
  Kubernetes, so a run reaches private endpoints without opening them to the
  internet.

- **Self-service for platform teams**
  Spaces, roles and contexts let a platform team publish shared
  configuration and delegate stacks to other teams without handing out
  administrator rights.

## Key features

- **Stacks and runs**: tracked, proposed and task runs; triggers and stack
  dependencies; run timers, approvals and stop requests; stack outputs.
- **Managed state**: infraweave keeps each stack's Terraform state, with its
  versions, locks and rollback, or the stack names its own state backend.
- **Version control**: GitHub (one GitHub App per account, on github.com or
  GitHub Enterprise Server), GitLab, Bitbucket Cloud, Bitbucket Data Center
  and Azure DevOps, with signed webhooks and commit checks.
- **Policies**: Rego policies for login, Git push, initialization, plan,
  approval, trigger, notification, task and intent decisions.
- **Identity and access**: organizations, accounts and spaces; roles and
  bindings; SSO through OIDC, SAML or GitHub OAuth; SCIM provisioning; MFA;
  API keys with a secret or an OIDC token; a built-in OAuth 2.1 server for
  MCP clients.
- **Worker pools**: a public pool, and private pools run by
  `infraweave launcher` on Docker or by the Kubernetes worker controller and
  [its Helm chart](deploy/helm/infraweave-workers/README.md).
- **Secrets at rest**: every secret sealed under a data key wrapped by a key
  encryption key held locally, in AWS KMS, Google Cloud KMS, Azure Key Vault
  or Vault Transit, with rotation and rewrap built in.
- **Storage you already run**: PostgreSQL 18 or newer, and Amazon S3, Google
  Cloud Storage, Azure Blob Storage or a shared filesystem for objects.
- **FIPS 140-3**: release binaries and images are built with the certified
  Go Cryptographic Module, and the tests also run with
  `GODEBUG=fips140=only`, where an algorithm the mode refuses fails.
- **Operations**: one binary with a mode per role (`serve`, `scheduler`,
  `all`), liveness, startup and readiness probes, JSON logs, OpenTelemetry
  metrics, and per-caller rate limits and idempotency keys shared by every
  replica.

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

The API listens on `:8080` under `/api/v1` and the probes on `:9090`. To
create the first organization, add an operator key and follow
[bootstrapping an installation](docs/implementation/configuration.md#bootstrapping-an-installation);
every other setting, with its flag, environment variable and default, is in
[configuration](docs/implementation/configuration.md).

## Clients

| Client | Where |
|---|---|
| The REST API | [`api/api.openapi.yaml`](api/api.openapi.yaml), served under `/api/v1`; the operator API, [`api/operator.openapi.yaml`](api/operator.openapi.yaml), under `/operator/v1` |
| Go SDK | [`pkg/sdk`](pkg/sdk): bearer tokens, idempotency keys, retries, pagination and a typed error per problem |
| CLI | `infraweavectl`, built from [`cmd/infraweavectl`](cmd/infraweavectl) |
| Spacelift reference | [`api/reference/spacelift/`](api/reference/spacelift/coverage.md): every Spacelift GraphQL root field as a REST route |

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

Pull requests must pass the quality gate: lint, unit and acceptance tests,
API parity, at least 95% coverage in total and 90% per package, and, when
a change can affect it, the FIPS-only runs. [The definition of done](docs/implementation/definition-of-done.md)
lists every check, and [the testing docs](docs/testing/README.md) say what
each test proves and when it runs. Commit messages and pull request titles
follow [Conventional Commits](https://www.conventionalcommits.org), from which
release-please writes the changelog, and pull requests merge by squash.

## Licence

infraweave is released under the [MIT License](LICENSE).

The committed Spacelift references include material from MIT-licensed
Spacelift repositories; see `api/reference/spacelift/NOTICE` and
`api/reference/spacelift-flows/NOTICE`.
