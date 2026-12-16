# Public runner environments

| Kind | GHCR package | Immutable release tag |
|---|---|---|
| Terraform / Terragrunt | `ghcr.io/weaveplatform/infraweave-runner-terraform` | `<terraform-version>-r<N>` |
| OpenTofu | `ghcr.io/weaveplatform/infraweave-runner-opentofu` | `<tofu-version>-r<N>` |
| Pulumi | `ghcr.io/weaveplatform/infraweave-runner-pulumi` | `<pulumi-version>-r<N>` |
| Ansible | `ghcr.io/weaveplatform/infraweave-runner-ansible` | `<ansible-core-version>-r<N>` |
| Acceptance test support | `ghcr.io/weaveplatform/infraweave-runner-test-support` | `r<N>` |

Each package is public, linked to this repository and provides Linux AMD64
and ARM64. Standard GHCR public pulls need no login. Project consumers use
the index digests in `images.lock.json`, also generated into
`internal/platform/runnerimages/images.gen.go`. A readable tag identifies
the cohort and image revision; the digest identifies its exact content.

Terraform and OpenTofu images include their pinned official stable CLI at
`/bin/terraform` or `/bin/tofu`, verified against the architecture's source-pinned
SHA-256 during the build. Their release tag names the installed CLI version.
The installed binaries run with `skipVendorBinaryDownload: true`; no launcher
download or tool mount is needed. Runs that request a different version retain
the signed-download and read-only mount path, which overrides that same binary
path. Terragrunt uses the Terraform image with its requested tools.
Pulumi includes its CLI/language hosts, Node/npm and Python/pip. Go/.NET
programs can use derived images. Ansible includes hash-pinned ansible-core
and dependencies, and the `infraweave` aggregate callback. The runner
enables it with `ANSIBLE_CALLBACKS_ENABLED=infraweave` and sets
`INFRAWEAVE_ANSIBLE_RECORD`. Its JSONL contains task metadata and recap
counts, without module results or diffs. Test support is a separate
shell-free filesystem; tests mount current-source application/forwarder
executables. These environments are independently usable while complete
Pulumi/Ansible stack backends retain their separate implementation owners.

## Build, validate, release

`versions.json` holds the pinned base, tested/baked tool versions, artifact
checksums, historical compatibility cohorts and image revision. Advance
the revision for a recipe, base or package rebuild. `infraweave-image runner
generate` updates Dockerfile pins and shared Go constants; `--check` detects
drift. The images are the `runner-<kind>` targets of `deploy/docker-bake.hcl`.

```sh
go run ./tools/infraweave-image runner generate
go run ./tools/infraweave-image bake runner-ansible --registry infraweave.test --tag local --platform linux/arm64 --load
go run ./tools/infraweave-image runner contract ansible infraweave.test/infraweave-runner-ansible:local --platform linux/arm64
```

On a pull request the required quality gate builds only the runner images
the change selects, each when its own `runner-<kind>/` directory,
`contract.sh`, `tests/`, the bake file, the image tool or `versions.json`
in a key other than `revision` changes: a tool version can ship in
several images, so a change to it builds them all, while the `revision`
every recipe change advances builds none of its own. Any other file the
recipe hashes that none of those holds, or a `versions.json` whose
`revision` does not advance, builds every runner image, so the revision
check runs on every recipe change.
`infraweave-lab plan` prints the matrix of the selected images'
candidates. The gate
builds each candidate once per platform in its own daemon job, then runs
the actual tool contract in that candidate.
ARM64 on an AMD64 host uses QEMU. Normal acceptance suites pull missing
committed digest pins, reuse cached images and remove owned containers.
Closing one suite retains the shared image cache for the next suite.

`runner-images.yml` publishes immutable previews from trusted main. It
requires real tool execution on both platforms, public visibility and
repository association, anonymous pulls using an empty Docker auth
configuration, SPDX SBOMs, SLSA provenance tied to the recipe/source, and
Sigstore signatures. A bounded real-GHCR promotion canary uses preview tags
to prove exact copies, duplicate idempotence and immutable-tag/evidence
refusal before main writes readable release tags. Its preview tags are
retained as verification evidence alongside the shared indexes. Main promotes
those exact indexes to readable tags
without rebuilding them. A successful release opens `deps/runner-image-pins`
using the org App, so required CI runs before consumers change. A failed
gate leaves consumer pins unchanged. Full release tags cannot be replaced.

Each step is an `infraweave-image` command. `runner matrix` lists the
candidates and `runner lock-reusable` reports whether the committed lock
already records the current recipe, in which case nothing is rebuilt.
`bake runner-<kind> --push` builds each candidate, `runner contract` tests
both platforms of the pushed digest, and `runner record` writes the
candidate lock. `runner verify-candidate` checks the attestations and
anonymous pulls, `runner accept-promotion` runs the real-GHCR canary, and
`runner promote` checks every image before it writes any release tag.
`runner generate` and `pull-request` open the pin PR.

For a transient verification, promotion or pin-PR failure, rerun the failed
jobs of the original publication run. Successful build jobs' metadata is
retained, so the retry uses the same tested digests and cannot replace a
partially promoted immutable tag with a rebuilt image. A changed recipe
needs a new revision; wait for the preceding publication/pin PR to finish.

Verify a released index with the main workflow identity:

```sh
cosign verify \
  --certificate-identity https://github.com/weaveplatform/infraweave/.github/workflows/runner-images.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/weaveplatform/infraweave-runner-terraform@sha256:<index-digest>
```

Bootstrap previews record their feature-branch identity, then main signs
the same digest again before promotion. Package administrators must check
public visibility on first publication; the publisher refuses a private
or unlinked package. GitHub's current public-package terms are documented
in [GHCR](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)
and [billing](https://docs.github.com/en/billing/concepts/product-billing/github-packages).

## Upstream updates and rollback

`runner-images-upstream.yml` discovers new stable Terraform, OpenTofu,
Terragrunt, Pulumi and ansible-core releases daily. `upstream.json` records
the bootstrap boundary and seen versions. Stable backports after that
boundary are included as additional compatibility/release cohorts; old
release history is not backfilled. The newest cohort remains the default.
Weekly/manual rebuilds refresh the base and packages and advance the image
revision. Input PRs use `deps/runner-image-inputs`; duplicate discoveries
produce no change. Failed lookups finish before build inputs are written.
An unpublished input change blocks another automatic update until its
publication and pin PR finish.

The workflow runs `infraweave-image runner refresh` (`--rebuild` for the
weekly rebuild) and then `infraweave-image pull-request`. To check the
selected versions against the official checksums without changing a file:

```sh
GH_TOKEN=$(gh auth token) go run ./tools/infraweave-image runner refresh --verify-upstreams
```

Published output records and digest pins are distinct from build inputs.
The pin PR cannot trigger a recipe rebuild loop. The App's input and pin
PRs wait for a maintainer and go through the same required quality gate
and squash merge as dependency updates. No mutable alias is used by the project.
An identical update already present in an open App PR makes no new commit,
push or CI restart.

To roll back, restore a retained `images.lock.json` and run
`go run ./tools/infraweave-image runner generate` in a reviewed PR. Warm hosts
select the restored exact digest. Existing explicit runtime, stack,
account and launcher image overrides keep their precedence and run-spec
resume semantics. Released digests/evidence are retained; no registry
garbage collection is enabled.

The image contracts cover offline installed Terraform/OpenTofu plan/apply/destroy,
older mounted-version compatibility,
Terragrunt plans, real Node/Python Pulumi provider programs with local
state, and local Ansible check/apply/failure/no_log/rescue/recap. The
application acceptance suite additionally proves the launcher's signed
tool downloads and mounts, default/override selection, shared-owner
lifecycle, warm-cache selection and rollback.
