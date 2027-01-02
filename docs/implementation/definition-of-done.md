# Definition of done

Every pull request passes the gate below, and every phase of the
[implementation plan](plan.md) meets the phase rules before its Build status
row reads Done. The checks are the repository's `make gate` targets and the CI
jobs in `.github/workflows/`; the test rules are
[decision 0016](../research/decisions/0016-testing-and-acceptance.md)'s, and the
package rules are [repo-layout.md](repo-layout.md)'s. `make gate` runs, in
order: `docs-check`, `vet`, `lint`, `actionlint`, `lint-fixtures`,
`terraform-validate-cloud-roots`, `terraform-validate-hosted-vcs-providers`,
`terraform-test-deploy-modules`, `test`, `accept`, `verify-parity`, `verify-reference`, `verify-generate`,
`cover`, `vuln`, `build`, as a full run: the test cache off and the tests
shuffled. A pull request runs `make gate` locally before review. CI runs the
same checks as separate jobs in `quality-gate.yml`, each starting only when
the `plan` job's selection (`infraweave-lab plan`, described in
[docs/testing](../testing/README.md)) names something for it, and the
`Quality gate` job is the single required status check: it fails when a job it
needs failed or was cancelled, and passes a skipped job only when the plan
selected nothing for it.

Rows marked "From P18d", "From P24", "From P24b" or "From P24c" name the phase
that adds the check; until then the row is a rule reviewers apply by hand.

## Every pull request

| Gate | Check |
|---|---|
| Docs | `make docs-check` runs the repository-wide tests, `TestUnitRepository…` of `internal/devtools/docscheck`, in the `Docs check` job on every pull request: `TestUnitRepositoryDocs` (every relative link under `docs/` resolves, every `reference/NN-*.md` report has `Checked against`, `Research baseline` and `## Sources`, every decision has a valid `Status:` line, and the plan's phases carry `Decisions:`, `**Depends on:**`, `**Tasks**` and `**Exit criteria**`), the test names, the vocabulary and the Python allowlist. `make test` skips them |
| Vet | `make vet`: `go vet ./...`, run by each `go-unit-tests · os=<os>` job (`ubuntu-latest`, `macos-latest`, `windows-latest`) when every package runs |
| Lint | `make lint`: golangci-lint with `.golangci.yml` over the whole tree (`--new=false`), zero issues; the `Lint (blocking)` job pins the linter version from `.github/golangci-lint-version`. `gosec` runs inside it |
| Workflows | `make actionlint`: actionlint, at the version the Makefile pins, with shellcheck over every `run:` script, zero findings over `.github/workflows`; the `Lint (blocking)` job runs it |
| Layout | The tests of `internal/layout`, run by every change: the [import rules](repo-layout.md#import-rules) and the declared graph, the one [shape of a domain](repo-layout.md#the-shape-of-a-domain), no rule in a domain's root and no transaction in an adapter, and every package named in the layout guide |
| Determinism | forbidigo rejects `time.Sleep` in `_test.go` files and in the test code under `test/`; waiting goes through `deps.Eventually` or `testing/synctest` |
| Unit | `make test`: `go test -race -run '^TestUnit' -skip '^TestUnitRepository'` once per package, across every package, in the `go-unit-tests · os=<os>` jobs on `ubuntu-latest`, `macos-latest` and `windows-latest`, on Go's test cache restored from `main`, coverage written to `cover/unit`; a change no Go code is in runs only the packages that read a changed file, on `ubuntu-latest`; `make test ALL=1` and `make gate` add `-count=1 -shuffle=on` locally, and CI never shuffles ([D-AA](../research/decisions/0016-testing-and-acceptance.md)) |
| Test names | `TestUnitRepositoryTestNames`, in the docs check, fails on a top-level `Test` function that is none of `TestUnit…`, `TestAcc…` and `TestE2E…` |
| Acceptance | `make accept`: the godog features in `test/acceptance/features`, on `ubuntu-latest` only. With no argument it runs the parallel job partitions `infraweave-lab plan` selects, each whole, then `go-acceptance-packages`; `make accept PARALLEL_JOB_PARTITION=<name>` runs one parallel job partition, and `make accept ALL=1` every one. `TestAccFeatures` runs the built `cmd/infraweave` as a subprocess against containers started by testcontainers-go, with `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`; each parallel job partition writes coverage to `cover/accept-<name>`, and their `cucumber.json` reports join in `cover/accept`. CI runs one job per parallel job partition, listed under [Acceptance budget](#acceptance-budget) |
| Gherkin placement | `TestUnitEveryGherkinTagIsPlaced` fails when a gherkin feature scenario carries a tag that no group of `test/lab/hosting-environments/gherkin-placement.yaml` lists and its `nonPlacingTags` do not name |
| Contracts | A change to a storage or execution interface runs its contract tests: `sqltest`-backed store and domain tests, `queuetest`, `objectstoretest` (on RustFS, fake-gcs-server, Azurite and `fs`), `iactest` or `agenttest`, each from the phase that creates its interface |
| FIPS 140-3 | The `fips-only` job requires every FIPS job the plan selected to pass: `make test FIPS=1` in `go-unit-tests · fips=true`, and `go-acceptance-packages` and each parallel job partition in `local-machine · <capability profile> · fips=true` jobs, with the binary built with `GOFIPS140=certified` and every process run with `GODEBUG=fips140=only` ([0013](../research/decisions/0013-secrets-at-rest.md#fips-140-3)); a refused algorithm fails it like any other test. The plan selects the FIPS jobs only when a change touches `go.mod` or `go.sum`, a package that imports a cryptographic package, or the build flags ([0016](../research/decisions/0016-testing-and-acceptance.md) D-N); when it selects none, `fips-only` has no receipt to require and passes. It is required and is not merged into coverage. [fips-ci-budgets.md](fips-ci-budgets.md) lists the jobs |
| App contract | From P18d: `buf breaking` against the last release's `api/proto/flows/app/v1/` blocks any breaking change to the Flows app contract |
| Reference drift | `make verify-reference` (job `Spacelift reference up to date`): the committed Spacelift reference, `coverage.md`, report 29 and the GraphQL inventory register are exactly what the snapshots generate |
| Generated drift | `make verify-generate` (job `Generated code up to date`): bundling, oapi-codegen, stubgen and, from P24c, orval produce no diff in `api/*.openapi.yaml`, the generated servers, `pkg/client` or the console's generated client |
| Parity | `make verify-parity` (job `parity`, which runs when the plan selects everything, on the merged `cucumber.json` of every parallel job partition) decides served, served with divergence, superseded or missing for every reference operation, and fails on an unrecorded divergence or a served superseded operation |
| States | `specref parity --states --check` fails when a recorded state in [capabilities.json](../data/capabilities.json) claims more or less than the passing `@op:` gherkin feature scenarios show |
| Captures | `TestUnitCaptureRedaction` rejects credentials and non-`example.com` e-mail addresses in `test/fixtures/captures/`; `TestAccCaptures` replays every `expect.yaml` |
| Provider parity | From P24: `specref provider-parity` maps every Spacelift resource, data source and attribute through `api/reference/provider-parity.yaml`, and `TestAccProvider` applies, plans empty, imports and destroys each `test/terraform/<resource>/` configuration |
| CLI | From P24b: one `cli/<area>.feature` per capability row of [report 06](../research/reference/06-spacectl-and-clients.md), driving the built `infraweavectl` |
| TypeScript | From P24c: a console job runs `npm ci`, `tsc --strict`, ESLint with typescript-eslint's `strict` configuration, Vitest at 95% in total and 90% per directory (the generated client excluded) and the production build in `web/console/`; a console end-to-end job runs every Playwright journey against a real `infraweave all` built with `-cover`, and fails on a CSP violation, a request to another origin or an axe-core level AA violation ([0023](../research/decisions/0023-console.md)). golangci-lint stays the only Go linter |
| Coverage | `make cover` (job `Coverage gate (≥95% total, ≥90% per package)`) merges every `cover/*` directory with `go tool covdata` and enforces `.testcoverage.yml`: at least 95% in total and 90% per package, with `main`'s baseline |
| Vulnerabilities | `make vuln` (job `govulncheck`): govulncheck at the version pinned in `go.mod`'s tool block reports nothing reachable |
| Build | `make build` (job `Cross-compile`) cross-compiles every `cmd/*` binary for linux, darwin and windows on amd64 and arm64 with CGO disabled and `-trimpath` |
| Quality gate | The `Quality gate` job succeeds only when every job in its `needs` succeeded, or was skipped where the plan selected nothing for it; every required job, including each new parallel job partition's, joins its `needs` and, when it produces coverage, the coverage job's |
| PR title | A Conventional Commits title, checked by `pr-title-validation.yml`, so release-please derives the version and changelog |
| Dependencies | `dependency-review.yml` passes. Actions are pinned by commit SHA with the version in a comment; `go.mod` names the full patch Go release |
| Spec first | A served operation lands as a fragment change (`make scaffold`, then `make generate`) before its handler; the operation keeps the reference's `operationId`, method and path unless decision 0001's rename table renames it or a divergence is recorded |
| Served names | `TestUnitServedNames`, the rename-table test, fails when an operationId, schema, property, enum value, header, environment variable, policy input key or description of a served bundle contains "spacelift", or when a name of decision [0001](../research/decisions/0001-rest-first-spacelift-surface.md)'s rename table is served under its reference spelling |
| Divergences | Each difference from the reference is listed in the operation's `x-infraweave-divergence` and has a record in the [deviations register](../data/deviations.json) |
| Feature ownership | A new, moved or deferred feature keeps its kind, seeded tier and owning phase in its record of [features.json](../data/features.json), the catalogue's one source; `make verify-generate` fails when `internal/features/core/catalogue/catalogue.gen.go` or [tiers.md](tiers.md) is stale, and `TestUnitFeatureCatalogue` fails on an operation or gated property with no feature. Only evidenced supersession under [0021](../research/decisions/0021-capability-scope-and-supersession.md) removes one |
| Decisions | A behaviour change amends the decision record it rests on in place, and the research page it contradicts, in the same pull request; a new choice gets a new numbered decision |

## Every phase

A phase is complete when:

1. Every task in its section of [plan.md](plan.md) is merged, each through a
   pull request that passed the gate above.
2. Its exit criteria hold, and the phase's last pull request links the
   evidence: test names, feature files and the CI run.
3. Every operation the phase claims as implemented meets decision 0016's
   evidence rule: it is served in `api/api.openapi.yaml` (or its spec), it
   answers something other than 501, and at least three passing gherkin feature scenarios name
   it with `@op:<operationId>`: one success path (`@case:success`), one 403
   denial under
   [0007](../research/decisions/0007-authorization-spaces-and-roles.md)
   (`@case:denial`), and one failure path (`@case:failure`). A Terraform
   resource or data source is implemented only when the operations it calls
   are and its provider gherkin feature scenario, tagged `@provider:<record id>`, passes.
4. The parity report shrinks by the operations the phase serves, and no
   operation it serves is reported missing.
5. Report 26's recorded states change only through the state check, never by hand
   ahead of the tests.
6. Its acceptance features live in `test/acceptance/features/<area>/<topic>.feature`
   and pass in CI with no gherkin feature scenario skipped.
7. Where an exit depends on a capture of report 30, the capture is checked in
   under `test/fixtures/captures/<behavior>/` and replays; until then the gherkin feature scenario
   names the decision record it tests against, and the phase notes the open
   capture in its Build status row.
8. Its decision records still describe the code; a change of design amends
   the record in place.
9. Build status in [plan.md](plan.md) matches the GitHub issues: the phase's
   epic and every child issue are closed.

Rules that apply to every change in every phase:

- **Migrations** follow [0005](../research/decisions/0005-persistence-postgresql.md#migrations):
  forward only, `NNNNN_snake_case.sql`, gap-free per domain stream, expand
  before contract across releases, large backfills as queue jobs, never in a
  migration. While no installation has data to keep, a change edits the table's `CREATE TABLE` in place,
  with no `ALTER TABLE`, and citations sit only on `-- ref:` lines.
- **Account isolation**: every operation that reads or writes an
  account's data has a gherkin feature scenario in which a credential of another account
  of the same organization finds nothing, and organization admins and
  organization keys reach only the `Organization` tag
  ([0007](../research/decisions/0007-authorization-spaces-and-roles.md)).
- **Errors** are RFC 9457 problems with the slugs of
  [0003](../research/decisions/0003-api-conventions.md) and
  [0022](../research/decisions/0022-api-errors-and-update-semantics.md).
- **Secrets** are sealed through `internal/platform/crypt`
  ([0013](../research/decisions/0013-secrets-at-rest.md)); run logs pass
  through `internal/platform/mask`; nothing logs a credential.
- **Configuration** is strict YAML decoded with `UnmarshalExact`, with flag >
  environment > file precedence; only setting flags are bound.
- **HTTP**, including every test server that models an external API, uses chi.
- **Builds** run with `GOWORK=off`.
- **Comments** state what the code does and why, in the present tense, with no
  change history; history belongs in commit messages. A comment stands on its
  own: a decision, report or register record it rests on is cited only on a
  `ref:` line of its own (`// ref: decision 0007`, `-- ref:`, `# ref:`), never
  inline, and never in a served API description. `make docs-check` enforces
  it.
- **Commits and pull request titles** follow Conventional Commits.

## Coverage rules

- 95% in total and 90% per package are floors, measured on the merge of the
  unit runs on all three operating systems and every parallel job partition.
  `.testcoverage.yml` sets them, `make cover` enforces them, and the coverage
  job blocks the merge.
- Acceptance coverage counts: the harness builds `cmd/infraweave` with
  `-cover -covermode=atomic` and runs every process mode and the runner with `GOCOVERDIR` set, so
  `serve`, `scheduler`, `launcher` and `runner` contribute.
- Exclusions are exactly `cmd/`, `tools/`, generated server code and
  `pkg/client/`; after [P1b](plan.md#p1b-domain-layout) the
  generated paths are `internal/platform/gen/` and `internal/agent/wire/`.
  `pkg/sdk` and `pkg/flows/appsdk` are hand-written and covered. Adding an
  exclusion needs an amendment to decision 0016.
- The console's TypeScript coverage has its own thresholds (95% in total,
  90% per directory) in the `console` job; its Playwright journeys run the
  Go binary with `-cover` and add to the merged Go profile.
- Unreachable defensive branches are removed, not excluded.
- Code that needs PostgreSQL or object storage keeps its decisions in plain
  functions with unit tests; its queries are covered by `TestAcc` store,
  domain and contract tests on ubuntu, which the merge counts. SQL is never
  mocked.
- Thin `api/` packages and domain roots
  ([0004](../research/decisions/0004-repository-architecture.md#constraints))
  keep their constructors and validation in the package, so each has
  behaviour to test; roots are covered by their domain tests.
- A new package aims for 95% on its own.


## Acceptance budget

Acceptance runs on `ubuntu-latest` only: the macOS runners have no Docker
daemon and the Windows runners cannot run Linux containers. It runs as the
parallel job partitions of
`test/lab/hosting-environments/gherkin-placement.yaml`, each the equivalent of
`make accept PARALLEL_JOB_PARTITION=<name>` (`infraweave-lab run
--hosting-environment local-machine --capability-profile
product-feature-acceptance --parallel-job-partition <name>`) with
`INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, in a job named
`local-machine · product-feature-acceptance · parallel-job-partition=<name>`
with a 75-minute timeout (`JobBudget` in `internal/devtools/lab/matrix.go`).
`local-machine · go-acceptance-packages` runs every `TestAcc` test beside the
code except `TestAccFeatures`. The `parity` job merges the `cucumber.json` of every
parallel job partition. The parallel job partitions, in placement order:

| Parallel job partition | Tags it places |
|---|---|
| `terraform-plans` | `@terraform-plans` |
| `terraform-vcs` | `@terraform-vcs` |
| `terraform` | `@terraform` |
| `run-credentials` | `@run-credentials` |
| `runs` | `@docker`, `@tofu`, `@terragrunt`, `@kubernetes`, `@flows-agent` |
| `integrations` | `@vcs`, `@github`, `@gitlab`, `@bitbucket-cloud`, `@bitbucket-data-center`, `@azure-devops`, `@ai` |
| `identity` | `@identity` |
| `core` | `@postgres`, `@objectstore`, `@oidc`, `@saml`, `@vault`, and every gherkin feature scenario no group lists |

`infraweave-lab matrix` prints the jobs and their timeouts. The other jobs
that run tests or gate them, from `.github/workflows/`:

| Job | Runs | Timeout |
|---|---|---|
| `local-machine · product-feature-acceptance · parallel-job-partition=<name>` | one parallel job partition of the table above, in `quality-gate.yml` | 75 min |
| `local-machine · go-acceptance-packages` | every `TestAcc` test but `TestAccFeatures`, on Go's test cache | 75 min |
| `local-machine · policy-workflows`, `local-machine · kubernetes-worker-execution` | each capability profile, when the plan selects it | 30 min |
| `local-machine · deployed-server-journeys` | the journeys against a deployed server, when the plan selects them | 40 min |
| `parity` | `make verify-parity` and the state check | 5 min |
| `go-unit-tests · fips=true`, `local-machine · <capability profile> · fips=true`, `fips-only` | the certified FIPS jobs, listed in [fips-ci-budgets.md](fips-ci-budgets.md) | 40, 75 and 10 min |
| `Coverage gate (≥95% total, ≥90% per package)` | `make cover` over the unit, `product-feature-acceptance`, `go-acceptance-packages`, `local-machine-capability-profile` and `deployed-server-journeys` coverage, but not the FIPS jobs' | 20 min |

Three workflows run what pull requests never run, on `main`, none of them
required and each opening an issue, or commenting on the open one, when it
fails:

| Job | Runs | Timeout |
|---|---|---|
| `local-machine · product-feature-acceptance · postgres=next · parallel-job-partition=core`, `local-machine · product-feature-acceptance · postgres=next · parallel-job-partition=identity`, `local-machine · go-acceptance-packages · postgres=next` (`nightly.yml`) | each night at 03:41 UTC, only when the store packages, their dependents or `test/deps/images.go` changed since the last pass: `make accept PARALLEL_JOB_PARTITION=core`, `make accept PARALLEL_JOB_PARTITION=identity` and `make accept-go-packages` with `INFRAWEAVE_POSTGRES=next`, the next PostgreSQL major or its beta or release candidate. Their coverage is not merged | 75 min |
| `local-machine · product-feature-acceptance · stress=true · parallel-job-partition=<parallel job partition>` (`nightly.yml`) | each Saturday at 05:17 UTC, only when the gherkin feature scenarios of `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials` and `runs` changed since the last pass: `make accept-stress`, with signed uploads refused, a slow object store and capped run containers | 90 min |
| `local-machine · vcs-provider-integration · version-control-provider=<provider>` (`vcs-provider-integration.yml`) | each night at 03:43 UTC, only when what the capability profile covers changed since the last pass, for `github`, `gitlab`, `bitbucket-cloud`, `azure-devops` and `bitbucket-data-center`, against each provider's real service; Bitbucket Data Center runs only with its licence and is reported skipped without one | 75 min |
| `local-machine · chat-service-integration · chat-service=<service>` (`chat-service-integration.yml`) | each night at 02:11 UTC, for each chat service whose inputs changed since its last pass: the `@chat-service-integration` gherkin feature scenarios post to a channel of the real service through `TestE2EFeatures`, read it back and remove what they left. Without a licence for Teams its run is skipped | 45 min |
| `aws · object-storage-drivers`, `gcp · object-storage-drivers`, `azure · object-storage-drivers` (`cloud-hosting-environments.yml`) | each Monday at 04:17 UTC, only for the hosting environments whose capability profile file's inputs changed since the last pass: `infraweave-lab run --hosting-environment <cloud> --capability-profile object-storage-drivers`, `objectstoretest` against Amazon S3, Azure Blob Storage and Google Cloud Storage as the writer identity and then the deleter, each signed in through OIDC federation | 30 min |
| `local-machine · go-acceptance-packages · vendors=upstream` (`vendors-upstream.yml`) | each night at 04:41 UTC, only when a release index or its reader changed since the last pass: `indextest` against HashiCorp's, OpenTofu's and Terragrunt's real release indexes, which pull requests run against fixtures recorded from them by `make vendors-fixtures` | 15 min |

- **Placement.** A gherkin feature scenario runs in the first group of
  `gherkin-placement.yaml` that lists one of its tags, so it runs once. The
  capability profile groups (`vcs-provider-integration`,
  `chat-service-integration`,
  `kubernetes-worker-execution`, `cross-cloud-workers`,
  `scim-protocol-compliance`) come first, and every parallel job partition
  excludes their gherkin feature scenarios; the parallel job partitions follow in
  the order of the table above, and `core` takes what no group lists.
- **Over budget.** A parallel job partition that approaches its timeout splits
  by tag into two required jobs. Gherkin feature scenarios are never dropped,
  skipped or moved to a scheduled job to fit.
- **Isolation.** Each gherkin feature scenario gets a fresh database copied
  from a migrated template (`CREATE DATABASE … TEMPLATE iw_template`), a fresh
  bucket prefix and its own `infraweave all` on a free port; containers are
  shared within a test binary, and gherkin feature scenarios run concurrently
  up to `GOMAXPROCS`. A gherkin feature scenario that needs a shared row is
  wrong, not slow.
- **Real runs.** `@terraform` and `@tofu` gherkin feature scenarios use
  `terraform_data` and other built-ins, or a checksummed filesystem mirror, so
  no run downloads from the network. Every image is pinned by digest in
  `test/deps/images.go`.
- **Docker.** Locally, without a reachable Docker daemon, the harness skips
  every gherkin feature scenario with a dependency tag other than `@oidc` and
  `@ai` and prints what it skipped. CI sets `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`,
  which fails the run on an unreachable daemon or any skipped
  gherkin feature scenario.
- **Flaky tests.** A test that fails intermittently is quarantined only with a
  tracking issue and a `@quarantine` tag; the gate still runs and reports it,
  and its coverage is not waived.
- **Evidence.** A failing gherkin feature scenario writes the server and
  launcher logs and the database dump under `test/acceptance/out`, uploaded as
  the job's `evidence-…` CI artifact.
- **Scheduled jobs.** Nothing reruns unchanged code on a schedule
  ([0016](../research/decisions/0016-testing-and-acceptance.md) D-P): a newer
  PostgreSQL release, a hosted version control provider or a cloud object
  store that breaks a gherkin feature scenario opens an issue rather than
  blocking merges.
