# Module registry delivery verification

Delivery gate: [#1828](https://github.com/weaveplatform/infraweave/issues/1828).
Epic: [#1802](https://github.com/weaveplatform/infraweave/issues/1802).
P17's [plan](plan.md#p17-module-registry) sets the exit criteria; this audit
records the executed evidence for them at one tested revision: every
operation's success, denial and failure scenarios, one module carried from a
push to a second account's run and out of its reach again, the provenance of
each behaviour and the registers that follow from them. Eight captures of
live Spacelift the tickets waited for are open, and
[Capture provenance and open gaps](#capture-provenance-and-open-gaps) names
them.

## Evidence boundary

The audit rests on executed sources only:

| Source | Revision | Result |
| --- | --- | --- |
| Pull request's quality gate, [#1978](https://github.com/weaveplatform/infraweave/pull/1978) | `8620fa23`, [CI 51436030080](https://github.com/weaveplatform/infraweave/actions/runs/51436030080) | Every applicable job passed: the eight acceptance partitions with **1,937 scenarios / 45,183 steps**, every one passing, the same partitions under certified FIPS, unit tests on three operating systems, lint, and coverage at 95.1% in total with every package at 90% or more |
| Local `make verify-parity` over that run's merged partition reports, which the run's test selection skipped | `8620fa23` | Passed: no record claims more or less than the acceptance results show |

A scenario counts only when it has steps and every one passed.

The repositories are Gitea's, except where a push must reach the server: a
plain Git repository sends no webhook, so the scenarios push to the test
suite's own GitLab server, which speaks GitLab's API and signs its webhooks.
The browser session of the login protocol is the harness's, over the served
login routes. The runs, the workers, both tools and the registry's
clients are real.

## Operation matrix

Each operation has passing `@case:success`, `@case:denial` (403, or the
not-found answer that hides what the caller cannot read) and `@case:failure`
scenarios at the tested revision. The counts are passing scenarios that name
the operation with `@op:`.

| Group | Operation | Success | Denial | Failure |
| --- | --- | ---: | ---: | ---: |
| Modules | `modules` | 2 | 2 | 1 |
| | `searchModules` | 2 | 1 | 1 |
| | `searchModulesSuggestions` | 2 | 1 | 1 |
| | `module` | 8 | 1 | 1 |
| | `moduleCreate` | 4 | 2 | 5 |
| | `moduleUpdateV2` | 6 | 1 | 6 |
| | `modulePatch` | 2 | 1 | 3 |
| | `moduleDelete` | 3 | 1 | 3 |
| | `moduleEnable` | 1 | 1 | 1 |
| | `moduleDisable` | 1 | 1 | 1 |
| Attachments | `moduleConfigElement` | 1 | 1 | 1 |
| | `modulePolicyAttachment` | 1 | 1 | 1 |
| | `moduleAttachableContexts` | 1 | 1 | 1 |
| | `moduleAttachablePolicies` | 1 | 1 | 1 |
| | `moduleAttachableWorkerPools` | 1 | 1 | 1 |
| | `moduleAttachableVcsIntegrations` | 1 | 1 | 1 |
| | `moduleAttachableAwsIntegrations` | 1 | 1 | 1 |
| | `moduleAttachableAzureIntegrations` | 1 | 1 | 1 |
| Versions | `moduleVersion` | 11 | 1 | 1 |
| | `moduleVersions` | 7 | 1 | 1 |
| | `moduleVersionsCount` | 1 | 1 | 1 |
| | `moduleVersionFind` | 1 | 1 | 1 |
| | `moduleSearchModuleVersions` | 2 | 1 | 1 |
| | `moduleSearchModuleVersionsSuggestions` | 2 | 1 | 1 |
| | `versionCreate` | 5 | 1 | 2 |
| | `versionPush` | 1 | 1 | 1 |
| | `versionProposeLocalWorkspace` | 1 | 2 | 1 |
| | `versionTrigger` | 2 | 1 | 2 |
| | `versionAnnotate` | 1 | 1 | 1 |
| | `versionYank` | 2 | 1 | 1 |
| | `versionDelete` | 2 | 1 | 1 |
| Test runs | `moduleRun` | 5 | 1 | 1 |
| | `moduleRunsInRange` | 1 | 1 | 1 |
| Sharing | `moduleShare` | 6 | 1 | 4 |
| | `sharedModulesV2` | 6 | 1 | 2 |
| | `modulePublish` | 3 | 1 | 2 |
| Module versions a stack uses | `stack` | 44 | 8 | 5 |
| | `searchStacks` | 8 | 4 | 1 |

The features that carry them, at the tested revision:

| Feature | Scenarios | Steps |
| --- | ---: | ---: |
| `registry/modules.feature` | 132 | 2770 |
| `registry/modules_delivery.feature` | 2 | 224 |
| `registry/module_attachments.feature` | 20 | 527 |
| `registry/module_cloud_attachments.feature` | 14 | 370 |
| `registry/module_consumers.feature` | 6 | 269 |
| `registry/module_policies.feature` | 3 | 80 |
| `registry/module_reviews.feature` | 4 | 124 |
| `registry/module_sources.feature` | 7 | 180 |
| `registry/module_tasks.feature` | 3 | 61 |
| `registry/proposed_changes.feature` | 6 | 216 |
| `registry/protocol.feature` | 83 | 1063 |

## Protocol matrix

The scenarios are `registry/protocol.feature`'s unless a row says otherwise.

| Route | Answer | Asserted by |
| --- | --- | --- |
| `/.well-known/terraform.json` | `modules.v1` and `login.v1` | *A client with no credential discovers the module registry*; *A client with no credential discovers the login service* |
| `…/versions` | The `ACTIVE`, unyanked versions in ascending order | *A reader's API key token lists a module's active, unyanked versions in ascending order* |
| `…/versions` | 200 with an empty list for a caller who may not read the module, or for an unknown one | *Every caller who may not read a module is listed none of its versions, and none is challenged* |
| `…/download` | 204 with a signed URL, yanked or not | *A reader downloads an active version, yanked or not, through a signed URL of its archive* |
| `…/download` | 404 `404 page not found` | *A caller who may not read a module downloads none of its versions*; *A failed version and a pending one do not download* |
| `…/download` | 400 for a segment that is no version, and a lenient reading of one that is | *A download's version segment is read leniently* |
| `…/download` | The URL lives `registry.download.url_ttl` | *A download's signed URL lives registry.download.url_ttl* |
| `…/download` | `lastPulledAt` moves once a minute | *A download moves the version's lastPulledAt once a minute* |
| `/registry/files/…` | The archive, to a caller with no credential | *In proxy mode a download answers the server's own URL of the archive, which serves it to a client with no credential* |
| `/registry/files/…` | 403 for a forged or expired token | *A file URL is served or refused by what its token holds* |
| `/registry/files/…` | 503 with `Retry-After` while the store is unreachable | *A file download while the object store is unreachable asks for a retry* |
| Any credential | A session's token, a run's, and a shared or published module's callers | *A session token lists and downloads a module's version*; *A run's token reads the registry and the API while the run works*; *A member of an account a module is shared with installs it, and an account of another organization does not*; *A caller with no credential installs a published module, and nothing of an unpublished one* |
| Any other path | 404 | *Every other path under the module protocol is not found* |
| `login.v1` | A session of the Terraform CLI | *A signed-in member is returned to the CLI's listener*; *A code becomes a Terraform CLI token*; *A code is refused unless it is fresh, unspent and the CLI's own* |
| `login.v1` | Both tools install with the stored token | `registry/modules.feature`: *A stored login installs a module*, once with each tool |

## Feature gates

| Feature answer | Asserted by |
| --- | --- |
| `modules` switched off on the served API | `registry/modules.feature`: *Switching off modules refuses the Modules operations* |
| `modules` served on Free | `tiers/tiers.feature`: *Free serves modules* |
| `modules` switched off on the protocol | `registry/protocol.feature`: *With modules switched off for the installation, the protocol refuses a reader in plain text* |
| The protocol served on Free | `registry/protocol.feature`: *An organization on the Free tier with billing on is served the protocol*; *An organization on the Free tier with billing off is served the protocol* |
| `module-sharing` switched off | `registry/modules.feature`: *With module-sharing switched off a module is not shared* |
| `module-sharing` outside the tier | `registry/modules.feature`: *An organization on the Free tier with billing on shares no module and lists none shared* |

## Integrated proof

`registry/modules_delivery.feature` runs on two `infraweave all` servers over
one PostgreSQL database and one object store. In *A module is versioned by a
push, tested, installed, consumed, shared and withdrawn* each of two accounts
of one organization has a private pool with a real launcher that runs OpenTofu
in Docker:

- **Pushed and tested.** A push releases the version its commit names. The
  version is `PENDING` and unlisted by the protocol while its two test runs
  wait. The positive case, whose variable an attached context supplies,
  finishes, the negative one fails, and the version becomes `ACTIVE`.
- **Installed.** `terraform init` and `tofu init` install it with an API key
  token, and `tofu init` with a token of the login protocol.
- **Consumed.** A stack's proposed run installs it with the run's own
  credential and consumes nothing. Its tracked run, applied, makes the stack
  the version's one consumer.
- **Released again.** The module's trigger policy, which names every stack of
  its input, starts one run on the consuming stack and none on another when
  the next version becomes `ACTIVE`; the outbox holds one event of it. A push
  that names a held number creates no version and reports nothing on its
  commit. A number whose version failed is released again beside the failed
  record.
- **Shared and withdrawn.** The second account's stack applies with the shared
  module: the owner counts one consumer more and is not shown the stack, and
  the second account reads the share and not the module. Once the share is
  removed, a run that waits for its confirmation finishes, the next run fails
  while initializing, and the second account's key lists no version. A share
  with another organization's account answers 422 (DV-112).
- **Yanked.** The yanked version is unlisted, `terraform init` cannot resolve
  it, and its download answers.
- **Proposed.** A push to another branch tests both cases at its commit, with
  a status for each and none for a version. The runs are listed among the
  account's with the module in the stack's place. A merge request from the
  branch is listed with those runs and starts none.
- **Reviewed.** An approval policy holds the next version's test runs until
  each is approved.
- **Parsed.** A second module with a runner image has its metadata read by a
  `PARSE` run, which its version waits for.

*A shared module and a published module install through the server's file
route* runs with `registry.download.mode` at `proxy`. Every download's
`X-Terraform-Get` is the server's own file URL, and both tools install the
module shared with the second account by its key's token and the published one
with no credential.

What `moduleVersionsUsed` answers on a stack that uses another account's
module is not asserted: sharing was not observed on Spacelift.

## Observation matrix

| Question | Recorded answer | Ticket | Asserted by |
| --- | --- | --- | --- |
| C33 a `PARSE` run | Observed 2026-12-19 for a module with a runner image | [#1827](https://github.com/weaveplatform/infraweave/issues/1827) | The integrated proof; *A module with a runner image is parsed by a run* |
| C45 a negative test case | Observed 2026-12-19 | [#1813](https://github.com/weaveplatform/infraweave/issues/1813), [#1814](https://github.com/weaveplatform/infraweave/issues/1814) | *A negative test case is expected to fail* |
| C129 a test run no worker takes | Spacelift's documentation, read 2026-12-19: canceled after two days; not timed on its hosted service | [#1814](https://github.com/weaveplatform/infraweave/issues/1814) | *A version waits for a worker and fails when none comes* |
| C130, C132, C133 a retest, a yanked version's download and list | Observed 2026-12-19 | [#1812](https://github.com/weaveplatform/infraweave/issues/1812), [#1814](https://github.com/weaveplatform/infraweave/issues/1814), [#1817](https://github.com/weaveplatform/infraweave/issues/1817) | *A failed version is tested again as a new version*; the integrated proof |
| C131, C355 `versionPush` and its action | Observed 2026-12-23; what the operation is for upstream stays undocumented | [#1816](https://github.com/weaveplatform/infraweave/issues/1816) | *A version is released from a tarball URL*; *Pushing a version takes the module's trigger version action* |
| C134 a US account's host | infraweave's rule: the installation's one host. Not observed | [#1817](https://github.com/weaveplatform/infraweave/issues/1817) | *A client with no credential discovers the module registry* |
| C293 a tag | Observed, recorded 2026-12-24: a tag never releases a version, and a push to the tracked branch uses the number in the file | [#1815](https://github.com/weaveplatform/infraweave/issues/1815) | *A tag releases a version only through a push policy* |
| C352 a module's push policy | Unobtainable; accepted by the maintainer 2026-12-23: the documented behaviour holds | [#1815](https://github.com/weaveplatform/infraweave/issues/1815) | *A module's push policy holds a release back and names its number* |
| C353 a push whose number is no version | Observed 2026-12-23 | [#1815](https://github.com/weaveplatform/infraweave/issues/1815) | *A push whose number is no version fails the module's commit status and releases nothing* |
| C354 a local preview | Observed 2026-12-23; whether an API key is refused is not observed | [#1816](https://github.com/weaveplatform/infraweave/issues/1816) | *A module's uncommitted change is tested*; *A proposal names an upload of a module whose local preview is on* |
| C348 `lastPulledAt` | Observed 2026-12-19, 2026-12-22 and 2026-12-23: a download moves the version's alone | [#1817](https://github.com/weaveplatform/infraweave/issues/1817) | *A download moves the version's lastPulledAt once a minute* |
| C363 the login protocol | Observed 2026-12-31. infraweave matches it but for two rules of its own: the page that asks for the account also asks the member to authorize the login, every time, and a second login ends the first token for the registry too | [#1819](https://github.com/weaveplatform/infraweave/issues/1819), [#2094](https://github.com/weaveplatform/infraweave/issues/2094) | `registry/protocol.feature`'s login scenarios, of infraweave's own rule |
| C356 a stack's own registry token and CLI configuration | Observed 2026-12-23 | [#1820](https://github.com/weaveplatform/infraweave/issues/1820) | *A run's registry token is its API token, unless the stack sets its own*; *A mounted CLI configuration is appended to the run's own* |
| C380, C381 consumers | Observed 2026-12-23, and recorded 2026-12-24 for a stopped run, a canceled queued run and a finished run with no changes | [#1821](https://github.com/weaveplatform/infraweave/issues/1821) | `registry/module_consumers.feature`; the integrated proof |
| C55 a trigger policy on a release | Open: Spacelift's documentation and policy contract are followed; no evaluation on a release is observed. The maintainer chose on 2026-12-23 to follow the documentation for the release of an older patch: `stacks` are the consumers of the previously newest version | [#1822](https://github.com/weaveplatform/infraweave/issues/1822) | *A release starts a run on the stack its trigger policy names*; the integrated proof |
| C364, C365, C367 a share's replacement, its unknown space or account, and an update without shared accounts | Unobtainable; accepted by the maintainer 2026-12-24. Observed for C367: an unknown account in `sharedAccounts` is refused by name, in other words than infraweave's 422. Open for C364: the deletion of a space a module is shared to | [#1823](https://github.com/weaveplatform/infraweave/issues/1823) | `registry/modules.feature`'s sharing scenarios, of infraweave's own rule |
| C366, C368 a consumer's view, and publication | Open: nothing of either was observed | [#1823](https://github.com/weaveplatform/infraweave/issues/1823) | `registry/modules.feature`'s sharing and publication scenarios, of infraweave's own rule |
| C382, C383 checks and merge requests | Observed 2026-12-23 | [#1825](https://github.com/weaveplatform/infraweave/issues/1825) | `registry/proposed_changes.feature`; the integrated proof |
| C384 the approval input's tracked commit | Observed 2026-12-23 | [#1826](https://github.com/weaveplatform/infraweave/issues/1826) | The policies domain's input tests |
| C357 to C359 a test run in the run views, the pool's queue and stars | Observed 2026-12-23 | [#1824](https://github.com/weaveplatform/infraweave/issues/1824) | *A test run is read through its module, and its logs through the run's*; *A test run waits in its pool's queue*; *A module is starred by one caller* |
| C360 to C362 symbolic links and a failed `PARSE` run | Observed 2026-12-23 | [#1827](https://github.com/weaveplatform/infraweave/issues/1827) | *A module with a runner image is parsed by a run*; the registry domain's tests |
| C321 to C328, C341 to C347, C349 to C351 a module's names, roles, fields, versions and runs | Observed 2026-12-20 to 2026-12-22 | [#1806](https://github.com/weaveplatform/infraweave/issues/1806) to [#1814](https://github.com/weaveplatform/infraweave/issues/1814) | `registry/modules.feature`, `registry/module_attachments.feature` |
| C329 a test run's `run_updated` input | Unobtainable, attempted 2026-12-20: infraweave's own shape | [#1807](https://github.com/weaveplatform/infraweave/issues/1807) | The runs domain's event tests |

## Registers

- `api/parity-baseline.deploy.json` accepts no Modules operation as missing,
  and not `searchModulesSuggestions`.
- `docs/data/capabilities.json`: `tag:Modules` is `implemented`, which
  `specref parity --states --check` confirms over the merged partition
  reports. `resource:spacelift_module`, `resource:spacelift_version`,
  `data-source:spacelift_module` and `data-source:spacelift_modules` are
  `partial`: their operations are served and evidenced, and the provider's are
  P24's.
- `docs/data/deviations.json`: DV-052 (one host for discovery and the
  protocol), DV-112 (shares stay in the organization), DV-149 (`proxy` mode)
  and DV-150 (the search's edges) describe the served behaviour. DV-055 is
  withdrawn.
- `docs/data/open-questions.json`: C55, C364, C366 and C368 are open.

## Capture provenance and open gaps

Each behaviour has one of four provenances:

| Provenance | Behaviours |
| --- | --- |
| Observed on live Spacelift | The rows above marked observed, with their dates |
| Stated by Spacelift's own text | C129, the two-day limit; C352, a push policy's number; C55, the trigger input's members and stacks |
| Recorded as a departure | DV-052, DV-112, DV-149, DV-150 |
| infraweave's own rule, parity unverified | C134; C329; C364 to C368, but for the refusal observed for C367 |

Four captures are neither observed nor accepted as unobtainable, so P17's exit
criterion on captures waits for the maintainer: C55 (an evaluation on a
release), C364 (the deletion of a space a module is shared to), C366 (a
consumer's view of a shared module) and C368 (publication).

## Remaining boundaries

- The `infraweave_module` and `infraweave_version` resources and data sources
  are P24's; their records claim at most `partial`.
- The `module_version` notification kind is P18's.
- The epic stays open until the maintainer closes it; child closure and this
  audit do not close it.
