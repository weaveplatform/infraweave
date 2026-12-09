# Deployed target on Docker services

## What it proves

That the server image a release ships behaves as the process target does,
reached only through its public paths. The `deployed` suite runs the
`@target:deployed` features against a server container from the pull
request's server image, on `local-docker-services`, at no cloud
cost.

**Kind.** `TestE2E`, on the runner: `TestE2EFeatures` runs the feature
files against the deployed target the manifest describes.

## Trigger and cadence

Pull requests the plan selects it for, and locally. A push to `main` runs
no tests.

## Selection

| Where | What runs |
|---|---|
| Pull request | the `deployed` suite when `infraweave-lab plan` selects it: a package its map entry covers, a `@target:deployed` feature, the suite file, the `local-docker-services` root, the `localdockerservices` package or `internal/devtools/lab/deployedserver` changes, or the plan selects the server image (its definition, the server binary or a package the binary links) |
| Push to `main`, nightly, weekly | nothing |

## Platform and prerequisites

`ubuntu-latest` with Docker, Go and the pinned Terraform. The
`local-docker-services` root, `test/terraform/local-docker-services`, applies
PostgreSQL, RustFS and TLS Gitea for every suite, and for the `deployed`
suite Dex and a server container beside them, each labelled with the
run's owner. Nothing is optional.

The run builds the server image itself, from the released
`deploy/infraweave-image/server.Dockerfile`, around a binary built as a
release is (`GOFIPS140=certified`, static, `-trimpath`) with `-cover
-coverpkg=github.com/weaveplatform/infraweave/...`, which instruments
`cmd/infraweave`'s main package with the rest. The image is tagged
`infraweave.test/server:<owner>`, labelled with the owner and named to
the root by its ID; nothing is pulled. The server container runs `infraweave
all` on the suite's network: PostgreSQL at `postgres`, the object store at
`objectstore` with the bucket the run creates before the server starts, a
local KEK, one operator key, `vcs.ca_file` and `SSL_CERT_FILE` naming the
run's CA, and `GOCOVERDIR=/tmp`.

The server listens on plain HTTP, as behind a deployment's ingress. Its
public URL is the run's front: an HTTPS listener `infraweave-lab` opens on
loopback under a certificate the run's CA signs, which proxies to the
container's published API port. The front lives as long as the run, so
`infraweave-lab up` refuses `deployed-server-journeys` and names `run`.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile deployed-server-journeys --directory <new dir>
```

`infraweave-lab run` writes the deployment manifest and runs
`TestE2EFeatures` with `INFRAWEAVE_LAB_MANIFEST` naming it. Without the
manifest, `TestE2EFeatures` fails, naming it.

## System under test

One deployed `infraweave` server at its URL, TLS verified, onboarded
through the public API. Onboarding alone signs in through Dex: it signs
the test user in, as a customer would, creates the organization, the
account and one run space, and writes the tenants' key files. Scenarios
authenticate with those key files only, and create everything in the run
space.

Dex's issuer, `https://dex:5556`, is one address for both sides. The
server resolves `dex` on the suite's network. Onboarding on the host dials
Dex's published loopback port for that host name, and TLS verifies the
name `dex` against the run's CA on both. The issuer is a variable of the
root, so a run that reaches this Dex another way names it as that way
reaches it. Dex's static client returns to the front's
`/auth/oidc/callback`, and its test user's password and the client's
secret are generated for the run and reach Dex in a private file.

The manifest's `platform` section is the deployed target:

- the public URL, verified against the system roots and the certificate
  authority `platform.caFile` names;
- the run space, `platform.runSpace`;
- the tenants' key files, each a private JSON object of the key's `id`
  and `secret`, named `accountAdmin`, `noRole`, `otherAccount` and
  `otherOrg`, beside the worker-pool controller's
  `workerPoolController`; `accountAdmin` is required.

The `services` section adds Dex (`services.dex`: its container, loopback
endpoint and issuer) and the URL the server clones the run's Gitea
repositories from, `services.gitea.networkUrl`, which a
`{<repository>.url}` resolves to on this target.

Every step that starts servers A and B gets the deployed server. A server
with the scenario's own settings, another process mode, the admin
listener, the database and the browser are refused with `ErrProcessOnly`.
Steps registered with `harness.ProcessOnly` (the operator key, SQL
seeding and reads, server settings and restarts, clocks, launchers) need
the process target: a deployed run refuses a selected scenario that uses
one, naming the step, before any scenario starts.

Before a scenario's first step, `{prefix}` resolves to `acc-<8 hex>-`,
`{space}` to the run space and `{<tenant>.key}` to the ID of the key in
that tenant's key file. On the process target they are empty, the top
space `acme` and the seeded keys, so tagged scenarios behave the same on
both targets.

## Evidence

The same as the other Terraform suites: `result.json`, `readiness.json`,
`cleanup.json` and the reports under `evidence/`, uploaded as
`evidence-local-machine-deployed-server-journeys`, with `evidence/server-image.json` (the
image's ID, tag and `-coverpkg`), `evidence/onboarding.json` (the
organization, account, root space and run space IDs onboarding created)
and `evidence/offboarding.json` (what offboarding read back as 404).
After a failure, `evidence/server.log` and `evidence/dex.log` keep the
containers' logs with the run's secrets redacted. Each scenario prefixes
every name it creates.

Once the scenarios pass, and before `down` otherwise, the platform
offboards, stops the server, which writes its counters as it exits, and
copies its `GOCOVERDIR` into the run's `coverage/server`, failing unless
both the metadata and the counters are there. The feature runner's
coverage is already in `coverage/`. The suite's feature map entry covers
both, and CI uploads `coverage/` as
`cover-local-machine-deployed-server-journeys`, which the
`coverage` job merges into the pull request's gate.

## Cleanup and readback

Every POST to `/api/v1/{spaces,stacks,worker-pools,contexts,api-key-role-bindings}`
answered 201 is recorded. After the scenario the target deletes each,
newest first, with the accountAdmin key's token, and reads it back as
404. Offboarding then signs the test user in again, deletes the run space
and every key, has the operator delete both organizations, and reads each
back as 404; a run space that still holds anything refuses its deletion
and fails the run. The run copies out coverage, destroys the root, reads
back no container, volume or network with its owner label, and then
removes the image labelled with the owner, reading its absence back, and
the private inputs: the server's configuration and KEK, Dex's secrets
and the key files.

## Pass, skip and fail rules

- Pass: at least one scenario ran, every step passed, and cleanup
  readback is clean.
- Fail: a refused process-only step, an empty selection or a failed
  cleanup.
- Nothing skips: a missing prerequisite fails the run.

## Cost and approval

Free GitHub-hosted runners. No approval.

## Owning tickets

- #1046: Dex in the `local-docker-services` root, onboarding, the server
  container, the `deployed` suite, its coverage and its job.
- #1033: `TestE2EFeatures` as the only manifest entry point, `{space}`,
  the `test/terraform/local-docker-services` root and the gate the suite feeds.
