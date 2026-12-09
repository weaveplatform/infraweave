# Definition of done

Every pull request passes the gate below, and every phase of the
[implementation plan](plan.md) meets the phase rules before its Build status
row reads Done. The checks are the repository's `make gate` targets and the CI
jobs in `.github/workflows/`; the test rules are
[decision 0016](../research/decisions/0016-testing-and-acceptance.md)'s, and the
package rules are [repo-layout.md](repo-layout.md)'s. `make gate` runs, in
order: `docs-check`, `vet`, `lint`, `actionlint`, `lint-fixtures`, `terraform-validate-cloud-roots`,
`terraform-validate-hosted-vcs-providers`, `test`, `accept`,
`verify-parity`, `verify-reference`, `verify-generate`, `cover`, `vuln`,
`build`. A pull request runs `make gate`
locally before review; CI runs the same targets as separate jobs, and the
`Quality gate` job is the single required status check.

Rows marked "From P1b", "From P1c", "From P2", "From P2b", "From P18d",
"From P24", "From P24b" or "From P24c" name the phase that adds the check;
until then the row is a rule reviewers apply by hand.

## Every pull request

| Gate | Check |
|---|---|
| Docs | `make docs-check` runs `TestUnitDocs` in the docs check package: every relative link under `docs/` resolves, every `reference/NN-*.md` report has `Checked against`, `Research baseline` and `## Sources`, every decision has a valid `Status:` line, and the plan's phases carry `Decisions:`, `**Depends on:**`, `**Tasks**` and `**Exit criteria**`. It also runs inside `make test` on all three operating systems |
| Vet | `make vet`: `go vet ./...`, run by the `unit` job on each operating system |
| Lint | `make lint`: golangci-lint with `.golangci.yml` over the whole tree (`--new=false`), zero issues; the `lint` job pins the linter version from `.github/golangci-lint-version`. `gosec` runs inside it |
| Workflows | `make actionlint`: actionlint, at the version the Makefile pins, with shellcheck over every `run:` script, zero findings over `.github/workflows`; the `lint` job runs it |
| Import boundaries | From P1b: depguard in `.golangci.yml` with the rules in [repo-layout.md](repo-layout.md#depguard-rules); a forbidden import fails `make lint` |
| Determinism | From P1b: forbidigo rejects `time.Sleep` in `_test.go` files and in the test code under `test/`; waiting goes through `deps.Eventually` or `testing/synctest` |
| Unit | `make test`: unit tests with `-race` on `ubuntu-latest`, `macos-latest` and `windows-latest`, on Go's test cache restored from `main`, coverage written to `cover/unit`; `make test ALL=1` and `make gate` add `-count=1 -shuffle=on` locally, and CI never shuffles ([D-AA](../research/decisions/0016-testing-and-acceptance.md)). From P1c, it selects `-run '^TestUnit'` across every package |
| Test names | From P1c: `TestUnitTestNames` fails on a top-level `Test` function that is neither `TestUnit…` nor `TestAcc…` |
| Acceptance | `make accept`: the godog features in `test/acceptance/features` on `ubuntu-latest`, coverage written to `cover/accept`. From P1c, `TestAccFeatures` runs the built `cmd/infraweave` as a subprocess against containers started by testcontainers-go, with `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, split into one `local-machine · product-feature-acceptance · parallel-job-partition=<partition>` job per parallel job partition |
| Gherkin placement | From P1c: `TestUnitEveryGherkinTagIsPlaced` fails when a scenario carries a tag no placement group lists |
| Contracts | A change to a storage or execution interface runs its contract suite: `sqltest`-backed store and domain tests, `queuetest`, `objectstoretest` (on RustFS, fake-gcs-server, Azurite and `fs`), `iactest` or `agenttest`, each from the phase that creates its interface |
| FIPS 140-3 | From P2b: the `fips-only` job runs `make test` and every acceptance partition with the binary built with `GOFIPS140=certified` and every process run with `GODEBUG=fips140=only` ([0013](../research/decisions/0013-secrets-at-rest.md#fips-140-3)); a refused algorithm fails it like any other test. It is required and is not merged into coverage |
| App contract | From P18d: `buf breaking` against the last release's `api/proto/flows/app/v1/` blocks any breaking change to the Flows app contract |
| Reference drift | `make verify-reference` (CI job `reference`): the committed Spacelift reference, `coverage.md`, report 29 and the GraphQL inventory register are exactly what the snapshots generate |
| Generated drift | `make verify-generate` (CI job `generated`): bundling, oapi-codegen, stubgen and, from P24c, orval produce no diff in `api/*.openapi.yaml`, the generated servers, `pkg/client` or the console's generated client |
| Parity | From P1c: `make verify-parity` (CI job `parity`) decides served, served with divergence, superseded or missing for every reference operation, and fails on an unrecorded divergence or a served superseded operation |
| States | From P1c: `specref parity --states --check` fails when a recorded state in [capabilities.json](../data/capabilities.json) claims more or less than the passing `@op:` scenarios show |
| Captures | From P1c: `TestUnitCaptureRedaction` rejects credentials and non-`example.com` e-mail addresses in `test/fixtures/captures/`; `TestAccCaptures` replays every `expect.yaml` |
| Provider parity | From P24: `specref provider-parity` maps every Spacelift resource, data source and attribute through `api/reference/provider-parity.yaml`, and `TestAccProvider` applies, plans empty, imports and destroys each `test/terraform/<resource>/` configuration |
| CLI | From P24b: one `cli/<area>.feature` per capability row of [report 06](../research/reference/06-spacectl-and-clients.md), driving the built `infraweavectl` |
| TypeScript | From P24c: the `console` job runs `npm ci`, `tsc --strict`, ESLint with typescript-eslint's `strict` configuration, Vitest at 95% in total and 90% per directory (the generated client excluded) and the production build in `web/console/`; the `console-e2e` job runs every Playwright journey against a real `infraweave all` built with `-cover`, and fails on a CSP violation, a request to another origin or an axe-core level AA violation ([0023](../research/decisions/0023-console.md)). golangci-lint stays the only Go linter |
| Coverage | `make cover` (CI job `coverage`) merges every `cover/*` directory with `go tool covdata` and enforces `.testcoverage.yml`: at least 95% in total and 90% per package |
| Vulnerabilities | `make vuln`: govulncheck at the version pinned in `go.mod`'s tool block reports nothing reachable |
| Build | `make build` cross-compiles every `cmd/*` binary for linux, darwin and windows on amd64 and arm64 with CGO disabled and `-trimpath` |
| Quality gate | The `Quality gate` job succeeds only when every job in its `needs` succeeded; every required job, including each new acceptance partition, joins its `needs` and, when it produces coverage, the `coverage` job's |
| PR title | A Conventional Commits title, checked by `pr-title-validation.yml`, so release-please derives the version and changelog |
| Dependencies | `dependency-review.yml` passes. Actions are pinned by commit SHA with the version in a comment; `go.mod` names the full patch Go release |
| Spec first | A served operation lands as a fragment change (`make scaffold`, then `make generate`) before its handler; the operation keeps the reference's `operationId`, method and path unless decision 0001's rename table renames it or a divergence is recorded |
| Served names | From P1c: `TestUnitServedNames`, the rename-table test, fails when an operationId, schema, property, enum value, header, environment variable, policy input key or description of a served bundle contains "spacelift", or when a name of decision [0001](../research/decisions/0001-rest-first-spacelift-surface.md)'s rename table is served under its reference spelling |
| Divergences | Each difference from the reference is listed in the operation's `x-infraweave-divergence` and has a record in the [deviations register](../data/deviations.json) |
| Feature ownership | A new, moved or deferred feature keeps its kind, seeded tier and owning phase in its record of [features.json](../data/features.json), the catalogue's one source; `make verify-generate` fails when `internal/features/catalogue.gen.go` or [tiers.md](tiers.md) is stale, and from P3b `TestUnitFeatureCatalogue` fails on an operation or gated property with no feature. Only evidenced supersession under [0021](../research/decisions/0021-capability-scope-and-supersession.md) removes one |
| Decisions | A behaviour change amends the decision record it rests on in place, and the research page it contradicts, in the same pull request; a new choice gets a new numbered decision |

## Every phase

A phase is complete when:

1. Every task in its section of [plan.md](plan.md) is merged, each through a
   pull request that passed the gate above.
2. Its exit criteria hold, and the phase's last pull request links the
   evidence: test names, feature files and the CI run.
3. Every operation the phase claims as implemented meets decision 0016's
   evidence rule: it is served in `api/api.openapi.yaml` (or its spec), it
   answers something other than 501, and at least three passing scenarios name
   it with `@op:<operationId>`: one success path (`@case:success`), one 403
   denial under
   [0007](../research/decisions/0007-authorization-spaces-and-roles.md)
   (`@case:denial`), and one failure path (`@case:failure`). A Terraform
   resource or data source is implemented only when the operations it calls
   are and its provider scenario, tagged `@provider:<record id>`, passes.
4. The parity report shrinks by the operations the phase serves, and no
   operation it serves is reported missing.
5. Report 26's state cells change only through the state check, never by hand
   ahead of the tests.
6. Its acceptance features live in `test/acceptance/features/<area>/<topic>.feature`
   and pass in CI with no scenario skipped.
7. Where an exit depends on a capture of report 30, the capture is checked in
   under `test/fixtures/captures/<behavior>/` and replays; until then the scenario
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
  migration. Until v0.1.0 a change edits the table's `CREATE TABLE` in place,
  with no `ALTER TABLE`, and citations sit only on `-- ref:` lines.
- **Account isolation**: from P3, every operation that reads or writes an
  account's data has a scenario in which a credential of another account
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
  unit runs on all three operating systems and every acceptance partition.
  `.testcoverage.yml` sets them, `make cover` enforces them, and the coverage
  job blocks the merge.
- Acceptance coverage counts: the harness builds `cmd/infraweave` with
  `-cover -covermode=atomic` and runs every process mode and the runner with `GOCOVERDIR` set, so
  `serve`, `scheduler`, `launcher` and `runner` contribute.
- Exclusions are exactly `cmd/`, `tools/`, generated server code and
  `pkg/client/`; after [P1b](plan.md#p1b-domain-layout-and-depguard) the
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
- Thin `api/` and `assembly/` packages
  ([0004](../research/decisions/0004-repository-architecture.md#constraints))
  keep their constructors and validation in the package, so each has
  behaviour to test; `assembly/` packages are covered by `assembly_test.go`.
- A new package aims for 95% on its own.

## Acceptance budget

Acceptance runs on `ubuntu-latest` only: the macOS runners have no Docker
daemon and the Windows runners cannot run Linux containers. It runs in the
partitions of decision 0016, each `make accept PARALLEL_JOB_PARTITION=<partition>` with
`INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, in a job named
`local-machine · product-feature-acceptance · parallel-job-partition=<partition>`;
`local-machine · go-acceptance-packages` runs the `TestAcc` suites beside
the code. The `parity` job merges every partition's `cucumber.json`.
Later phases add the jobs their rows name:

| Job | Runs | Timeout |
|---|---|---|
| `parallel-job-partition=core` | untagged, `@postgres`, `@objectstore`, `@oidc`, `@vault` | 20 min |
| `parallel-job-partition=runs` | `@terraform`, `@tofu`, `@kubernetes`, `@flows-agent` | 30 min |
| `parallel-job-partition=integrations` | `@vcs`, `@ai` | 20 min |
| `provider-parity` | `specref provider-parity` and `TestAccProvider` | 30 min |
| `parity` | `make verify-parity` and the state check | 5 min |
| `fips-only` (from P2b) | `make test` and every acceptance partition under `GOFIPS140=certified` and `GODEBUG=fips140=only` | 45 min |
| `console-e2e` (from P24c) | the Playwright journeys against a real `infraweave all` | 30 min |
| `coverage` | `make cover` over every job above except `fips-only` | 10 min |
| `postgres-next` (from P2, not required) | `make accept PARALLEL_JOB_PARTITION=core` with `INFRAWEAVE_POSTGRES=next`: the `sqltest` suites and the `core` parallel job partition on the next PostgreSQL major, its beta or release candidate, with the version it ran in the job summary; `queuetest` from P2c. `gate` does not need it and its coverage is not merged | 20 min |
| `nightly` (`nightly.yml`, scheduled, not required) | every partition on `main`, on the newest Terraform and OpenTofu releases once `@terraform` and `@tofu` exist; a failure opens an issue, or comments on the open one | 60 min |
| `objectstore-cloud` (from P2b, scheduled nightly, not required) | `objectstoretest` against Amazon S3, Google Cloud Storage and Azure Blob Storage through OIDC federation, in buckets with a one-day lifecycle rule; a failure opens or updates an issue | 20 min |
| `vendors-upstream` (from P5, scheduled nightly, not required) | `indextest` against HashiCorp's and OpenTofu's real release indexes, which pull requests run against fixtures recorded from them by `make vendors-fixtures`; a failure opens or updates an issue | 15 min |

- **Placement.** A scenario runs in the first of the `runs`,
  `integrations` and `core` parallel job partitions that lists one of its
  tags, so it runs once.
- **Over budget.** A partition that approaches its timeout splits by tag into
  two required jobs. Scenarios are never dropped, skipped or moved to
  `nightly` to fit.
- **Isolation.** Each scenario gets a fresh database copied from a migrated
  template (`CREATE DATABASE … TEMPLATE iw_template`), a fresh bucket prefix
  and its own `infraweave all` on a free port; containers are shared within a
  test binary, and scenarios run concurrently up to `GOMAXPROCS`. A scenario
  that needs a shared row is wrong, not slow.
- **Real runs.** `@terraform` and `@tofu` scenarios use `terraform_data` and
  other built-ins, or a checksummed filesystem mirror, so no run downloads
  from the network. Every image is pinned by digest in
  `test/deps/images.go`.
- **Docker.** Locally, without a reachable Docker daemon, the harness skips
  every scenario with a dependency tag other than `@oidc` and `@ai` and prints
  what it skipped. CI sets `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, which fails
  the run on an unreachable daemon or any skipped scenario.
- **Flaky tests.** A test that fails intermittently is quarantined only with a
  tracking issue and a `@quarantine` tag; the gate still runs and reports it,
  and its coverage is not waived.
- **Evidence.** A failing scenario writes the server and launcher logs and
  the database dump to `test/acceptance/out/<scenario>/`, uploaded as a CI
  artefact.
- **Scheduled jobs.** A newer PostgreSQL, Terraform or OpenTofu release, or
  a cloud object store, that breaks a scenario opens an issue rather than
  blocking merges.
