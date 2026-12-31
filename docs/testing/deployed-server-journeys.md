# deployed-server-journeys

## What it proves

That the server image a release ships behaves as the process target does,
reached only through its public paths. It runs the `@target:deployed`
gherkin feature scenarios that no other capability profile places and
that need no process target: on `local-machine` against a server
container from the pull request's server image, on
`local-docker-services`, at no cloud cost; on `aws`, `azure` and `gcp`
against the cloud deployment's public URL, the server image on ECS,
Container Apps or Cloud Run, with the same feature text.

**Kind.** `TestE2E`, on the runner: `TestE2EFeatures` runs the feature
files against the deployed target the manifest describes.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `local-machine` | `test/lab/hosting-environments/local-machine/deployed-server-journeys.yaml` | `local-docker-services` and the pull request's `-cover` server image | runs |
| `aws` | `test/lab/hosting-environments/aws/deployed-server-journeys.yaml` | `managed-cloud-platform` | proven live ([run 52019751263](https://github.com/weaveplatform/infraweave/actions/runs/52019751263), 2026-12-27) |
| `azure` | `test/lab/hosting-environments/azure/deployed-server-journeys.yaml` | `managed-cloud-platform` | proven live ([run 52707675821](https://github.com/weaveplatform/infraweave/actions/runs/52707675821), 2026-12-30) |
| `gcp` | `test/lab/hosting-environments/gcp/deployed-server-journeys.yaml` | `managed-cloud-platform` | proven live ([run 52895237002](https://github.com/weaveplatform/infraweave/actions/runs/52895237002), 2026-12-31) |

The four files carry one tag expression and one feature path, which
`TestUnitDeployedJourneysSelectTheSameScenariosOnEveryHostingEnvironment`
requires. Each cloud hosting environment's `environment.yaml` lists
`deployed-server-journeys` after `cross-cloud-workers`, so a whole run of
the hosting environment runs it on the deployment that
[`cross-cloud-workers`](cross-cloud-workers.md) describes, reading the
manifest under its own name, which puts it on the deployed target.

The rest of this page describes `local-machine`, and the cloud hosting
environments where they differ.

### Run sources

The step `a Git repository "<name>" with the files:` seeds the
repository of a gherkin feature scenario wherever the run keeps its sources, and a
stack body tracks it with `{<name>.source}`, the members that name it:

| Hosting environment | Where the files go | How the deployment clones them |
|---|---|---|
| `local-machine` | a Gitea repository of the gherkin feature scenario's own, on `main` | `repositoryURL`, the Gitea clone URL |
| `aws`, `azure`, `gcp` | an orphan branch `<prefix><name>` of the run's private repository `infraweave-lab-<owner>-sources` in the test organization, pushed with the organization's admin token | the hosting environment's test GitHub App, created once per gherkin feature scenario as a version control integration of its space; the server fetches each run's commit with an installation token narrowed to the repository, and the worker downloads the archive with no credential |

On a cloud, every branch name a step gives maps to the branch of the
gherkin feature scenario, and after it the integration and every branch it
pushed are deleted. The manifest's `sources` section names the
repository; teardown destroys it and reads it back absent.

## Run trigger cadence

`pull-request`, when the test selection selects it, and `developer-machine`.
`main-publish` runs it only as `pull-request` does, in the gate the
Publish workflow runs on a pushed commit no passing pull-request run
tested. The cloud hosting environments' rows run
`weekly-if-changed`, each run approved once by a maintainer, which no
workflow dispatches yet.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | `local-machine/deployed-server-journeys` when `infraweave-lab select-tests` selects it: a package the features' test binary or a shipped binary under `cmd/` links, a `@target:deployed` feature file, the capability profile file, the `test/terraform/local-docker-services` root, the `local-docker-services` package or `internal/devtools/lab/deployedserver` changes, or the test selection selects the server image (its definition, the server binary or a package the binary links) |
| `main-publish` | what `pull-request` runs, when the Publish workflow runs the gate on a pushed commit no passing pull-request run tested |
| `nightly-if-changed`, `weekly-if-changed` | nothing |

The capability profile selects its gherkin feature scenarios with the tag
expression `@target:deployed and not @cross-cloud-workers and not
@vcs-provider-integration and not @cloud-credential-federation and not
@target:process-only`, on every hosting environment. It leaves out each
cloud capability profile's placement tag, whose gherkin feature scenarios
need the worker pool clouds, the hosted version control providers or the
credential issuing paths' relying parties and run in those capability
profiles, and any gherkin feature scenario that needs the process target.
A gherkin feature scenario a capability profile tag group places, such as
a `@vcs-provider-integration` one, runs only in that capability profile,
whichever target it carries. Each `@vcs-provider-integration`
gherkin feature scenario carries `@target:deployed` or `@target:process-only`, the
latter when it needs the process target; [vcs-provider-integration](vcs-provider-integration.md#the-two-targets)
lists them.

## Provisioned test infrastructure and prerequisites

[`local-docker-services`](provisioned-test-infrastructure.md#local-docker-services)
on `ubuntu-latest` with Docker, Go and the pinned Terraform. The
`test/terraform/local-docker-services` root applies PostgreSQL, RustFS and
TLS Gitea for every capability profile on it, and for this one Dex and a
server container beside them, each labelled with the run's owner.
Nothing is optional.

The run builds the server image itself with `infraweave-image`'s two
steps, run in-process: `binaries --cover`, which builds the release
binary (`GOFIPS140=certified`, static, `-trimpath`) with `-cover
-coverpkg=github.com/weaveplatform/infraweave/...`, which instruments
`cmd/infraweave`'s main package with the rest, and the `server-cover`
target of `deploy/docker-bake.hcl`, loaded into the daemon. The image is
tagged `infraweave.test/infraweave:<owner>-cover`, labelled with the
owner and named to the root by its ID; nothing is pulled. The bake
needs Docker Buildx 0.19 or later, for `--allow=fs.read`. The server container runs
`infraweave all` on the run's network: PostgreSQL at `postgres`, the
object store at `objectstore` with the bucket the run creates before the
server starts, a local KEK, one operator key, `vcs.ca_file` and
`SSL_CERT_FILE` naming the run's CA, and the `GOCOVERDIR=/tmp` the image sets.

The server listens on plain HTTP, as behind a deployment's ingress. Its
public URL is the run's front: an HTTPS listener `infraweave-lab` opens on
loopback under a certificate the run's CA signs, which proxies to the
container's published API port. The front lives as long as the run, so
`infraweave-lab up` refuses `deployed-server-journeys` and names `run`.

## Entry point

```sh
infraweave-lab run --hosting-environment local-machine --capability-profile deployed-server-journeys --directory <new dir>
make accept CAPABILITY_PROFILE=deployed-server-journeys
```

In CI, the `quality-gate.yml` job `local-machine · deployed-server-journeys`
runs the first command with `--fips`, then `infraweave-lab down` on the
run's directory when a cancelled run left a deployment. On a cloud,
`infraweave-lab run --hosting-environment <cloud>` runs it with the
hosting environment's other capability profiles on one deployment, and
`--capability-profile deployed-server-journeys` alone on a deployment of
its own; no workflow runs either yet.

`infraweave-lab run` writes the deployment manifest and runs
`TestE2EFeatures` with `INFRAWEAVE_LAB_MANIFEST` naming it. Without the
manifest, `TestE2EFeatures` fails, naming it.

## System under test

One deployed `infraweave` server at its URL, TLS verified, onboarded
through the public API. Onboarding alone signs in through Dex: it signs
the test user in, as a customer would, creates the organization, the
account and one run space, and writes the tenants' key files.
Gherkin feature scenarios authenticate with those key files only, and create
everything in the run space. A cloud run, which grants its organization
private workers, also onboards a third organization, `<owner>-business`,
on the Business tier with no grant, and writes its space-admin key file
`businessAdmin`; offboarding deletes it and reads it back as 404, as it
does the other two. A deployed target's cleanup deletes what a
gherkin feature scenario created with the home key's token, or, for what
another organization's tenant created, with that tenant's token.

Dex's issuer, `https://dex:5556`, is one address for both sides. The
server resolves `dex` on the run's network. Onboarding on the host dials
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
  and `secret`, named `accountAdmin`, `noRole`, `otherAccount`,
  `otherOrg` and, on a cloud run, `businessAdmin`, beside the
  worker-pool controller's `workerPoolController`; `accountAdmin` is
  required.

The `services` section adds Dex (`services.dex`: its container, loopback
endpoint and issuer) and the URL the server clones the run's Gitea
repositories from, `services.gitea.networkUrl`, which a
`{<repository>.url}` resolves to on this target.

Every step that starts servers A and B gets the deployed server. A server
with the gherkin feature scenario's own settings, another process mode,
the admin listener, the database and the browser are refused with
`ErrProcessOnly`. Steps registered with `harness.ProcessOnly` (the
operator key, SQL seeding and reads, server settings and restarts,
clocks, launchers) need the process target: a deployed run refuses a
selected gherkin feature scenario that uses one, naming the step, before
any gherkin feature scenario starts. `TestUnitDeployedFeaturesUseNoProcessOnlyStep` requires that no
`@target:deployed` feature file uses one, so no hosting environment's
selection does.

Before a gherkin feature scenario's first step, `{prefix}` resolves to
`acc-<8 hex>-`, `{space}` to the run space and `{<tenant>.key}` to the ID
of the key in that tenant's key file. On the process target they are
empty, the top space `acme` and the seeded keys, so tagged
gherkin feature scenarios behave the same on both targets.

## Evidence

As on the other capability profiles on `local-docker-services`:
`result.json`, `readiness.json`, `cleanup.json` and the reports under
`evidence/`, uploaded as `evidence-local-machine-deployed-server-journeys`,
with `evidence/server-image.json` (the image's ID, tag, bake file, target and `-coverpkg`),
`evidence/onboarding.json` (the organization, account, root space and run
space IDs onboarding created) and `evidence/offboarding.json` (what
offboarding read back as 404). After a failure, `evidence/server.log` and
`evidence/dex.log` keep the containers' logs with the run's secrets
redacted. Each gherkin feature scenario prefixes every name it creates.

Once the gherkin feature scenarios pass, and before `down` otherwise,
`infraweave-lab` offboards, stops the server, which writes its counters
as it exits, and copies its `GOCOVERDIR` into the run's
`coverage/server`, failing unless both the metadata and the counters are
there. The feature runner's coverage is already in `coverage/`, and CI
uploads `coverage/` as `cover-local-machine-deployed-server-journeys`,
which the `coverage` job merges into the pull request's gate.

## Cleanup and readback

Every POST to `/api/v1/{spaces,stacks,worker-pools,contexts,api-key-role-bindings}`,
and to each version control provider's integrations
(`/api/v1/{github-enterprise,gitlab,bitbucket-cloud,bitbucket-datacenter,azure-dev-ops-repo}-integrations`),
answered 201 is recorded. After the gherkin feature scenario the target
deletes each, newest first and the stacks and modules before what they use, with the accountAdmin key's token, and reads
it back as 404. Offboarding then signs the test user in again and, in
each account, deletes what gherkin feature scenarios left in the run
space or named `acc-` elsewhere, then the run space and every key, has the operator
delete the organizations last, and reads each deletion back as 404; a
run space that still holds anything refuses its deletion and fails the
run, and any leftover offboarding deleted fails it too,
`evidence/offboarding.json` naming it under `leftovers`.
[Provisioned test infrastructure](provisioned-test-infrastructure.md#teardown)
and [`infraweave-lab down`](infraweave-lab.md#infraweave-lab-down)
describe the teardown order and the leaks rule. On a cloud hosting
environment, after the
capability profile ends and before teardown, the run lists the spaces
below the run space, and every kind that keeps a space from being deleted
in or below it, with the `accountAdmin` key and fails the capability
profile when any but the run's own worker pools remains, recording each as its kind and name,
an empty list when there are none, in
`evidence/deployed-server-journeys/leftovers.json` of the run directory. The run copies out coverage, destroys the
root, reads back no container, volume or network with its owner label,
and then removes the image labelled with the owner, reading its absence
back, and the private inputs: the server's configuration and KEK, Dex's
secrets and the key files.

## Pass, skip and fail rules

- Pass: at least one gherkin feature scenario ran, every step passed, and
  cleanup readback is clean.
- Fail: a refused process-only step, an empty selection or a failed
  cleanup.
- Nothing skips: a missing prerequisite fails the run.

## Cost and approval

Free GitHub-hosted runners. No approval. The cloud hosting environments'
rows are billable and approved once per run.

## Owning tickets

- IMAGES-05 ([#1243](https://github.com/weaveplatform/infraweave/issues/1243)):
  the server image built from the bake file.
- CLOUD-20 ([#1269](https://github.com/weaveplatform/infraweave/issues/1269)):
  the `aws`, `azure` and `gcp` rows, on a cloud deployment.
- CLOUD-21a ([#1270](https://github.com/weaveplatform/infraweave/issues/1270)):
  a cloud deployment's coverage per capability profile.
