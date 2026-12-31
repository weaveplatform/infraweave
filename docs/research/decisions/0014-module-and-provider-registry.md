# 0014: Module and provider registry protocol

Status: Accepted

## Context

Spacelift runs a private Terraform registry with two halves. Modules are
stack-like entities whose tested commits become versions. Providers are
uploaded by CI and signed with the account's GPG keys. Terraform and
OpenTofu consume both through HashiCorp's remote service discovery and
registry protocols. Dependabot and Renovate consume modules the same way,
and so do runs inside Spacelift, using credentials Spacelift writes for
them ([15 section 9](../reference/15-module-and-provider-registry.md#9-registry-protocol)).

The docs describe how to consume the registry but not its endpoints. What
infraweave must answer comes from live captures, and those show where
Spacelift departs from HashiCorp's protocol. An unknown module answers 200
with an empty list, not 404. A version segment is parsed leniently. There
is no "latest" download
([15 section 9.3](../reference/15-module-and-provider-registry.md#93-module-endpoints)).
Report 15 records the version state machines, the numbering rules, sharing
and the GPG key rules
([sections 6](../reference/15-module-and-provider-registry.md#6-versions),
[7](../reference/15-module-and-provider-registry.md#7-sharing-and-availability)
and [10](../reference/15-module-and-provider-registry.md#10-the-provider-registry)).
Report 28 proposes the tables
([28 section 12.7](../reference/28-data-model.md#127-modules-and-providers)).
Several behaviours rest on captures C129 to C138, of which the register names the open ones
([30](../reference/30-open-questions.md#captures-needed)).

This record fixes what infraweave serves on the protocol side, how
artefacts are stored, the version state machines, GPG handling and sharing.
How a `TESTING` run executes belongs to decision 0008. The state backend is
decision 0010's, and serves no Terraform Cloud service, so discovery lists
none.

## Decision

### Routes and packages

The protocol is served by the `serve` process mode
([0004](0004-repository-architecture.md)) and routed with chi
in `internal/registry`. Decision 0004 owns package placement. The routes
are described in their own OpenAPI document,
`api/src/registry/` bundled to `api/registry.openapi.yaml`, so that the
contract tests of [0016](0016-testing-and-acceptance.md) cover them like the
served API. The management operations (the Modules, Terraform Providers and
GPG Keys tags) live in the served API as usual.

| Method | Path | Answer |
|---|---|---|
| `GET` | `/.well-known/terraform.json` | Service discovery |
| `GET` | `/terraform-login`, `POST /terraform-login`, `POST /terraform/token` | `login.v1` authorization code flow, served by `access`: a page asks the member before a code is issued ([0006](0006-authentication-and-tokens.md#terraform-login)) |
| `GET` | `/registry/modules/v1/{namespace}/{name}/{provider}/versions` | Module versions |
| `GET` | `/registry/modules/v1/{namespace}/{name}/{provider}/{version}/download` | 204 with `X-Terraform-Get` |
| `GET` | `/registry/providers/v1/{namespace}/{type}/versions` | Provider versions |
| `GET` | `/registry/providers/v1/{namespace}/{type}/{version}/download/{os}/{arch}` | Provider package metadata |
| `GET` | `/registry/files/{token}/{name}` | A signed file download, in `proxy` mode only |

`registry` serves the routes under `/registry/`. `access` serves the two
`login.v1` routes. `internal/app` serves the discovery document, which it
assembles from what each domain contributes. All of them are described in
`api/src/registry/`.

Any other path under `/registry/modules/v1/` or `/registry/providers/v1/`,
including the module root, the namespace, `search` and the latest-version
download, answers 404 with `{"errors":[{"message":"not found"}]}`, whatever
credential the request carries. Both protocols label that body
`text/plain`, as Spacelift does (C386).

### Host and discovery

- **Host.** The registry host is the installation's own host name, taken
  from `server.public_url`. A module address is
  `<host>/<account>/<name>/<provider>` and a provider address is
  `<host>/<account>/<type>`. The namespace is the account's slug, as
  Spacelift's is its account name
  ([15 section 2.1](../reference/15-module-and-provider-registry.md#21-naming-and-addressing)),
  which is why account slugs are unique across the installation
  ([0007](0007-authorization-spaces-and-roles.md#tenancy)) and never
  change.
- **Discovery document.** Served before authentication, with
  `Content-Type: application/json` and `Cache-Control: no-cache, no-store`.
  Every value is absolute and built from `server.public_url`:

  | Key | Value |
  |---|---|
  | `login.v1` | `{"authz": "<base>/terraform-login", "client": "terraform-cli", "grant_types": ["authz_code"], "token": "<base>/terraform/token"}` |
  | `modules.v1` | `<base>/registry/modules/v1/` |
  | `providers.v1` | `<base>/registry/providers/v1/` |

- **One host, not two.** Spacelift splits a static discovery host from the
  API host ([15 section 9.1](../reference/15-module-and-provider-registry.md#91-host-names)).
  infraweave serves discovery and the protocol from one host.

### Authentication and authorization

| Credential | Where it comes from | How the registry reads it |
|---|---|---|
| Session token | `terraform login <host>`; a registry session independent of the console's browser session | `Authorization: Bearer`, verified as decision 0006 defines |
| API key | `credentials "<host>" { token = "<base64(api:<id>:<secret>)>" }`, unpadded, as Spacelift documents | Decoded, exchanged for a token as decision 0006 defines, and the result cached in memory until 30 seconds before it expires |
| In-run token | The run's API token ([0006](0006-authentication-and-tokens.md#in-run-api-token)), live from the run's `INITIALIZING` state through its last phase, a test run's `DESTROYING` included. The runner merges it into the run's `~/.terraformrc` (decision 0008) and sets `TG_TF_REGISTRY_TOKEN` to it on every run, Terragrunt or not, so `tfr://` sources resolve ([20 section 6.4](../reference/20-vendors.md#64-state-workspaces-and-caching)) | `Authorization: Bearer`, as above |
| None | Public modules and public providers | Anonymous read |

- A module or provider is readable when the caller holds `SPACE_READ` on its space,
  on a space that inherits from it, or on a space it is shared to
  (decision 0007).
- **Modules.** A `versions` request with no credential, a bad one, or one
  that lacks access answers 200 with an empty `versions` array, and a
  download answers 404 with the `text/plain` body `404 page not found`. The
  module protocol never answers 401.
- **Providers.** `versions` and a download without credentials, or with a
  bearer that does not verify, answer 401 with the `text/plain` body
  `unauthorized` and no `WWW-Authenticate` header, even for an unknown
  provider (C386). With credentials, an unknown provider and a namespace
  that names no account answer 404 with the `text/plain` body `not found`
  (C385), and so does a provider the caller may not read, as observed for a
  run whose stack's space does not reach the provider's; what another
  account's key is answered is not observed (C387). A
  readable provider with no published version answers 200 with an empty
  `versions` array.
- **Public providers** answer every caller, as Spacelift's do: one without
  credentials, one with a bearer that does not verify (C135), and another
  account's.

### Module protocol

- **Versions.** 200 with
  `{"modules":[{"source":"<ns>/<name>/<provider>","versions":[...]}]}`.
  Each version carries `version` plus the `root` and `submodules` provider
  dependencies from the version's parsed metadata, as Spacelift's capture
  shows. An unknown module answers 200 with an empty `versions` array.
- **Listed versions.** Only versions whose state is `ACTIVE` and which are
  not yanked, in ascending order. `PENDING` and `FAILED` versions are left
  out. So are yanked ones, as Spacelift's list leaves them out (C132,
  C133), so `terraform init` cannot resolve an exact pin of a yanked
  version.
- **Download.** 204 with `X-Terraform-Get: <signed URL>` and no body, for
  an `ACTIVE` version, yanked or not: a yanked version is unlisted and still
  downloads, as on Spacelift (C132). The signed URL's path ends
  `<version ULID>.tar.gz`.
- **Version segment.** Parsed leniently. `9.1` and `v9.1.0` resolve to
  `9.1.0`. A segment that names no `ACTIVE` version answers 404 with the
  `text/plain` body `404 page not found`. A segment that is not a version
  answers 400 with `invalid module version: "<segment>"`.
- **Archive.** A gzipped tarball of the module's project root at the
  version's commit, with entries at the archive root and no wrapping
  directory. It is built once, when the version is created: the server
  fetches the version's commit with Git over the repository's HTTPS URL,
  with the integration's own credential, which never leaves the `vcs`
  domain, as a run's source fetch does
  ([0012](0012-vcs-integration-model.md#source-access-for-runs)), bounded by
  `registry.modules.max_archive_size` and a time limit, and packs the
  project root. Reaching a repository through a VCS agent pool is P19b's
  ([plan](../../implementation/plan.md#p19b-vcs-agent-pools-and-other-source-providers)).
  It is stored in decision
  0005's `modules` store, under `<account>/<module ULID>/<version ULID>.tar.gz`.
- **`lastPulledAt`.** Updated on download, at most once a minute per
  version, so that a busy module does not write on every `terraform init`.

### Provider protocol

- **Versions.** 200 with `{"versions":[{"version","protocols","platforms":[{"os","arch"}]}]}`,
  listing `PUBLISHED` versions only, in ascending order.
- **Download.** 200 with `protocols`, `os`, `arch`,
  `filename` (`terraform-provider-<type>_<version>_<os>_<arch>.zip`),
  `download_url`, `shasums_url`, `shasums_signature_url`, `shasum` (the
  registered `archiveChecksum`) and
  `signing_keys.gpg_public_keys[]` (`key_id`, `ascii_armor`) from the
  version's GPG key. A draft, revoked or unknown version answers 404 with
  the `text/plain` body `not found`, and a platform the version was not
  built for 404 with `platform not supported`. The order, the members and
  both bodies are Spacelift's; what it answers for a draft or a revoked
  version is not observed (C388).
- **One artifact.** `terraformProviderVersionArtifactDownloadUrl` of the
  served API answers a signed URL of one file the version's `artifacts`
  lists, whatever the version's status, to a caller who reads the
  provider's space.

### Signed file URLs

Terraform downloads archives, checksums and signatures without credentials,
so every file URL the registry hands out is signed and short-lived.

| `registry.download.mode` | URL | Used when |
|---|---|---|
| `presigned` (default) | A signed `GET` URL from the object store driver's `SignURL` (decision 0005); on `fs` it points at infraweave's own `/blobs/{token}/{name}`, whose `name` is the archive key's last segment, so its path ends `<version ULID>.tar.gz` | Terraform clients can reach the store's endpoint |
| `proxy` | `<base>/registry/files/<token>/<name>`, where the token names the object key and expiry and carries an HMAC-SHA256 under `crypt.DeriveKey("registry-file-url")` of decision 0013, as 0010's state upload tokens do; `<name>` is the key's last segment, so the path ends `<version ULID>.tar.gz`, and the token serves no other name | A store that Terraform clients cannot reach |

`registry.download.url_ttl` sets the lifetime of a module archive's URL,
default 10 minutes, close to the roughly ten minutes Spacelift's signed URLs
live. `registry.download.provider_url_ttl` sets that of the three URLs a
provider download answers, default 1 minute, as Spacelift's links to them
expire within a minute (C389); Terraform fetches the files at once. The URL
of one artifact that the served API answers lives `url_ttl`. An expired or
forged
token answers 403. In `proxy` mode an unreachable store answers 503 with
`Retry-After: 5`.

### Modules

- **Identity.** A module's `id` is `terraform-<provider>-<name>`, where
  `<provider>` is its `terraformProvider`, and it also has a `ulid`.
  `moduleSource` is `<host>/<account>/<name>/<provider>`. A create that
  gives neither the name nor the provider takes both from a repository
  named `terraform-<provider>-<name>` and is refused for any other
  repository name; a create that gives only the name takes the provider
  `default`.
- **Defaults.** A create that sets none of them answers `workflowTool`
  `TERRAFORM_FOSS`, `protectFromDeletion` false, `administrative` false,
  `localPreviewEnabled` false and `githubActionDeploy` true, in the
  account's top space when it names none, and the module starts with no
  version. A create that names a space that is missing or hidden from the
  caller answers 404 `not-found`, as every operation on such a space does.
  The console's wizard sends its own presets.
- **A module is not a stack.** Reading a stack by a module's ID finds
  nothing, and no stack list holds a module. A module's run appears in the
  views that list runs across stacks with the module in the `stack` slot
  and `isModule` true; there is no separate module object. A module and a
  stack never hold the same ID in an account: creating either under an ID
  the other holds answers 409 `already-exists`.
- **Local workspace.** `uploadLocalWorkspace` takes a module's ID in the
  stack's place. There is no module upload operation.
- **Disabled.** A disabled module refuses `versionCreate` and
  `versionTrigger`, and a push to it creates no version, then or after the
  module is enabled again.
- **Delete.** `moduleDelete` removes an unpublished, unprotected module
  together with its versions and their archives; existing versions,
  attached policies and consuming stacks do not refuse it.
- **Project root.** The module file is read under the module's project
  root, which is also the root of a version's archive and of a test run's
  workspace. A test case's `project_root` is relative to it, and the hooks
  under `test_defaults` run on every test run.
- **A test run's token.** A test run's API token reads the registry
  protocol as any run's does. It has no read of its own module when the
  module is not administrative, and reading a stack by the module's ID
  finds nothing.

### Module versions

| From | Event | To |
|---|---|---|
| none | A push to the tracked branch whose number no `PENDING` or `ACTIVE` version holds, `versionCreate`, `versionPush`, `versionTrigger` on a `FAILED` version, or a push policy `module_version` with `track` | `PENDING` |
| `PENDING` | Every test run finishes as expected, or the module has no test cases | `ACTIVE` |
| `PENDING` | The first test run to end otherwise, while the others carry on to their own end; or the archive cannot be built | `FAILED` |
| `FAILED` | `versionTrigger` | Stays `FAILED`; a new version record with the same number starts `PENDING` (C130) |
| any | `versionYank(note)` | Same state; `yanked`, `yankedBy` and `yankNote` set; a later yank replaces the note; permanent |
| any | `versionAnnotate(notes)` | Same state; `notes` set |
| any | `versionDelete` | Deleted, and its number is free again; refused with 409 `invalid-state` while an Intent module deployment uses it |

- **Test outcome.** A test case passes when its `TESTING` run reaches
  `FINISHED`, whether or not it created a resource. A `negative` test case
  passes when its run ends `FAILED`, whichever phase it fails in, a failed
  apply included, and fails when its run reaches `FINISHED`. A run that
  fails while initializing or planning ends `FAILED` with no destroying
  phase; a run whose apply fails destroys what it created and then ends
  `FAILED`. A canceled or stopped test run fails its test case, negative or
  not. The version is `FAILED` as soon as one test case fails (C45).
- **Number format.** A semantic version: `MAJOR.MINOR.PATCH` with an
  optional pre-release, such as `0.1.1-rc1`. A leading `v` and leading
  zeros are dropped and a missing minor or patch is `0`, so `v0.1.1` is
  stored as `0.1.1`, `0.2` as `0.2.0`, `1` as `1.0.0` and `01.2.3` as
  `1.2.3`. Build metadata, as in `1.2.3+build`, is refused, and so is
  anything else, such as `1.2.3.4` or `1.x`. A refused number answers 422
  `validation-failed` (decision 0022), whose detail names the rule.
- **No reuse.** A unique partial index on `module_versions (module, number)
  WHERE state IN ('PENDING', 'ACTIVE')` refuses a number while a `PENDING`
  or `ACTIVE` version holds it. A `FAILED` number may be reused: each
  attempt is a new version record and the failed rows are kept. Deleting a
  version frees its number. Several versions may share one commit, and a
  commit outside the tracked branch is accepted as a version's source. A
  refusal names the number and the commit of the refused request.
- **No ordering rule.** A new number need not follow, exceed or neighbour
  any other: `0.3.0` after `0.1.0`, `2.0.0`, and `0.0.9` below the current
  version are all accepted, through `versionCreate` and through a push.
- **Default number.** With no number given and none in the module file the
  number is `0.1.0`, for `versionCreate` and for a push alike. A push to the
  tracked branch creates the version its commit's file names, or `0.1.0`,
  whenever no `PENDING` or `ACTIVE` version holds that number, whether or
  not the push changed the number; when one holds it, the push creates
  nothing and reports nothing. A push that changes only files outside the
  module's project root creates no version. A tag never releases a version
  by itself, whether or not its commit's file names a number (C293).
- **Retest.** `versionTrigger` on a `FAILED` version creates a new version
  record: a new ID, the same number, `PENDING`, triggered by the caller,
  with new test runs. The failed record stays `FAILED`. It answers not found
  for an `ACTIVE` version and is refused while another record of the number
  is `PENDING` or `ACTIVE`.
- **`current` and `latest`.** `Module.current` is the most recently created
  version, whatever its state. `Module.latest` is the `ACTIVE` version with
  the highest number, a yanked one included. The API's `versions` field
  lists by number, highest first, and leaves out `FAILED` versions unless
  `includeFailed` is set. `versionsCount` with no state counts `ACTIVE`
  versions, yanked ones included.
- **Other branches.** A push to a branch other than the tracked one creates
  no version and starts one `TESTING` run for each test case, which belongs
  to no version; creating a branch does so too. Opening a pull request
  starts them only when its head has none (C383). Such a run can be retried,
  which starts a new run of the same test case.
- **Policies on test runs.** A module's plan, approval and initialization
  policies are evaluated on its test runs. An approval policy that neither
  approves nor rejects holds the run in `QUEUED`, and its version
  `PENDING`, until a review settles it. A rejection, an initialization
  policy's denial and a plan policy's denial each fail the run and with it
  the version. A plan policy's warning is recorded and does not hold a test
  run. The plan and initialization inputs name the module in a `module`
  member and carry no `stack`; the approval input carries the module in its
  `stack` member. The evaluation of a module's trigger and push policies is
  not observed (C55, C352).
- **Checks.** Where the provider has checks, a version reports one on its
  commit named for the module, and each test run one named for the module
  and its test case. A test run that belongs to no version reports only its
  own.
- **Metadata.** The server parses the archive with
  `github.com/hashicorp/terraform-config-inspect`, an MPL-2.0 library used
  unmodified as a dependency, which MPL permits. `tfconfig.LoadModule` reads
  one directory, so the server calls it on the project root and on each
  `modules/*` and `examples/*` directory, which yields the root module,
  submodules and examples with inputs, outputs, dependencies, provider
  dependencies and resources. A version of a module that names no runner
  image is parsed by the server and has its metadata as soon as it is
  created, no `PARSE` run and a null `metadataParsingRun`, as Spacelift
  answers for one. A module that needs symbolic links resolved
  or a runner image to parse gets a `PARSE` run instead, executed under
  decision 0008, and `metadataParsingRun` names it. Until that run finishes
  the version has no metadata, and a version with no test case stays
  `PENDING` until then and is `ACTIVE` after. Whether symbolic links alone
  bring a `PARSE` run, what a failed `PARSE` run makes of its version, and
  how a `PARSE` run is ordered with a version's test runs are not observed
  (C33).
- **Consumers.** The worker reports the module sources and versions that
  initialization resolved (from `.terraform/modules/modules.json`), and
  `module_version_consumers` records them for `Version.consumers`,
  `consumerCount` and the trigger policy's `stacks` input. A row holds the
  consuming stack's ID as a plain column under a hold through `stacksapi`,
  which is why `registry` imports `stacks`. The stack view's
  `moduleVersionsUsed` reads the rows through
  `stacksapi.ModuleVersionsUsed`, a back edge `registry` implements. A stack
  consumes the versions its latest tracked run resolved, from the end of
  that run's initialization and for as long as the run waits, works or has
  finished, with changes to apply or without. When the run ends in any other
  state, the stack consumes the versions of its last finished run again, or
  none before one finished. `moduleVersionsUsed` lists what the latest
  tracked run to initialize resolved, however it ended. A run that ends
  before it initialized, one canceled in the queue included, a proposed run
  and a task change neither (C380, C381). `module_consumers` names each
  stack's latest initialized and last finished run, and the runs domain
  tells `registry` of every end of a tracked run from the one place a run
  changes state (0008). `consumers` lists the caller's account's
  stacks in spaces the caller reads, by ID, and `consumerCount` counts every
  account's. A report names any address it likes, so an entry is recorded
  only when it names an `ACTIVE` version of a module of the run's account, a
  published module or one shared to that account; the rest are dropped and
  fail nothing. A stack shows another account's version without its test
  runs, its `PARSE` run and who triggered or yanked it. Deleting a stack or a
  version deletes its rows.
- **Events.** A version leaves `PENDING` once, for `ACTIVE` or `FAILED`, and
  that change appends one typed `module_version` event,
  `registryapi.VersionUpdated`, to the outbox in the change's transaction
  ([0015](0015-events-notifications-webhooks-audit.md)). Its document is the
  notification policy's `module_version` input as of that moment: the
  module, and the version with its test runs and whether it holds the
  module's highest `ACTIVE` number. Creating, annotating, yanking and
  deleting a version append none. The notification policies that read it
  arrive with the notification sinks.
- **Triggers.** Reaching `ACTIVE` also evaluates the module's trigger
  policies once ([0009](0009-policy-engine-opa.md)). Their input is `module`,
  with the version in `module.version`, and `stacks`: the stacks of the
  module's account that consume the version that was the module's highest
  `ACTIVE` one until the release, whichever number the release has, each
  with its `queued_runs`. A release of 1.0.1 while 2.0.0 exists lists the
  stacks on 2.0.0. This is Spacelift's documentation, by which `stacks` are
  the consumers of "the previously newest version", and its published policy
  contract, which gives each entry an integer `queued_runs`; no evaluation
  on a release has been observed (C55). `module_versions.activated_at` tells
  which versions were `ACTIVE` before the release, as the policies are
  evaluated after it. The list is the same for every
  policy attached to the module. A policy that names a stack its space does
  not reach starts nothing.

### Module attachments

Environment variables, mounted files, contexts, policies and AWS and Azure
integrations attach to a module through the operations that attach them to
a stack, with the module's ID in the stack's place. The domain that owns the
operation hands a request that names a module to `registry`, through a port
in its own `api/` that `registry` implements and `internal/app` binds:
`configurationapi.ModuleAttachments`, `policiesapi.ModuleAttachments` and
`cloudapi.ModuleAttachments`. `registry` writes its own row in that
request's transaction, in which the owning domain holds the context, policy
or integration locked; deleting one of those removes the module's rows
through the same port. An attachment view answers `isModule: true` for a
module's row. Plan, approval, initialization, trigger and push policies
attach to a module. A task policy is refused, and a notification policy is
refused as it is for a stack.

### Providers

- **Type.** A provider's `type` is its `id`: lowercase letters and digits
  only, unique in the account.
- **Update.** `terraformProviderUpdate` replaces the description and the
  labels: an omitted description clears it and omitted labels empty the
  set. Labels are de-duplicated and sorted.
- **Delete.** `terraformProviderDelete` answers the provider with `deleted`
  true. Deleting it again answers nothing, without an error, and the type
  may be created again at once.
- **Space.** A create that names a space that is missing or hidden from the
  caller answers 404 `not-found`, as every operation on such a space does,
  with no hint of whether the space exists.
- **`providers` and `providersInSpace`** list the VCS providers usable in
  the account or in a space. They name no Terraform provider.

### Provider versions

| From | Event | To |
|---|---|---|
| none | `terraformProviderVersionCreate` | `DRAFT` |
| `DRAFT` | `terraformProviderVersionPublish` | `PUBLISHED` |
| `DRAFT` | `terraformProviderVersionDelete` | Deleted; the number is free again |
| `PUBLISHED` | `terraformProviderVersionRevoke` | `REVOKED`; still listed in the API, never served, number never reusable |
| `PUBLISHED`, `REVOKED` | delete | 409 `invalid-state` (for `REVOKED`, C136; infraweave's choice) |
| `DRAFT`, `REVOKED` | revoke | 409 `invalid-state` (C136; infraweave's choice) |

- **Create.** `signingKeyId` must name a registered, unrevoked key. The
  answer carries presigned `PUT` URLs and headers for `SHA256SUMS` and
  `SHA256SUMS.sig` in decision 0005's `modules` store, under
  `<account>/<provider version ulid>/<ULID>`. The input declares each
  file's size beside its checksum, `shaSumsFileSize` and
  `signatureFileSize`, both required (DV-147). Each URL binds the declared
  size and the declared `shaSumsFileSHA` or `signatureFileSHA` as decision
  0005's signed URLs do: on `s3` as `x-amz-checksum-sha256`, converted from
  hex to the base64 form S3 expects, so the store refuses a body that does
  not match; on the other drivers the upload's commit reads the object back
  and compares it.
- **Register platform.** Only `terraformProviderVersionRegisterPlatformV2`
  is served. The V1 form is superseded
  ([0021](0021-capability-scope-and-supersession.md)). It is idempotent per
  `(version, os, arch)` and answers a presigned URL with its headers,
  which binds the input's required `archiveSize` and its `archiveChecksum`
  the same way (DV-147).
  infraweave validates neither the OS, the architecture nor the protocol
  versions, because Terraform does.
- **Publish.** Publishing checks that both checksum files and every
  registered platform archive exist, and that each archive's SHA-256 is the
  declared `archiveChecksum`. A missing or mismatched file answers 409 `invalid-state` and
  the version stays `DRAFT`. Publishing does not check the GPG signature.
- **Verify.** `terraformProviderVersionVerify` checks the detached signature
  of `SHA256SUMS` against the version's key with
  `github.com/ProtonMail/go-crypto/openpgp`. It then checks that the file
  lists every registered archive with its checksum. It sets `verifiedAt`, or
  `verificationFailure` with the first failure. It never changes the status.
- **Documentation.** `terraformProviderVersionUploadDocs` takes a base64
  gzipped tarball, on a version of any status, and replaces the version's
  whole documentation. A file's key is its path in the archive. Files are
  classified by path alone, following the Terraform Registry's
  documentation layout (C137; infraweave's choice), one path element below
  each directory:

  | Path | Type |
  |---|---|
  | `index.md` at the root or under `docs/` | `OVERVIEW` |
  | `resources/*`, `docs/resources/*`, `website/docs/r/*` | `RESOURCE` |
  | `data-sources/*`, `docs/data-sources/*`, `website/docs/d/*` | `DATA_SOURCE` |
  | anything else | `UNKNOWN` |

  The archive holds regular files and directories only, each file's path
  relative and inside the archive, no path twice and every file valid
  UTF-8. Anything else, or a limit passed, answers 422 `validation-failed`
  and stores nothing; an archive over `registry.providers.max_docs_size`
  answers 413 `payload-too-large`. The setting bounds this operation's
  request body in place of `server.max_body_bytes`.
- **Reading documentation.** A version lists its files by key with their
  types, and carries the content of its overview, the first by key when it
  has two, or an empty string when it has none. Spacelift's
  `docs.content(key)` takes an argument, so its REST projection leaves it
  out; infraweave serves it as `GET
  /terraform-provider-versions/{terraformProviderVersionId}/docs/content?key=`.
  An unknown key answers 404 `not-found` (C137; infraweave's choice).
- **Action.** `terraformProviderVersionVerify` and
  `terraformProviderVersionUploadDocs` need
  `TERRAFORM_PROVIDER_VERSION_UPDATE` (C138; infraweave's choice).

### GPG keys

- **Public keys only.** `gpgKeyCreate` takes an ASCII-armoured public key.
  An armoured private key block is refused with 422 `validation-failed`, so
  a private key never reaches infraweave. Spacelift accepts one and
  registers the key (DV-146). Public keys are not secret, so `gpg_keys`
  holds no sealed column.
- **Identity.** A key's `id` is the primary key's long key ID, 16 upper-case
  hex characters, matched without regard to case. `signingKeyId` may name
  the primary key or any subkey with the signing capability, resolved to
  the same row. Registering a key already registered in the account,
  revoked or not, answers 409 `already-exists`, and so does a second key
  under a name in use.
- **Revoke.** Revoking blocks new versions signed with the key. Published
  versions keep serving it in `signing_keys`. Revoking a revoked key is
  refused. `gpgKeyUpdate` replaces the description, clearing it when none
  is given, and works on a revoked key. A key is never deleted: there is no
  delete operation.
- **Who.** Only account admins manage keys (decision 0007), and keys
  belong to the account, not a space.

### Sharing

| Layer | Rule |
|---|---|
| Space inheritance | Stacks in the module's space and in inheriting child spaces may consume it |
| Space shares | `moduleShare` replaces the full set of `spaces` and `accounts` in one transaction. An unknown space or account answers 422. A full update (PUT) without `sharedAccounts` removes the account shares, and a partial one (PATCH) keeps them. Admin on the module's space and Write or `SPACE_SHARE_MODULE` on each target space are required |
| Account shares | The `accounts` entries name accounts of the same organization, the one exception to account isolation ([0007](0007-authorization-spaces-and-roles.md#tenancy)). An unknown name, or an account of another organization, answers 422 `validation-failed` naming the entry, with no hint of whether that account exists. Revoking a share hides the module from the consumer at once; a run already in flight finishes with what it has downloaded |
| Public | `modulePublish` is irreversible; the module is then readable anonymously. `terraformProviderSetVisibility` toggles a provider either way |

A consumer of a shared module reads only the `SharedModule` fields and the
source space's `id`, `name` and `parentSpace`, as Spacelift exposes them.

### Features

The registry's operations belong to five capabilities of the feature
catalogue ([0021](0021-capability-scope-and-supersession.md)), each placed
in the seeded tiers that 0021 lists:

| Feature | Kind | Gates | Lowest seeded tier |
|---|---|---|---|
| `modules` | capability | The Modules tag except sharing, and the module protocol | Free |
| `module-sharing` | capability | `moduleShare` and `sharedModulesV2`; requires `modules` | Starter |
| `gpg-keys` | capability | The GPG Keys tag | Free |
| `terraform-providers` | capability | The Terraform Providers tag except creating a provider version, and the provider protocol | Free |
| `terraform-provider-registry` | capability | Creating a provider version: `terraformProviderVersionCreate`, checked before any lookup or validation | Business |

A refused `terraformProviderVersionCreate` says that the tier does not
include publishing provider versions, as Spacelift's refusal does.

The registry defines no limit. A caller whose entitlement lacks the
capability gets the problem types of decision
[0022](0022-api-errors-and-update-semantics.md) on the served API: 403
`feature-disabled` when the operator has switched the feature off, and 403
`feature-not-in-tier` when billing is on and the organization's tier lacks it.
The registry protocols are Terraform's, not infraweave's REST API, so they
answer the same refusals with 403 and a `text/plain` body, `feature
disabled` or `feature not in tier`, which Terraform prints in its error.
While billing is off, only a switch-off refuses.

### Settings

| Setting | Default |
|---|---|
| `registry.modules.max_archive_size` | 64 MiB |
| `registry.providers.max_archive_size` | 512 MiB per platform archive |
| `registry.providers.max_sums_size` | 1 MiB for `SHA256SUMS`, 64 KiB for the signature |
| `registry.providers.max_docs_size` | 10 MiB once decoded from base64; an archive holds at most 1,000 files of at most 1 MiB each |
| `registry.download.mode` | `presigned` |
| `registry.download.url_ttl` | 10m |
| `registry.download.provider_url_ttl` | 1m |

Protocol requests draw from 0003's `standard` cost class.

### Storage

The tables are report 28's `modules`, `module_versions`,
`module_version_consumers` with `module_consumers`, `module_shares`, `terraform_providers`,
`provider_versions`, `provider_version_platforms` and `gpg_keys`, plus
`provider_version_docs (version, key)` holding each file's type and object
key, and five tables for what attaches to a module:
`module_config_elements`, `module_context_attachments`,
`module_policy_attachments`, `module_aws_attachments` and
`module_azure_attachments`. Each of the five holds its module by foreign
key and the context, policy or integration as a plain column.
`module_versions` is unique on `(module, number)` among `PENDING` and
`ACTIVE` rows only, as "No reuse" says, not over every row. Archives, checksum files, signatures and documentation files live in
decision 0005's `modules` store, and the
tables hold their keys and checksums. Spacelift's self-hosted "Modules"
bucket keeps objects indefinitely. infraweave deletes a version's objects
when the version itself is deleted, and a documentation file's also when an
upload replaces it.

## Rationale

- **Spacelift's protocol quirks, not HashiCorp's spec.** Terraform treats an
  empty list and a 404 the same way. Reproducing the captured answers keeps
  Dependabot, Renovate and scripts that probe the registry working as they
  do against Spacelift, and costs nothing.
- **Departure from Spacelift:** `proxy` mode serves archives through the
  installation, where Spacelift serves them from its content network's
  signed URLs alone (DV-149).
- **Presigned object-store URLs by default.** They move archive bytes off
  the `serve` process mode, as Spacelift's CloudFront URLs do. The `proxy` mode covers
  networks where Terraform clients cannot reach the store.
- **Checksums checked at upload.** A checksum bound to the presigned `PUT`,
  or checked when the upload commits, rejects a corrupt upload at the
  source, instead of a later `terraform init` failing on a hash mismatch.
- **Rejected: a separate registry service**, as Terrakube runs one
  ([27 section 4.1](../reference/27-reference-materials.md#41-architecture)). The
  registry shares the module's spaces, RBAC and runs, so splitting it out
  would duplicate authorization. OTF's in-process registry with signed
  downloads is the closer model
  ([27 section 12](../reference/27-reference-materials.md#12-cross-tool-comparison)).
- **Rejected: holding provider signing keys.** Signing on the server would
  let infraweave sign provider releases, but the private key would then
  live beside every other secret. Spacelift deliberately keeps it with the
  publisher.
- **Departure from Spacelift:** discovery and the protocol share one host,
  where Spacelift splits `spacelift.io` from `app.spacelift.io`.
- **Departure from Spacelift:** publishing a provider version checks that
  every uploaded file exists and matches its declared checksum. On
  Spacelift a failed verification blocks neither publishing nor use, so a
  bad upload surfaces only when Terraform installs the provider
  ([15 section 10.5](../reference/15-module-and-provider-registry.md#105-verification)).
- **Departure from Spacelift:** `gpgKeyCreate` refuses an armoured private
  key block, where Spacelift accepts one and registers the key. The
  registry needs only the public half, and refusing the block keeps a
  publisher's signing key from being stored by mistake.
- **Departure from Spacelift:** the inputs that create a provider version
  and register a platform declare the size of each upload beside its
  checksum, where Spacelift's carry the checksum alone. Every URL
  infraweave signs for an upload binds a declared size and SHA-256, so a
  client cannot fill the store, and infraweave's own client and Terraform
  provider send the sizes.

## Constraints

- Spacelift publishes a provider version on Business and above, so its
  answers to draft revoke, documentation classification and the action
  gating verify and docs upload are not observed (C136 to C138). The choices
  marked as infraweave's stand in for them.
- `versionPush` creates a version from a tarball URL. Its purpose is
  undocumented (C131). infraweave fetches the URL with a 64 MiB cap and a
  30-second timeout and treats the result as the version's archive.
- `server.public_url` must be the name that clients write in `source`
  addresses. Changing it breaks existing addresses, because Terraform
  stores the host in the lock file.
- A module's archive is built from the project root only. A module that
  references files outside its project root with `../` fails the same way
  it would from any registry.
- Test cases run under decision 0008. Each is a `TESTING` run that belongs
  to the module and to no stack. A worker pool with no capacity leaves a
  version `PENDING` until its test run is canceled as not picked up, after
  two days by default (decision 0008, C129), which fails the version.

## Verification

- `test/acceptance/features/registry/protocol.feature` (`@postgres`,
  `@objectstore`): discovery document, every status and body in the module
  and provider tables above, lenient version parsing, and anonymous access
  to public modules and providers.
- `test/acceptance/features/registry/modules.feature` (`@postgres`,
  `@objectstore`, `@vcs`, `@terraform`, `@tofu`): a module in a Gitea
  repository with two test cases, one negative, reaches `ACTIVE`. A real
  `terraform init` and `tofu init` then resolve it through the API key
  token form. Yanking leaves the version out of the protocol's list while
  its download still answers, and a shared space gains access.
  A share to another account of the organization lets that account's run
  download the module, revoking it hides the module while an in-flight run
  finishes, and a share naming an account of another organization answers
  422. `registry/modules_delivery.feature` carries one module through all of
  it, from its push to its withdrawal.
- `test/acceptance/features/registry/providers_delivery.feature`
  (`@postgres`, `@objectstore`, `@terraform`, `@tofu`): a GoReleaser-shaped fixture signed with a
  key generated in the test is published through the create, register,
  upload and publish sequence. `terraform init` and `tofu init` then install it with
  signature verification, and revoking the version removes it from
  `versions`.
- Unit tests in `internal/registry`: `TestUnitVersionNumberRules`
  (format, normalization, pre-release, reuse while held),
  `TestUnitVersionSegmentParse`,
  `TestUnitDocsClassification`, `TestUnitVerifyProviderVersion` (a good
  signature, tampered sums, a missing platform, a revoked key) and
  `TestUnitGPGKeyRejectsPrivateKey`.
- The Terraform provider parity oracle of
  [0016](0016-testing-and-acceptance.md) exercises `infraweave_module`,
  `infraweave_version` and `infraweave_terraform_provider`, held to
  Spacelift's `spacelift_module`, `spacelift_version` and
  `spacelift_terraform_provider` in `terraform-schema.json`.
- `test/acceptance/features/tiers/tiers.feature` (billing on): an
  account whose organization is on Starter gets `feature-not-in-tier` from
  `terraformProviderVersionCreate`, naming Business and Enterprise, before
  the provider or the key is looked up, and an account whose organization
  is on Free is served modules, GPG keys, providers and both protocols.

## References

- [15](../reference/15-module-and-provider-registry.md), especially [section 13](../reference/15-module-and-provider-registry.md#13-self-hosted-differences) and [section 5](../reference/15-module-and-provider-registry.md#5-test-cases-and-test-runs).
- [26 section 3](../reference/26-scope-and-tiers.md#3-billingtierfeature): Spacelift's gating values, which [0021](0021-capability-scope-and-supersession.md) maps to the features above.
- [28 section 12.7](../reference/28-data-model.md#127-modules-and-providers): tables.
- [30](../reference/30-open-questions.md#captures-needed): captures C129 to C138.
- HashiCorp's [service discovery](https://developer.hashicorp.com/terraform/internals/remote-service-discovery), [module](https://developer.hashicorp.com/terraform/internals/module-registry-protocol) and [provider](https://developer.hashicorp.com/terraform/internals/provider-registry-protocol) registry protocols.
- [`hashicorp/terraform-config-inspect`](https://github.com/hashicorp/terraform-config-inspect) (MPL-2.0); [`ProtonMail/go-crypto`](https://github.com/ProtonMail/go-crypto) (BSD-3-Clause).
