# Provider registry delivery verification

Delivery gate: [#1837](https://github.com/weaveplatform/infraweave/issues/1837).
Epic: [#1803](https://github.com/weaveplatform/infraweave/issues/1803).
P17b's [plan](plan.md#p17b-provider-registry-and-gpg-keys) sets the exit
criteria; this audit records the executed evidence that they hold at one
tested revision: every operation's success, denial and failure scenarios, a
provider published through the served API and installed by both tools, the
answer recorded for each observation the tickets waited for, and the
registers that follow from them.

## Evidence boundary

The audit rests on executed sources only:

| Source | Revision | Result |
| --- | --- | --- |
| Pull request's quality gate, [#1978](https://github.com/weaveplatform/infraweave/pull/1978) | `8620fa23`, [CI 51436030080](https://github.com/weaveplatform/infraweave/actions/runs/51436030080) | Every applicable job passed: the eight acceptance partitions with **1,937 scenarios / 45,183 steps**, every one passing, the same partitions under certified FIPS, unit tests on three operating systems, lint, and coverage at 95.1% in total with every package at 90% or more |
| Local `make verify-parity` over that run's merged partition reports, which the run's test selection skipped | `8620fa23` | Passed: no record claims more or less than the acceptance results show |

A scenario counts only when it has steps and every one passed.

The provider the scenarios publish is a stand-in: an executable of the
published platform that is no working provider. `terraform init` and `tofu
init` verify, unpack and record a provider without running it, so nothing
here shows a run that plans with one.

## Operation matrix

Each operation has passing `@case:success`, `@case:denial` (403, or the
not-found answer that hides what the caller cannot read) and `@case:failure`
scenarios at the tested revision. The counts are passing scenarios that name
the operation with `@op:`.

| Group | Operation | Success | Denial | Failure |
| --- | --- | ---: | ---: | ---: |
| GPG Keys | `gpgKeys` | 2 | 1 | 1 |
| | `gpgKeyCreate` | 4 | 1 | 2 |
| | `gpgKeyUpdate` | 1 | 1 | 1 |
| | `gpgKeyPatch` | 1 | 1 | 1 |
| | `gpgKeyRevoke` | 1 | 1 | 1 |
| Providers | `terraformProviders` | 2 | 1 | 1 |
| | `terraformProvider` | 1 | 1 | 1 |
| | `terraformProviderCreate` | 4 | 1 | 1 |
| | `terraformProviderUpdate` | 1 | 1 | 1 |
| | `terraformProviderPatch` | 1 | 1 | 1 |
| | `terraformProviderDelete` | 3 | 1 | 1 |
| | `terraformProviderSetVisibility` | 4 | 1 | 1 |
| Provider versions | `terraformProviderVersion` | 2 | 1 | 1 |
| | `terraformProviderVersionCreate` | 4 | 2 | 2 |
| | `terraformProviderVersionUpdate` | 3 | 1 | 1 |
| | `terraformProviderVersionPatch` | 1 | 1 | 1 |
| | `terraformProviderVersionDelete` | 1 | 1 | 2 |
| | `terraformProviderVersionPublish` | 3 | 1 | 3 |
| | `terraformProviderVersionRevoke` | 3 | 1 | 1 |
| | `terraformProviderVersionRegisterPlatformV2` | 4 | 1 | 2 |
| | `terraformProviderVersionVerify` | 3 | 1 | 3 |
| | `terraformProviderVersionUploadDocs` | 3 | 1 | 2 |
| | `terraformProviderVersionDocsContent` | 1 | 1 | 1 |
| | `terraformProviderVersionArtifactDownloadUrl` | 3 | 1 | 1 |
| VCS provider lists | `providers` | 3 | 1 | 1 |
| | `providersInSpace` | 2 | 1 | 1 |

The protocol's operations, counted alike. Discovery takes no input, so it has no
failure of its own:

| Group | Operation | Success | Denial | Failure |
| --- | --- | ---: | ---: | ---: |
| Provider protocol | `registryDiscovery` | 5 | 1 | 0 |
| | `registryProviderVersions` | 6 | 4 | 1 |
| | `registryProviderDownload` | 8 | 5 | 3 |
| | `registryFileDownload` | 6 | 7 | 1 |

The features that carry them, at the tested revision:

| Feature | Scenarios | Steps |
| --- | ---: | ---: |
| `registry/gpg_keys.feature` | 10 | 198 |
| `registry/providers.feature` | 45 | 1274 |
| `registry/providers_delivery.feature` | 4 | 146 |
| `registry/protocol.feature` | 83 | 1063 |
| `vcs/providers.feature` | 4 | 81 |

## Integrated proof

`registry/providers_delivery.feature` runs on two `infraweave all` servers
over one PostgreSQL database and one object store, behind an HTTPS front that
is the registry host. Each outline runs once with a real `terraform init` and
once with a real `tofu init`, in a container with an empty workspace and no
plugin cache.

- **Published, installed and revoked.** The scenario packs the stand-in as
  `terraform-provider-widgets_v1.2.0`, writes its checksum file and signs that
  with a key it generates. It then sends the requests of Spacelift's
  publishing client in that client's order: the key's public half, the
  provider, a draft version, the checksum file and signature, the platform and
  its archive, the verification, the changelog as the description, the
  documentation and the publication. A space reader's API key token installs
  version 1.2.0; the installed file is the packed binary byte for byte and
  `.terraform.lock.hcl` holds `zh:` and the archive's SHA-256. After the
  provider is made public, a workspace with no credential installs it alike.
  After the version is revoked, the tool exits 1 naming the provider's address
  and installs nothing.
- **Signed by another key.** The same flow with a signature by a key that is
  not the version's publishes, as decision 0014 lets it (DV-053). The
  verification answers a `verificationFailure`, and the tool exits 1 and
  installs nothing.

The served API refuses a member it does not know, so the passing flow also
shows that no member beyond Spacelift's and the three declared sizes (DV-147)
is needed.

## Observation matrix

An answer accepted as unobtainable leaves infraweave's own choice, whose
parity with Spacelift is unverified.

| Question | Recorded answer | Ticket | Asserted by |
| --- | --- | --- | --- |
| C330 who lists GPG keys | Unobtainable; maintainer decision 2026-12-21: `ACCOUNT_ADMIN`, as for the four writes | [#1829](https://github.com/weaveplatform/infraweave/issues/1829) | *A caller without the right to list keys lists none* |
| C331 one key in two accounts | Unobtainable; maintainer decision 2026-12-21: unique per account | [#1829](https://github.com/weaveplatform/infraweave/issues/1829) | The store's test of the registry domain |
| C332 two keys in one block | Observed 2026-12-21: the first is registered and the second ignored | [#1829](https://github.com/weaveplatform/infraweave/issues/1829) | The key parser's test, over an armour of two keys |
| C333 changing visibility | Observed 2026-12-21 for a private provider made private again. Making one public, private again, and any tier rule: unobtainable; maintainer decision 2026-12-21, the value is set either way | [#1830](https://github.com/weaveplatform/infraweave/issues/1830) | *A space admin makes a provider public and private again*; *Visibility of an unknown provider, without a value, or set again is refused* |
| C334 moving a provider | Unobtainable; maintainer decision 2026-12-21: `TERRAFORM_PROVIDER_CREATE` in the target space | [#1830](https://github.com/weaveplatform/infraweave/issues/1830) | *A space admin describes, labels and moves a provider* |
| C335 order of the list | Observed 2026-12-21: by type | [#1830](https://github.com/weaveplatform/infraweave/issues/1830) | *A space admin creates a provider and lists it by its type* |
| C336 to C339 the VCS provider lists of a child space, of other integrations, for a caller who is no admin and with no integration | Unobtainable; maintainer decision 2026-12-21: a space lists `GIT`, `SHOWCASE` and the provider of each integration in a space it reads, a named GitHub App as `GITHUB_ENTERPRISE`; a caller is answered for the spaces it can read | [#1831](https://github.com/weaveplatform/infraweave/issues/1831) | `vcs/providers.feature` |
| C369 to C375 numbers, signing keys, a taken number, a platform registered again, who publishes, deleting a provider with versions, a lower tier | Unobtainable; accepted by the maintainer 2026-12-23 | [#1833](https://github.com/weaveplatform/infraweave/issues/1833) | `registry/providers.feature`, the draft, platform and deletion scenarios |
| C136 refused status changes | Unobtainable; accepted by the maintainer 2026-12-23: revoking a draft or a revoked version, or deleting a revoked one, answers 409 | [#1834](https://github.com/weaveplatform/infraweave/issues/1834) | *Revoking a draft, a revoked version or an unknown version is refused*; *A published or revoked version takes no new platform and cannot be deleted* |
| C376 to C379 what a verification reads, what a publication requires, the artifacts and the latest version | Unobtainable; accepted by the maintainer 2026-12-23 | [#1834](https://github.com/weaveplatform/infraweave/issues/1834) | *A version signed by another key, missing an archive line or unknown fails verification*; *Publishing while a file is missing or mismatched is refused, and the version stays a draft* |
| C137 documentation | Unobtainable; accepted by the maintainer 2026-12-23: files are typed by path, a second upload replaces the first, every status takes one, an unknown key answers 404 | [#1835](https://github.com/weaveplatform/infraweave/issues/1835) | *A publisher uploads a version's documentation and reads it classified*; *A documentation file that does not exist, or no key, is refused* |
| C138 the action for verifying and for documentation | Observed 2026-12-23: Spacelift's `Action` enum has none for either. Which one it asks for is unobtainable; accepted by the maintainer 2026-12-23: `TERRAFORM_PROVIDER_VERSION_UPDATE` | [#1834](https://github.com/weaveplatform/infraweave/issues/1834), [#1835](https://github.com/weaveplatform/infraweave/issues/1835) | *A role holding only the verifying action verifies, and a reader does not*; *A role holding only the documenting action uploads documentation, and a reader does not* |
| C135 a public provider | Observed 2026-12-23: `versions` and a download answer 200 with no credential | [#1836](https://github.com/weaveplatform/infraweave/issues/1836) | *A public provider is listed and downloaded as Spacelift serves one, and not after it is private again*; the integrated proof |
| C385, C386 an unknown provider, a bearer that is no credential and an unserved path | Observed 2026-12-23 | [#1836](https://github.com/weaveplatform/infraweave/issues/1836) | *A provider answers 401 without a credential and 404 when it is unknown*; *Every other path under the provider protocol is not found* |
| C387 a credential that does not reach the provider | Open: observed 2026-12-23 for a run; a key of another account, or of one with no role on the space, is not observed. infraweave answers 404 to both | [#1836](https://github.com/weaveplatform/infraweave/issues/1836) | *A run is not served a provider its stack's space does not reach* |
| C388 a draft and a revoked version | Open: the published answers are observed 2026-12-23; whether a draft or a revoked version is listed or downloads is not. infraweave does neither | [#1836](https://github.com/weaveplatform/infraweave/issues/1836) | *A reader lists a provider's published versions by number, and no draft or revoked one*; *A package that is not published for the platform answers 404* |
| C389 the file URLs' lifetime | Observed 2026-12-23: about a minute | [#1836](https://github.com/weaveplatform/infraweave/issues/1836) | *A provider's file URLs live registry.download.provider_url_ttl and a module's do not* |

Observed on 2026-12-19 and gated by none of them:

| Behaviour | Asserted by |
| --- | --- |
| GPG keys are registered, described and revoked by an account admin | `registry/gpg_keys.feature` |
| A provider is created, updated and deleted, and its type is free again at once | *A provider's type is lowercase letters and digits, once per account*; *A space admin deletes a provider and reuses its type*; *Deleting a provider twice, or under a stale ETag, is refused* |
| A tier below Business refuses creating a version | `tiers/tiers.feature`: *Free refuses publishing a provider version before it looks anything up* |
| The protocol answers 401 without a credential, 404 for an unknown provider and an empty list for one with no version | *A provider answers 401 without a credential and 404 when it is unknown*; `tiers/tiers.feature`: *Free serves the provider protocol* |
| The two VCS provider lists for one GitHub integration | `vcs/providers.feature`: *An account lists the providers Spacelift lists for one GitHub integration* |

## Registers

- `api/parity-baseline.deploy.json` accepts no GPG Keys or Terraform
  Providers operation as missing.
- `docs/data/capabilities.json`: `tag:GPG Keys` and `tag:Terraform Providers`
  are `implemented`, which `specref parity --states --check` confirms over the
  merged partition reports. `resource:spacelift_terraform_provider` stays
  `missing`; its scenarios are P24's.
- `docs/data/features.json` places `gpg-keys` and `terraform-providers` at
  Free and `terraform-provider-registry` at Business; [tiers](tiers.md) is
  generated from it.
- `docs/data/deviations.json`: DV-053 (publishing checks the declared files),
  DV-146 (a private key block is refused) and DV-147 (declared sizes) describe
  the served behaviour.
- `docs/data/open-questions.json`: C387 and C388 are open; the other questions
  above are resolved.

## Remaining boundaries

- The `infraweave_terraform_provider` resource is P24's.
- `infraweavectl`'s provider commands are P24b's.
- The console's Providers and GPG Keys drawers are P24c's.
- The epic stays open until the maintainer closes it; child closure and this
  audit do not close it.
