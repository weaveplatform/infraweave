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
| `GET` | `/terraform-login`, `POST /terraform/token` | `login.v1` authorization code flow, served by `access` (decision 0006 issues the token) |
| `GET` | `/registry/modules/v1/{namespace}/{name}/{provider}/versions` | Module versions |
| `GET` | `/registry/modules/v1/{namespace}/{name}/{provider}/{version}/download` | 204 with `X-Terraform-Get` |
| `GET` | `/registry/providers/v1/{namespace}/{type}/versions` | Provider versions |
| `GET` | `/registry/providers/v1/{namespace}/{type}/{version}/download/{os}/{arch}` | Provider package metadata |
| `GET` | `/registry/files/{token}` | A signed file download, in `proxy` mode only |

`registry` serves the routes under `/registry/`. `access` serves the two
`login.v1` routes. `internal/app` serves the discovery document, which it
assembles from what each domain contributes. All of them are described in
`api/src/registry/`.

Any other path under `/registry/modules/v1/` or `/registry/providers/v1/`,
including the module root, the namespace, `search` and the latest-version
download, answers 404 with `{"errors":[{"message":"not found"}]}`.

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
- **Providers.** `versions` and a download without credentials answer 401
  with the `text/plain` body `unauthorized` and no `WWW-Authenticate`
  header, even for an unknown provider. With credentials but no access it
  answers 404, as for an unknown provider. A readable provider with no
  published version answers 200 with an empty `versions` array.
- **Public providers** answer without credentials. This is infraweave's
  choice while capture C135 is open, and it follows from `public` meaning
  "usable by anyone".

### Module protocol

- **Versions.** 200 with
  `{"modules":[{"source":"<ns>/<name>/<provider>","versions":[...]}]}`.
  Each version carries `version` plus the `root` and `submodules` provider
  dependencies from the version's parsed metadata, as Spacelift's capture
  shows. An unknown module answers 200 with an empty `versions` array.
- **Listed versions.** Only versions whose state is `ACTIVE` and which are
  not yanked. `PENDING` and `FAILED` versions are left out. So are yanked
  ones, which matches the gaps in Spacelift's captured list (C132, C133).
- **Download.** 204 with `X-Terraform-Get: <signed URL>` and no body.
- **Version segment.** Parsed leniently. `9.1` and `v9.1.0` resolve to
  `9.1.0`. A segment that names no listed version answers 404 with the
  `text/plain` body `404 page not found`. A segment that is not a version
  answers 400 with `invalid module version: "<segment>"`.
- **Archive.** A gzipped tarball of the module's project root at the
  version's commit, with entries at the archive root and no wrapping
  directory. It is built once, when the version is created: the server
  fetches the version's commit with Git over the repository's HTTPS URL,
  with the credential the `vcs` domain supplies
  ([0012](0012-vcs-integration-model.md#source-access-for-runs)), bounded by
  `registry.modules.max_archive_size` and a time limit, and packs the
  project root. Reaching a repository through a VCS agent pool is P19b's
  ([plan](../../implementation/plan.md#p19b-vcs-agent-pools-and-other-source-providers)).
  It is stored in decision
  0005's `modules` store, under `<account>/<module ulid>/<ULID>`.
- **`lastPulledAt`.** Updated on download, at most once a minute per
  version, so that a busy module does not write on every `terraform init`.

### Provider protocol

- **Versions.** 200 with `{"versions":[{"version","protocols","platforms":[{"os","arch"}]}]}`,
  listing `PUBLISHED` versions only.
- **Download.** 200 with `protocols`, `os`, `arch`,
  `filename` (`terraform-provider-<type>_<version>_<os>_<arch>.zip`),
  `download_url`, `shasums_url`, `shasums_signature_url`, `shasum` (the
  registered `archiveChecksum`) and
  `signing_keys.gpg_public_keys[]` (`key_id`, `ascii_armor`) from the
  version's GPG key. An unknown version or platform answers 404.

### Signed file URLs

Terraform downloads archives, checksums and signatures without credentials,
so every file URL the registry hands out is signed and short-lived.

| `registry.download.mode` | URL | Used when |
|---|---|---|
| `presigned` (default) | A signed `GET` URL from the object store driver's `SignURL` (decision 0005); on `fs` it points at infraweave's own `/blobs/{token}` | Terraform clients can reach the store's endpoint |
| `proxy` | `<base>/registry/files/<token>`, where the token names the object key and expiry and carries an HMAC-SHA256 under `crypt.DeriveKey("registry-file-url")` of decision 0013, as 0010's state upload tokens do | A store that Terraform clients cannot reach |

`registry.download.url_ttl` sets the lifetime, default 10 minutes, close to
the roughly ten minutes Spacelift's signed URLs live. An expired or forged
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
| none | A tracked commit with a new `module_version`, `versionCreate`, `versionPush`, or a push policy `module_version` with `track` | `PENDING` |
| `PENDING` | Every test run finishes as expected, or the module has no test cases | `ACTIVE` |
| `PENDING` | A test run ends otherwise, or the archive cannot be built | `FAILED` |
| `FAILED` | `versionTrigger` | `PENDING`, then as above (C130; infraweave's choice) |
| any | `versionYank(note)` | Same state; `yanked`, `yankedBy` and `yankNote` set; permanent |
| any | `versionAnnotate(notes)` | Same state; `notes` set |
| any | `versionDelete` | Deleted; refused with 409 `invalid-state` while an Intent module deployment uses it |

- **Test outcome.** A test case passes when its `TESTING` run reaches
  `FINISHED`. A `negative` test case passes when its run ends `FAILED` in
  planning or applying and its destroying phase succeeds. Report 15 leaves
  that inversion open, so this rule is infraweave's.
- **Number format.** `^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`.
  Pre-release and build suffixes are rejected.
- **No reuse.** A unique partial index on `module_versions (module, number)
  WHERE state IN ('PENDING', 'ACTIVE')` refuses a number that is in use or
  succeeded. A `FAILED` number may be reused, and the failed row is kept.
- **No skipping.** Once a module has a non-failed version, a new number
  `X.Y.Z` needs a predecessor among its non-failed versions, yanked ones
  included:

  | New number | Predecessor required |
  |---|---|
  | `X.Y.Z`, `Z > 0` | `X.Y.(Z-1)` |
  | `X.Y.0`, `Y > 0` | any `X.(Y-1).*` |
  | `X.0.0`, `X > 0` | any `(X-1).*.*` |

  A module's first version may take any number, so history can be imported
  tag by tag. The table is derived from the documented example
  ([15 section 6.4](../reference/15-module-and-provider-registry.md#64-numbering-rules)).
  A refused number answers 422 `validation-failed` (decision 0022),
  whose detail names the rule.
- **Metadata.** The server parses the archive with
  `github.com/hashicorp/terraform-config-inspect`, an MPL-2.0 library used
  unmodified as a dependency, which MPL permits. `tfconfig.LoadModule` reads
  one directory, so the server calls it on the project root and on each
  `modules/*` and `examples/*` directory, which yields the root module,
  submodules and examples with inputs, outputs, dependencies, provider
  dependencies and resources. A module that needs symbolic links resolved
  or a runner image to parse gets a `PARSE` run instead, executed under
  decision 0008, and `metadataParsingRun` names it.
- **Consumers.** The worker reports the module sources and versions that
  initialization resolved (from `.terraform/modules/modules.json`), and
  `module_version_consumers` records them for `Version.consumers`,
  `consumerCount` and the trigger policy's `stacks` input. A row holds the
  consuming stack's ID as a plain column under a hold through `stacksapi`,
  which is why `registry` imports `stacks`. The stack view's
  `moduleVersionsUsed` reads the rows through
  `stacksapi.ModuleVersionsUsed`, a back edge `registry` implements.
- **Events.** Every state change appends a typed `module_version` event,
  `registryapi.VersionUpdated`, to the outbox in the change's transaction
  ([0015](0015-events-notifications-webhooks-audit.md)). The notification
  policies that read it arrive with the notification sinks. Reaching
  `ACTIVE` also evaluates the module's trigger policies (decision 0009).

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
module's row.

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
  `<account>/<provider version ulid>/<ULID>`. Each
  URL binds the declared `shaSumsFileSHA` or `signatureFileSHA` as decision
  0005's signed URLs do: on `s3` as `x-amz-checksum-sha256`, converted from
  hex to the base64 form S3 expects, so the store refuses a body that does
  not match; on the other drivers the upload's commit reads the object back
  and compares it.
- **Register platform.** Only `terraformProviderVersionRegisterPlatformV2`
  is served. The V1 form is superseded
  ([0021](0021-capability-scope-and-supersession.md)). It is idempotent per
  `(version, os, arch)` and answers a presigned URL with its headers.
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
  gzipped tarball. Files are classified by path, following the Terraform
  Registry's documentation layout, while capture C137 is open:

  | Path | Type |
  |---|---|
  | `index.md` at the root or under `docs/` | `OVERVIEW` |
  | `resources/*`, `docs/resources/*`, `website/docs/r/*` | `RESOURCE` |
  | `data-sources/*`, `docs/data-sources/*`, `website/docs/d/*` | `DATA_SOURCE` |
  | anything else | `UNKNOWN` |

### GPG keys

- **Public keys only.** `gpgKeyCreate` takes an ASCII-armoured public key.
  An armoured private key block is refused with 422 `validation-failed`, so a private key never
  reaches infraweave, which is the property Spacelift relies on by leaving
  GPG keys out of its Terraform provider. Public keys are not secret, so
  `gpg_keys` holds no sealed column.
- **Identity.** A key's `id` is the primary key's long key ID, 16 upper-case
  hex characters. `signingKeyId` may name the primary key or any subkey
  with the signing capability, resolved to the same row. Registering a key
  already registered in the account answers 409 `already-exists`.
- **Revoke.** Revoking blocks new versions signed with the key. Published
  versions keep serving it in `signing_keys`. `gpgKeyUpdate` changes only
  the description.
- **Who.** Only account admins manage keys (decision 0007), and keys
  belong to the account, not a space.

### Sharing

| Layer | Rule |
|---|---|
| Space inheritance | Stacks in the module's space and in inheriting child spaces may consume it |
| Space shares | `moduleShare` replaces the full set of `spaces` and `accounts` in one transaction. Admin on the module's space and Write or `SPACE_SHARE_MODULE` on each target space are required |
| Account shares | The `accounts` entries name accounts of the same organization, the one exception to account isolation ([0007](0007-authorization-spaces-and-roles.md#tenancy)). An unknown name, or an account of another organization, answers 422 `validation-failed` naming the entry, with no hint of whether that account exists. Revoking a share hides the module from the consumer at once; a run already in flight finishes with what it has downloaded |
| Public | `modulePublish` is irreversible; the module is then readable anonymously. `terraformProviderSetVisibility` toggles a provider either way |

A consumer of a shared module reads only the `SharedModule` fields and the
source space's `id`, `name` and `parentSpace`, as Spacelift exposes them.

### Features

The registry's operations belong to three capabilities of the feature
catalogue ([0021](0021-capability-scope-and-supersession.md)), each placed
in the seeded tiers that 0021 lists:

| Feature | Kind | Gates | Lowest seeded tier |
|---|---|---|---|
| `modules` | capability | The Modules tag except sharing, and the module protocol | Starter |
| `module-sharing` | capability | `moduleShare` and `sharedModulesV2`; requires `modules` | Starter |
| `terraform-provider-registry` | capability | The Terraform Providers and GPG Keys tags, and the provider protocol | Business |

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
| `registry.providers.max_docs_size` | 10 MiB decoded, at most 1,000 files, 1 MiB each |
| `registry.download.url_ttl` | 10m |

Protocol requests draw from 0003's `standard` cost class.

### Storage

The tables are report 28's `modules`, `module_versions`,
`module_version_consumers`, `module_shares`, `terraform_providers`,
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
only when the version itself is deleted.

## Rationale

- **Spacelift's protocol quirks, not HashiCorp's spec.** Terraform treats an
  empty list and a 404 the same way. Reproducing the captured answers keeps
  Dependabot, Renovate and scripts that probe the registry working as they
  do against Spacelift, and costs nothing.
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
- **Departure from Spacelift:** the protocol's 404 bodies are served as
  `application/json`, where Spacelift labels the same JSON `text/plain`.
- **Departure from Spacelift:** yanked versions are neither listed nor
  downloadable, even by an exact pin. This stays a departure until capture
  C132 shows what Spacelift does.

## Constraints

- Captures C129 to C138 may change the choices marked as infraweave's: the
  retest path, yanked downloads, draft revoke, documentation
  classification, the action gating verify and docs upload, and public
  provider access.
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
  to the module and to no stack. A worker pool with no capacity leaves
  a version `PENDING` until the run's own timeout applies.

## Verification

- `test/acceptance/features/registry/protocol.feature` (`@postgres`,
  `@objectstore`): discovery document, every status and body in the module
  and provider tables above, lenient version parsing, and anonymous access
  to public modules and providers.
- `test/acceptance/features/registry/modules.feature` (`@postgres`,
  `@objectstore`, `@vcs`, `@terraform`, `@tofu`): a module in a Gitea
  repository with two test cases, one negative, reaches `ACTIVE`. A real
  `terraform init` and `tofu init` then resolve it through the API key
  token form. Yanking hides the version, and a shared space gains access.
  A share to another account of the organization lets that account's run
  download the module, revoking it hides the module while an in-flight run
  finishes, and a share naming an account of another organization answers
  422.
- `test/acceptance/features/registry/providers.feature` (`@postgres`,
  `@objectstore`, `@terraform`): a GoReleaser-shaped fixture signed with a
  key generated in the test is published through the create, register,
  upload and publish sequence. `terraform init` then installs it with
  signature verification, and revoking the version removes it from
  `versions`.
- Unit tests in `internal/registry`: `TestUnitVersionNumberRules`
  (format, reuse, skipping, first version), `TestUnitVersionSegmentParse`,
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
  `terraformProviderCreate` and a `text/plain` 403 from the provider
  protocol, naming Business and Enterprise.

## References

- [15](../reference/15-module-and-provider-registry.md), especially [section 13](../reference/15-module-and-provider-registry.md#13-self-hosted-differences) and [section 5](../reference/15-module-and-provider-registry.md#5-test-cases-and-test-runs).
- [26 section 3](../reference/26-scope-and-tiers.md#3-billingtierfeature): Spacelift's gating values, which [0021](0021-capability-scope-and-supersession.md) maps to the features above.
- [28 section 12.7](../reference/28-data-model.md#127-modules-and-providers): tables.
- [30](../reference/30-open-questions.md#captures-needed): captures C129 to C138.
- HashiCorp's [service discovery](https://developer.hashicorp.com/terraform/internals/remote-service-discovery), [module](https://developer.hashicorp.com/terraform/internals/module-registry-protocol) and [provider](https://developer.hashicorp.com/terraform/internals/provider-registry-protocol) registry protocols.
- [`hashicorp/terraform-config-inspect`](https://github.com/hashicorp/terraform-config-inspect) (MPL-2.0); [`ProtonMail/go-crypto`](https://github.com/ProtonMail/go-crypto) (BSD-3-Clause).
