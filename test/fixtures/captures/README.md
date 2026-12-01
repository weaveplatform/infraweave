# Capture fixtures

A capture is one exchange with Spacelift's real API, taken on an account
Spacelift has authorized for that use
([report 30, capture safety](../../../docs/research/reference/30-open-questions.md)),
redacted and checked in here. A complete observation resolves its record in
`docs/data/open-questions.json`; a partial capture or a real entitlement refusal
keeps its missing cases open and names them in the fixture README
([decision 0016, capture fixtures](../../../docs/research/decisions/0016-testing-and-acceptance.md#capture-fixtures)).

| Path | Content |
|---|---|
| `<behavior>/meta.yaml` | `entry` (the register record; the directory is named for the behavior the capture proves, which is its replayer's name when it has one), `captured` (YYYY-MM-DD), `tier`, `introspection` (`sha256:` of the account's introspection result), `capturedBy`, `redacted` (what was replaced) |
| `<behavior>/request.graphql` | the GraphQL request as sent, redacted |
| `<behavior>/response.json` | the response as received, redacted |
| `<behavior>/expect.yaml` | `calls`: the infraweave REST calls that stand for the exchange, each with `method`, `path`, optional `headers` and `body`, and `expect`: `status`, optional `problem` (a slug of `docs/data/problems.json`) and `body` (JSON Pointer to value) |

Both YAML files are decoded strictly: an unknown key fails.

`example` is a synthetic capture, marked `example: true`, whose `entry` is `C0`. It is validated and
replayed like a capture, but records nothing Spacelift did, and it counts
as no capture.

- `TestUnitCaptureRedaction` fails on anything here that looks like a JWT,
  an API key secret, an AWS access key, a private key block, or an e-mail
  address outside `example.com`.
- `expect.yaml` may instead contain `observed` (JSON Pointer to recorded value)
  and `replayAfter` (the implementation issue). Such a capture has no REST calls:
  offline observations are checked now, and REST replay is explicitly deferred.
  Once implemented, remove `replayAfter` and add calls or `replayWith`, a named
  stateful REST replayer. `policy-create-engine-default` intentionally expects
  a different infraweave default (V1); `policy-runtime` must check the linked OPA version rather
  than freezing the reference service version.
- A partial handoff uses `replaySubset` and `handoffs`, keyed by exactly the
  recorded `observed` pointers. Each handoff needs `classification` (`rest`,
  `deferred`, `upstream`, `inference` or `deviation`), `owner` and `detail`. Both
  executable REST assertions and remaining handoffs are required. The subset
  handler must return exactly the REST assertion pointers it executed. Missing,
  unknown or empty handlers fail; subsets count separately from full REST
  replays. `policy-free-tier-management` demonstrates this without converting its partial workflow capture
  into a complete one. Subsets cannot mix with calls, full replayers or blanket
  deferral.
- `TestAccCaptures` (`make accept`) verifies the recorded policy observations and replays every enabled call against
  `infraweave serve`. A capture whose expectation fails is a parity bug,
  reported with its directory name, not a flaky test.

The 2026-11-19 workflow lab used one stack, ten policies and four provider-free
runs. The final live inventory contains no stacks or policies. Its temporary
GitHub source branch was deleted and the CLI verified a 404 response. The public
fixture source was commit `46ac93f71e8ae479cb0ef03ae5ad835c48fb74dd`; no plan was
applied. Each group retains its actual request/response sequence and cleanup.

| Capture | Observed | Missing evidence | REST replay |
|---|---|---|---|
| `policy-forced-deletion` | Attached ordinary policy refuses deletion without force; force deletes it and its attachment | Context and plugin-managed deletion | #645 |
| `policy-ignored-history-cleanup` | Real custom-ignore and default pushes; ignored-history query refused on V5_FREE | Entitled-account reason codes and disabling label | #652 |
| `policy-free-tier-management` | Free-tier creation/attachment differences and actual PLAN/APPROVAL/INITIALIZATION evaluation | Complete type mapping with an entitled-account comparison | #683 executes management/attachment subset; #650/#651/#654 own remaining workflow; #656 audits evidence |
| `policy-current-owner-reset` | New slug-ID policy successfully resets its own flag; historical receipt remains | Legacy internal-ID eligibility/migration and ULID-ID comparison | #649 |
| `policy-timestamps` | Unix seconds for create/update; createdAt remains fixed | None | #645 |
| `policy-approval-rejections` | Mixed-policy rejection fails UNCONFIRMED and PENDING_REVIEW with the exact note | None | `policy-approval-rejections`: captured sources, actual workers, state-fenced REST rejection, latest mixed receipts and public cleanup |

`policy-timestamps` and `policy-approval-rejections` resolve their register questions. The partial cases remain open;
their fixtures verify the evidence or refusal. The maintainer separately accepted
ADR 0009's labelled inferences for `policy-ignored-history-cleanup`,
`policy-free-tier-management` and `policy-current-owner-reset` on 2026-11-19, lifting their
implementation gates while keeping the evidence questions open. A CI pass alone
would not establish a missing upstream observation.

The 2026-12-01 P16 lab used five provider-free stacks on the public worker pool,
sourced from `weaveplatform/weaveplatform-docs` at commit
`675aa5d682c680587d65e68ddea3b3a6c7e69ad0`, which has no Terraform files; one
stack's only configuration was a file mount holding a Terraform output. Its
applies changed outputs only. Worker pool requests from the console form were
held in the browser, so no pool or pool credential was created. The final
live inventory contains no stacks, worker pools, policies, contexts or spaces
other than root. Three external dependency marks remain, since Spacelift has
no call to remove one.

| Capture | Observed | Missing evidence | REST replay |
|---|---|---|---|
| `scheduled-delete-postponement` | Public-pool scheduled deletes are kept and postponed 15 minutes per scheduler pass; direct delete with a dependant is refused | Scheduled delete with a dependant or failing destroy on a private pool; template deployment retry | [#972](https://github.com/weaveplatform/infraweave/issues/972) |
| `worker-pool-drift-run-limit` | Pool form's switch, bounds and default; console sends 0 to disable and -1 with the switch off | `workerPool` readback of a created pool | [#974](https://github.com/weaveplatform/infraweave/issues/974) |
| `stack-drift-ignore-state` | ignoreState accepted on an UNCONFIRMED public-pool stack; no detection run; nextSchedule moves three hours | Detection on a private pool for non-finished states | [#974](https://github.com/weaveplatform/infraweave/issues/974) |
| `stack-dependency-reference-types` | Default type ENVIRONMENT_VARIABLE; FILE_MOUNT stored but injected as an environment variable | None | [#975](https://github.com/weaveplatform/infraweave/issues/975) |
| `external-dependency-marking` | Marking an uncarried ID succeeds; FINISHED and FAILED marks are final; PENDING is not | A run created with a pre-marked ID | [#971](https://github.com/weaveplatform/infraweave/issues/971) |

`stack-dependency-reference-types`, `external-dependency-marking` and
`worker-pool-drift-run-limit` resolve C165, C168 and C274. C161, C151, C163
and C60 stay open with their partial evidence; C166 needs a second identity
with a narrower role and was not attempted.
