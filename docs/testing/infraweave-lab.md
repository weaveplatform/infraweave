# infraweave-lab

`TestUnitDesignDocumentDescribesEveryCommand` holds this file to the
command tree and `TestUnitHelpDescribesEveryCommandAndFlag` holds `--help`
to the same standard (`internal/devtools/lab/help_test.go`).

`infraweave-lab` (`tools/infraweave-lab`, logic in `internal/devtools/lab`)
is the one entry point to the acceptance suites, locally and in CI:
`make accept` calls it, and no workflow or Make target runs
`go test ./test/acceptance` or a cloud test directly. It plans what a
change selects, runs a suite on the provisioned test infrastructure it needs,
provisions and removes those infrastructures on their own, and prepares the
`hosted-vcs-providers` fixtures. This file is its design: the model it works in, every
command, every setting, when to use what, and the rules the maintainer has
decided. The scenario files in this directory say what each suite proves;
this file says how the tool runs them.

`infraweave-lab --help` and `infraweave-lab <command> --help` carry the
same descriptions: every command has a description and an example, and
every flag says what it does, its values, its default and when to use it.

## The model

### Capability profiles

A capability profile is one YAML file of
[`test/lab/hosting-environments`](../../test/lab/hosting-environments),
`<hosting-environment>/<capability-profile>.yaml`: what
`infraweave-lab run --hosting-environment <hosting-environment>
--capability-profile <capability-profile>` runs. The hosting environment
is the directory, one of `local-machine`, `aws`, `azure` and `gcp`, and the
capability profile the file's base name; `<hosting-environment>/<name>` is
its ID, the name plans, maps, baselines, journals and results key it by.
The binary embeds the files, and the acceptance harness reads the same
files through `test/lab/capabilityprofile`, so the tool and the harness
never disagree about which scenarios a capability profile runs. A file
sets:

| Key | Meaning |
|---|---|
| `runs` | empty runs gherkin features; `go-packages` runs the Go `TestAcc` tests beside the code (`go-acceptance-packages`) |
| `target` | `process`, infraweave built from the checkout and started by the harness, or `deployed`, a platform the capability profile deploys |
| `gherkinPlacement` | the reserved group whose scenarios the capability profile runs, or `parallel-job-partitions`, every pull request partition, one CI job each, selected by `--parallel-job-partition`; empty runs every scenario outside the reserved groups |
| `gherkinTagExpression` | a Cucumber tag expression that narrows the placement |
| `gherkinFeaturePath` | the feature directory or file, relative to `test/acceptance` |
| `provisionedTestInfrastructure` | what `infraweave-lab` provisions (below): `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers` or `managed-cloud-platform`; a cloud hosting environment's files name `managed-cloud-platform` |
| `terraformRoots` | the Terraform roots the capability profile applies; a change under one selects it |
| `workerPoolClouds`, `bounds` | a cross-cloud workers capability profile's clouds and the resource, cost and time limits a reviewer approves |
| `optionalVersionControlProviders` | providers whose missing prerequisites skip their part of the run, reported as skipped, never as passed |

`infraweave-lab capability-profile list` prints them all and
`capability-profile show` one, with its SHA-256 digest, which a deployment
journal records.

### Gherkin placement

`test/lab/hosting-environments/gherkin-placement.yaml` is no capability
profile: it places each gherkin feature scenario in one placement group,
the first that lists one of its tags. `capabilityProfileTags` come first:
each group is named after the one capability profile that runs it, and its
tag is that name (`@vcs-provider-integration`,
`@kubernetes-worker-execution`, `@cross-cloud-workers`,
`@scim-protocol-compliance`); no parallel job partition runs their
scenarios. Then `parallelJobPartitions`, each one CI job
(`terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials`,
`runs`, `integrations`, `identity`, and `fallbackParallelJobPartition`
`core`, which takes every scenario no other group lists), which
`local-machine/product-feature-acceptance` runs. `nonPlacingTags` lists
the tags and tag prefixes that place nothing, such as `@case:` and
`@version-control-provider:`; any other tag no group lists fails
`TestUnitEveryGherkinTagIsPlaced`. A capability profile's
`gherkinPlacement` names its own tag group or `parallel-job-partitions`.
`matrix` prints the parallel job partitions as the CI matrix.
[acceptance-process.md](acceptance-process.md) describes them.

### Provisioned test infrastructure and the Registry

A capability profile's provisioned test infrastructure is what
`infraweave-lab` provisions before its scenarios start, and so whether a
pull request may run it at all.

| Provisioned test infrastructure | What it provisions | Runs on the runner |
|---|---|---|
| `local-testcontainers` | nothing: testcontainers starts what each scenario's tags name | yes |
| `local-docker-services` | Terraform-owned PostgreSQL, RustFS, TLS Gitea and Dex on the runner's Docker, from `test/terraform/local-docker-services`, and for the `deployed` suite the server image beside them | yes |
| `local-k3s-cluster` | the Docker services and a privileged k3s cluster beside them | yes |
| `hosted-vcs-providers` | one VCS provider's repositories, from its root in `test/terraform/hosted-vcs-providers`, its webhook path, its container for GitLab and Bitbucket Data Center, and the Docker services once for each feature file | no |
| `managed-cloud-platform` | the platform in the hosting environment's cloud (`aws`, `azure` or `gcp`) and worker pools in all three clouds, from `test/terraform/cloud` | no |

The Registry (`registry` in `internal/devtools/lab/run.go`) maps each
provisioned test infrastructure to the package that provides it:
`local-testcontainers` to `localtestcontainers`, `local-docker-services` to
`localdockerservices`, `local-k3s-cluster` to `localk3scluster`,
`hosted-vcs-providers` to `hostedvcsproviders` with its five VCS providers, and
`managed-cloud-platform` to `cloudplatform` with its `aws`, `azure` and
`gcp` providers for the host clouds. The plan's selection keeps its own
table of those packages (`infrastructurePackages` in
`internal/devtools/lab/plan/select.go`), and fails on an infrastructure it
lacks. An infrastructure without a Registry entry is refused by `run`
and `up`, naming it. Every provided infrastructure does the same five things in
order: Preflight checks the prerequisites and applies nothing when one is
missing; Up provisions; Attach writes the deployment manifest; Diagnostics
keeps evidence of a failure; Down removes everything the run owns and
verifies its absence.

A capability profile on `local-testcontainers` runs `TestAccFeatures`, which refuses a
deployment manifest; one on any other infrastructure runs the same feature
files through `TestE2EFeatures` against the deployment. That is the only
path from a manifest to the scenarios. `--provisioned-test-infrastructure` on `run` and `up` replaces the capability profile's.

### Providers

A provider is one external service a platform reaches: a VCS provider
(`github`, `gitlab`, `bitbucket-cloud`, `bitbucket-data-center`, `azure-devops`,
the suffix of its `@version-control-provider:` tag) or a
managed cloud. A provider is required unless its capability profile lists it under
`optionalVersionControlProviders`; an optional provider whose prerequisites are missing reports
as skipped. A `TestE2E` test fails, and never skips, when any other
prerequisite is missing. `local-docker-services` refuses a suite that declares an
optional provider, since nothing on that platform is optional.

### Cloud providers

`managed-cloud-platform` reaches each cloud through one interface,
`provider.Provider` in
`internal/devtools/lab/managedcloudplatform/provider`, which names no
cloud. A readback that cannot reach the cloud returns
`provider.ErrUnavailable`, which cleanup never reads as absent. Each
cloud's adapter is a package of its own: `aws` (CLOUD-04, #1215), `azure`
(CLOUD-05, #1217) and `gcp` (CLOUD-06, #1219), and `provider.Registry`
maps each cloud ID to its adapter.

| Method | What it answers | Adapters |
|---|---|---|
| `ID`, `TerraformName` | the cloud ID, and the `cloud.provider` value its roots validate | all |
| `Tools` | the executables preflight requires on `PATH` | all |
| `IdentifierKeys` | the identifiers the cloud's inputs carry; `provider.CheckIdentifiers` refuses a missing, malformed or unknown one, naming keys only | all |
| `Environment` | the environment Terraform and the cloud's CLIs start with, never without `PATH` and `HOME` | all |
| `Refresh` | renews the credentials from GitHub's token endpoint (`ciidentity`); a no-op outside a job with `id-token: write` | all |
| `VerifyIdentity` | whether the caller's credentials resolve to the identifiers | all |
| `AvailableVCPUs` | the regional vCPU quota's headroom | all |
| `DeclaredVCPUs` | the vCPUs a cluster stage's output declares, or "not declared", never a guess | all; `aws` answers not declared |
| `RunningVCPUs` | the vCPUs an owner's instances run | all |
| `Cluster`, `ClusterID`, `ClusterCredential` | one exact cluster's state (absent, not ready, ready), its ID, and the token command kubectl runs for it | all |
| `Owned` | the resources whose tags or labels name an owner | all |
| `Present` | one resource read back by its kind and ID, for a kind the owner search cannot see or still lists after a delete | all |
| `LabResources`, `DeletionOrder`, `Delete` (`provider.Reaper`) | every lab owner's resources, and their deletion, for `reap` | all |

`provider.CLI` runs a cloud's command line tools, each bounded by
`provider.CommandBound` (60 seconds): a tool that cannot start or does not
answer is unavailable, and a failure's text is scrubbed through the run's
redactor before it is returned.

**The fake.** `provider/fake` is a cloud in a directory: one JSON file per
resource, `<directory>/<kind>/<sanitised id>.json`, holding its kind, ID, scope,
labels and, for a cluster, its state. `fake.Provider` implements both
interfaces over it, with faults a test programs: `Unavailable` (the next
call of a method refuses), `Lag` (a removed resource is still listed by
the next owner searches, as AWS's tag search does), `VCPUs` and `Hide` (a
kind only `Present` reads back, as Google Cloud's unlabelled kinds).
`fake.Terraform` stands in for Terraform under `terraform.Stage`: it
answers `version`, `init`, `plan`, `apply`, `output`, `state list`,
`show` and `destroy` for the fixture roots, writing and removing each
root's resource file and keeping a state file that names its owner, with
the faults `FailApply`, `BlockApply` and `LeaveBehind`. The fixture roots,
`provider/fake/roots/{hosting,cluster,pool-deployment}`, are the same
three roots for real Terraform: they take a stage's variables, print
outputs of the real roots' shapes (`platform` and `inventory`; `cluster`;
`hosting`), which `TestUnitFixtureRootsPrintTheRealOutputShapes` holds to
the real roots and modules, and create and remove the resource files
with `terraform_data` and `local-exec` (a POSIX shell), in the directory
`fake.Provider.Environment` passes as `TF_VAR_fake_cloud_directory`.

**The contract.** `provider/providertest.Run` holds a provider to twelve
clauses, one subtest each: its names, its identifier keys, identity,
quota, the three cluster states and an unavailable readback, the cluster
ID and a token-free credential, the owner search, the readback of one
resource, a refresh outside a job, its environment, and errors that name
no identifier value. `RunReaper` adds the reaper's three. A subject
stages each `providertest.Scene`: the fake through its `Cloud` and
faults, an adapter through `providertest.Recorded`, which answers each
command line with the first recorded rule (`{cli, match, stdout, stderr,
exit}`) whose tool and argument substrings match and fails the test on
any other. The contract package is excluded from the coverage gate, as
`hostedvcsproviderstest` is.

### The vcs platform

`run --hosting-environment local-machine --capability-profile
vcs-provider-integration --version-control-provider <provider>` runs the
vcs provider integration against one VCS provider; `vcs-provider-integration.yml` runs it once for each. The `hostedvcsproviders` package
does the whole run, in order, and the run fails at the first step that
fails:

1. **Preflight.** Every prerequisite the provider declares is set, or,
   for a provider the capability profile lists under `optionalVersionControlProviders`, the run is
   skipped: `result.json` records `skipped` with the missing secrets and
   `passed: false`, the job summary says so, and `run` exits 0. Then the
   provider's own check (for GitHub, `app check` and the App's live hook
   against `LAB_GITHUB_HOOK_PARKED_URL`) and the Docker services'
   preflight.
2. **Start.** The journal and `vcs.json` are written first. GitLab and
   Bitbucket Data Center start their container, owner-labelled, under a
   certificate `tls issue`'s fixture signs, and wait for it to answer:
   GitLab's sign-in page, asked for HTML, which is all it serves.
3. **Webhook path.** A hosted provider's webhooks reach the run through a
   quick tunnel the platform opens in process. A session that ends
   without opening, as one does while trycloudflare.com refuses quick
   tunnels, is started again after 15 and then 30 seconds; one that has
   not opened after three sessions fails the run, naming how each
   cloudflared ended. A container reaches the listener over the Docker
   bridge's gateway.
4. **Sweep.** A hosted provider's `infraweave-lab-` repositories more than
   a day old, which an interrupted run left, are deleted; Azure DevOps's
   are purged from its recycle bin too.
5. **Apply.** The provider's root, `test/terraform/hosted-vcs-providers/<root>`, applies
   from its own stage in `provider/terraform`, with the run's owner and
   repository suffix in its variables and the provider's credentials in
   the environment, and `seed.sh` pushes each repository's history. A
   failure that names a server error, a reset or timed-out connection or
   a push that ended `(failed)` is applied again, up to three attempts.
6. **Source contract.** `TestE2E<Provider>SourceContract` in the provider's adapter
   package, with its coverage in `source/coverage`.
7. **Features.** `sources.feature`, `webhooks.feature` and
   `feedback.feature`, in that order, each on a Docker services
   deployment of its own in `sources/`, `webhooks/` and `feedback/`, with
   the `@version-control-provider:<provider>` tag. Each deployment's manifest carries the
   `vcs` section, and the scenarios reach the provider through
   `test/lab/vcslive`. Every phase runs even after one fails.
8. **Down**, on every exit once anything started: each phase's
   deployment, then GitHub's App hook parked again from the scenarios'
   journals or the hooks a root still holds detached, the root destroyed,
   a readback through the provider's API that neither repository remains
   (asking again every 5 seconds for up to 2 minutes, since GitHub still
   answers for a repository a while after deleting it, then deleting and
   reporting any that does, and purging Azure DevOps's recycle bin and
   its service hook subscriptions to the run's URL), the
   tunnel stopped and the container removed and read back absent.

`down --directory <run directory>` resumes a cleanup from the journals, so
a run cancelled midway is cleaned up by the next `down`.

**Adding a provider.** A provider is a package under
`internal/devtools/lab/hostedvcsproviders/<provider>` that implements
`hostedvcsproviders.Provider`: its `Spec` (its tag name, which also names its
root, its adapter package, source contract test, prerequisites and delivery), `Check`, `Start`, `Environment`,
`Sweep`, `TestEnv`, `Remaining` and `Stop`, and `hostedvcsproviders.AppHook` or
`hostedvcsproviders.Bridged` when its webhooks are an App's or it runs as a
container. Register it with one line in `vcsProviders` in
`internal/devtools/lab/run.go`. Its package's tests run
`hostedvcsproviderstest.Run` against a fake of its API, which holds it to the
contract every provider passes. Then add its root under
`test/terraform/hosted-vcs-providers` with `owner.tf`, its `@version-control-provider:<provider>` examples to
the three feature files, and its leg and secrets to `vcs-provider-integration.yml`'s
matrix, which `TestUnitTheVersionControlProviderMatrixIsTheRegistry` holds to the
registry.

### The run directory and the journal

Every `run` and `up` works in one run directory: `--directory`, new or
empty, or for `run` alone
`test/acceptance/out/lab/<hosting-environment>/<capability-profile>`, emptied
first. An existing directory with anything in it is refused, so a run
never adopts another's resources. A platform that provisions writes, before
anything exists, the journal `deployment.json`, schema 2: the run's owner, its
`hostingEnvironment`, which every journal names and the reader refuses
without, its `capabilityProfile`, which a managed cloud journal leaves out,
the Terraform executable and, for a managed cloud run, its
`provisionedTestInfrastructure`, the capability profile file's digest and
each cloud's stages. `down` and `verify` take the
directory and read the journal. Every file the tool writes there is
readable by its owner alone. A managed cloud suite also keeps its journal,
and each per-run root's state, in the state bucket under
`runs/<run>/<cloud>/`, so a fresh runner can finish the cleanup of a
cancelled or lost run.

| File | Written by | Holds |
|---|---|---|
| `deployment.json` | `up`, `run` on a provisioning infrastructure | the journal |
| `acceptance.json` | `up`, `run` on a provisioning infrastructure | the deployment manifest |
| `readiness.json` | `local-docker-services` and `local-k3s-cluster` Up | the owned resources and each service's readiness |
| `verify.json` | `verify` | each control and whether it passed |
| `controls.json` | `controls kubernetes` | the checkout, each failure control that passed, both owners' cleanups and whether all passed |
| `cleanup.json` | `down`, every `run` that provisioned | what Down destroyed and found remaining |
| `result.json` | `run` | the outcome: `capabilityProfile` (the capability profile's ID), revision, dirty tree, passed, Terraform version, `parallelJobPartition`, tags, features, FIPS, images, the census (`gherkinFeatureScenarios` and steps), the error and the cleanup; on `hosted-vcs-providers` also `versionControlProvider`, `skipped` and each phase's outcome |
| `vcs.json`, `provider/`, `hooks/` | `run` on `hosted-vcs-providers` | the provider's journal, its private files and Terraform stage, and the scenarios' hook cleanup journals |
| `source/`, `sources/`, `webhooks/`, `feedback/` | `run` on `hosted-vcs-providers` | the source contract's log and coverage, and each feature file's run directory |
| `evidence/` | `run`, a failed `up` | `acceptance.log`, the cucumber report, and redacted diagnostics such as `terraform.log` |
| `coverage/` | `run` on a provisioning infrastructure | the covered profiles; `coverage/server` the deployed server's |
| `pki/`, the Terraform stage's files, `bootstrap.log` | `local-docker-services` and `local-k3s-cluster` Up; `local-k3s-cluster` adds the cluster's CA, client identity and kubeconfig under `pki/`, and the `deployed` suite Dex's and the server front's certificates | private inputs; Down deletes the keys, the saved plan and the state backup once absence is verified |
| `server/`, `keys/` | `run` of `deployed-server-journeys` | private inputs: the server's configuration and KEK and Dex's secrets, and the tenants' key files; Down deletes them, and the server image, once absence is verified |

`run` on `local-testcontainers` writes its coverage and `cucumber.json` to
`cover/accept`, and `run` of `go-acceptance-packages` to `cover/go-acceptance-packages`,
where `make accept` and `make accept-go-packages` write them.

### Evidence

Evidence is what a run may publish: CI uploads the run directory's
`result.json`, `readiness.json`, `cleanup.json`, `evidence/` and
`coverage/`. Everything published goes through the `evidence` package's
redactor first: account identifiers become their key in brackets, every
secret the run was handed is replaced in its raw, JSON-escaped and base64
forms, and every PEM private key block is removed. Progress lines on
standard error are scrubbed the same way. Terraform state, plans, private
variables and TLS keys never leave the runner.

### The deployment manifest

The deployment manifest, `acceptance.json`, is the one file a platform
hands the scenarios: `TestE2EFeatures` reads the file
`INFRAWEAVE_LAB_MANIFEST` names, and `run` sets that variable. Its type,
its decoder and its validation are in the public package
`test/lab/deployment`, which `infraweave-lab` writes through and the
harness reads through; `test/deps` only starts dependencies. It is strict
JSON, schema 3:

```json
{
  "schema": 3,
  "owner": "iw-lab-<32 hex>",
  "capabilityProfile": "local-machine/policy-workflows",
  "services": {
    "postgres": {"container": "<64 hex>", "dsn": "postgres://..."},
    "objectStore": {"container": "<64 hex>", "endpoint": "http://127.0.0.1:<port>"},
    "gitea": {"container": "<64 hex>", "url": "https://127.0.0.1:<port>", "caFile": "<dir>/pki/gitea-ca.pem"}
  }
}
```

The `deployed` suite's manifest adds `services.dex` (`container`, the
loopback `endpoint` and the `issuer`), `services.gitea.networkUrl`, the
origin the deployed server reaches Gitea at on the services' network,
and the `platform` section.

The envelope is `schema`, `owner`, `capabilityProfile` and, optionally,
`deployedOn`,
the provisioned test infrastructure that deployed the manifest. `platform` is a section, the
deployed infraweave, so the infrastructure that deployed it has a key of its
own. The infrastructure `deployedOn` names, or the capability profile's when it is
absent, decides exactly which sections the manifest carries, and the
decoder and writer refuse any other section and any unknown key:

| Section | Platforms | Holds |
|---|---|---|
| `services` | every platform | the Docker services: PostgreSQL's DSN, the object store's endpoint, Gitea's URL and the file of the CA that issued its certificate (`caFile`), and for the `deployed` suite Dex and Gitea's `networkUrl` |
| `kubernetes` | `local-k3s-cluster` | the k3s container, API endpoint, the owned namespace and the private kubeconfig file |
| `vcs` | `hosted-vcs-providers` | the public webhook URL, the ingress's listen address, the hook journal directory, the provider's Terraform root with its stage's data directory and variables file, and, for GitHub, the App's readiness and parked URL |
| `workers` | the clouds | each cloud's worker installation: cluster, namespace and pools |
| `platform` | `local-docker-services` for the `deployed` suite, and `managed-cloud-platform` | the deployed infraweave: provider, public URL, organization, account, and `keyFiles`, each tenant's private API key file; a key never appears in the manifest |

The `platform` section also holds `caFile`, the absolute path of the CA
the harness trusts beside the system roots, and `runSpace`, the run space
onboarding creates, which feature files write as `{space}`; both are
required whenever the section is present. Onboarding signs the test user
in through Dex to create the organization, the account, the run space
and the tenants' keys, as a customer would; the scenarios then use only
the key files. The schema is 3.

`local-k3s-cluster`'s Attach sets `deployedOn` to `local-k3s-cluster`, so a
`kubernetes` deployment carries `services` and `kubernetes` even when
`--provisioned-test-infrastructure` provisioned it, and `down` and `verify` act through the
infrastructure it names; a manifest without it, or no manifest, as after a
failed `up`, is acted on through `local-docker-services`, whose cleanup is the
cluster's too.

### Ownership

Every run has one owner, `iw-lab-` and 32 hexadecimal digits, made fresh
for the run and written to the journal before anything exists. Every
resource the run creates carries it: Docker containers, volumes and
networks carry the label `io.infraweave.lab.owner`, and the Terraform
state and variables name it. Cleanup acts only on what carries the
journal's owner, refuses an owner of any other shape before it reaches a
filter, and passes only when it reads back an empty Terraform state and no
resource with the owner's label. A failed cleanup keeps the journal, so
the next `down` can finish it; a second `down` verifies absence again.

## Commands

| Command | Does | Provisions | Destroys | Network |
|---|---|---|---|---|
| [`capability-profile list`, `capability-profile show`](#infraweave-lab-capability-profile) | prints the capability profiles | no | no | no |
| [`matrix`](#infraweave-lab-matrix) | prints the CI matrix | no | no | no |
| [`plan`](#infraweave-lab-plan) | prints the features, suites, images and FIPS a change selects | no | no | `gh`, for the maps |
| [`plan measure`](#infraweave-lab-plan-measure) | prints what the plan selects for each of the last product commits, as a markdown table | no | no | `gh`, for the maps |
| [`unit`](#infraweave-lab-unit) | runs the unit tests, one package at a time on Go's test cache | no | no | no |
| [`run`](#infraweave-lab-run) | runs a capability profile of a hosting environment | on a provisioning infrastructure | what it provisioned, on every exit | what the scenarios reach |
| [`up`](#infraweave-lab-up) | provisions a capability profile's platform | yes | what it applied, when it fails | image pulls |
| [`verify`](#infraweave-lab-verify) | checks a deployment's controls | no | no | the services' and the cluster's loopback ports |
| [`down`](#infraweave-lab-down) | removes a deployment | no | yes | no |
| [`controls kubernetes`](#infraweave-lab-controls-kubernetes) | proves the cluster's two-owner failure controls | two owners' deployments | both, on every exit | image pulls |
| [`progress`](#infraweave-lab-progress) | prints a running suite's progress | no | no | no |
| [`maps features`](#infraweave-lab-maps-features) | joins the partitions' feature maps with `main`'s | no | no | no |
| [`maps reads`](#infraweave-lab-maps-reads) | merges the recorded reads into the read map, with `main`'s for what the cache replayed | no | no | no |
| [`maps fetch`](#infraweave-lab-maps-fetch) | downloads the maps of one commit | no | no | `gh`, for the maps |
| [`maps publish`](#infraweave-lab-maps-publish) | rekeys a landed run's maps to `main`'s commit and joins the confirmed misses | no | no | no |
| [`maps check`](#infraweave-lab-maps-check) | fails when the maps `main` published are stale or incomplete | no | no | `gh`, for the maps |
| [`misses`](#infraweave-lab-misses) | confirms a pull request's failed features that fail on its base too as selection misses | no | no | no |
| [`misses rerun`](#infraweave-lab-misses-rerun) | lists the runs the base needs for a pull request's failed features | no | no | no |
| [`tunnel`](#infraweave-lab-tunnel) | runs a run's quick tunnel | a tunnel | the tunnel, on `stop` | Cloudflare |
| [`app`](#infraweave-lab-app) | sets up, checks and restores the GitHub App | no | no | GitHub, for `restore` |
| [`tls issue`](#infraweave-lab-tls-issue) | writes a TLS fixture | no | no | no |
| [`password hash`](#infraweave-lab-password-hash) | hashes a password | no | no | no |
| [`bootstrap`](#infraweave-lab-bootstrap) | applies a one-time cloud root and writes its secrets | the root, after you confirm | no | AWS, the root's cloud and GitHub |
| [`fips-gate`](#infraweave-lab-fips-gate) | records each FIPS shard's receipt and requires every selected shard to pass | no | no | no |
| [`mtimes`](#infraweave-lab-mtimes) | sets each tracked file's modification time to a time derived from its content, and every directory's to one fixed time | no | no | no |
| [`changed`](#infraweave-lab-changed) | decides whether a scheduled job has something to run, because something it covers changed since its last pass | no | no | `gh`, for the job's runs and the maps |
| [`baseline merge`](#infraweave-lab-baseline-merge) | merges a run's coverage with `main`'s coverage baseline | no | no | no |
| [`baseline check`](#infraweave-lab-baseline-check) | reads a coverage baseline back as a coverage gate reads it | no | no | no |
| [`baseline fetch`](#infraweave-lab-baseline-fetch) | downloads the coverage baseline `main` published for a commit | no | no | `gh`, for the baseline |
| [`baseline publish`](#infraweave-lab-baseline-publish) | rekeys a landed run's coverage baseline to `main`'s commit | no | no | no |
| [`gocache age`](#infraweave-lab-gocache-age) | sets every Go cache entry's time two hours back | no | no | no |
| [`gocache pack`](#infraweave-lab-gocache-pack) | archives the Go cache entries a job used or wrote | no | no | no |
| [`gocache unpack`](#infraweave-lab-gocache-unpack) | writes archived entries into a Go cache | no | no | no |
| [`issue`](#infraweave-lab-issue) | opens or comments on the issue that tracks a scheduled job's failures | no | no | `gh`, for the issue |

Every command exits 0 when it succeeds and 1 when it fails, after printing
`infraweave-lab: <error>` to standard error; an unknown command, a missing
argument and a setting that does not load fail the same way. No command
has another exit status but `baseline fetch`, which exits 3 when no baseline
exists for the commit. Errors and progress lines go to standard error,
output to standard output.

`run`, `up`, `down`, `verify` and `controls kubernetes` find the repository as the nearest
directory at or above the working directory whose `go.mod` declares
`github.com/weaveplatform/infraweave`, and fail outside one; `plan` asks
`git` for it.

### `infraweave-lab`

The root prints its help. Its one flag, `--config`, is global: every
command takes it (see [Settings](#settings)). `--version` prints the
build's version and `--help` the help of any command.

### `infraweave-lab capability-profile`

Prints the help of `list` and `show`. Reads the embedded capability
profile files and nothing else, and writes nothing.

#### `infraweave-lab capability-profile list`

Prints one row per capability profile, ordered by ID: hosting environment,
capability profile, target (`-` for `go-acceptance-packages`), provisioned test infrastructure,
gherkin placement (`-` for every scenario outside the reserved groups),
gherkin tag expression and worker pool clouds. `--hosting-environment`
(`run.hosting-environment`) lists one hosting environment's. Use it to find
the capability profile to run and the infrastructure it provisions.

#### `infraweave-lab capability-profile show`

`capability-profile show --hosting-environment <hosting-environment>
--capability-profile <capability-profile>` prints one file as YAML, with
`hostingEnvironment`, `capabilityProfile`, `gherkinPlacementTags`, the tags
that place a scenario in its placement (every pull request partition's for
`parallel-job-partitions`), and `digest`. Both flags are required; a
missing or unknown value fails listing the hosting environments, or the
hosting environment's capability profiles.
Flags: `--hosting-environment` (`run.hosting-environment`) and
`--capability-profile` (`run.capability-profile`).

### `infraweave-lab matrix`

Prints the GitHub Actions matrix of the acceptance partitions as one line
of JSON, `{"include": [...]}`: each pull request partition in placement
order, as a shard with its `shard` name, `capabilityProfile`
(`product-feature-acceptance`) and `parallelJobPartition`, each with a 75-minute job budget, so the Go deadline of 60 minutes
fires first and names the test still running. The quality gate's `plan`
job prints it for the `accept` jobs. `--fips` prints the FIPS jobs'
matrix, which puts the `go-acceptance-packages` shard first, whose
`capabilityProfile` is `go-acceptance-packages` and which names no
`parallelJobPartition`; the flag is the `fips` setting.

`--plan <plan.json>` (`matrix.plan`) keeps what a plan selects: each
partition with a selected feature, whose shard lists those features
comma separated in `features`, which `run --features` takes, and, under
`--fips`, `go-acceptance-packages`, which runs on Go's cache. Under `--fips`, a plan
that does not select FIPS keeps no shard. A plan that selects everything
keeps every shard, with no `features`; one that selects nothing prints
`{"include":[]}`, and the workflow starts no job.

| Flag | Setting | Meaning |
|---|---|---|
| `--fips` | `fips` | the FIPS jobs' matrix, `go-acceptance-packages` first |
| `--plan` | `matrix.plan` | plan file whose selection the matrix keeps; default every shard |

### `infraweave-lab plan`

Diffs the working tree, or `--head`, against the merge-base of `HEAD` and
`origin/main`, or `--base`, and prints the features by parallel job partition
(`features.parallelJobPartitions`), the runner-local capability profiles
(`capabilityProfiles`), the images, whether FIPS is selected and which Go
jobs run (`tests`, `build`, `lint`, `workers`), each with its reasons.
Which packages a Go test job runs again is not in the plan: Go's test
cache restored from `main` decides that. It reads the selection
maps (`reads.json`, `features.json`) recorded at the base, or at the
newest of its first parents that has them and a coverage baseline, from
the `selection-maps-<commit>` and `coverage-baseline-<commit>` artifacts
through `gh`, or from `--maps`. Fetched maps older than the base move the
diff's start to their commit, which the plan's `base` then names: a
commit between them landed without publishing, so the plan selects for
its changes as for its own.

A change it cannot attribute selects everything, naming the rule: `base`,
`head`, `path` (a run-everything path changed), `go-list`, `features` or
`maps`. None of these is an error: `plan` fails only outside a repository
or when the suite files do not load. It runs `git`, `go list` and `gh`,
and writes nothing.

| Flag | Setting | Meaning |
|---|---|---|
| `--base` | `plan.base` | revision to diff from; default the merge-base of `HEAD` and `origin/main` |
| `--head` | `plan.head` | commit to plan, which must be the checked-out one; default the working tree |
| `--maps` | `plan.maps` | directory of `reads.json` and `features.json`; default fetch the artifact |
| `--format` | `plan.format` | `json` (default, schema 2, for CI) or `text` (for a reader) |
| `--explain` | none | print the chain of reasons for one feature, capability profile, image, `fips`, Go job (`tests`, `build`, `lint`, `workers`) or path instead |

The plan's JSON and the selection rules are in the
[README's Selection section](README.md#selection).

### `infraweave-lab plan measure`

Replays the last `--commits` product commits of the first-parent history of
`--head` against the checked-out import graph and one set of maps, and prints
markdown: per commit, how many features, parallel job partitions and
capability profiles the plan selects for its product paths, how many
features run if selection stops at the parallel job partition, whether FIPS
is selected, and what its whole diff selects; then the median, quartiles
and maximum, and `Result: PASS` or `Result: FAIL`. A product path is a
source of a package in `api`, or under `cmd`, `pkg` or `internal` outside
`internal/devtools`. The result passes when the median share of features
selected is at most 50% and the median share at parallel job partition
grain is at least 15 points above it. It fails rather than print a table
when go list fails, a feature cannot be placed or the maps do not load. It
runs `git`, `go list` and `gh`, and writes only to standard output; the
committed table is [selection-measurement.md](../implementation/selection-measurement.md).

| Flag | Setting | Meaning |
|---|---|---|
| `--commits` | `plan.measure.commits` | product commits to replay; default 30 |
| `--head` | `plan.head` | commit whose first parents are replayed, which must be the checked-out one; default `HEAD` |
| `--maps` | `plan.maps` | directory of `reads.json` and `features.json`; default fetch the artifact |

### `infraweave-lab unit`

`make test` runs it. It runs `go test -race -run '^TestUnit'` once per
package of `--packages`, a CPU count at a time, each with the
module-wide `-coverpkg` and `-covermode=atomic`, and merges their
coverage profiles into `--profile`. One invocation per package keeps each
package's cache entry keyed on its own test binary: one invocation over
many packages with a module-wide `-coverpkg` keys every package's entry
on every package's coverage metadata, so a change to one package would
rerun them all. Go then reruns only the packages whose test binary,
opened files or read variables changed, and replays the rest, their
coverage included. A package no test links runs on its own and adds its
blocks at zero, so the profile counts every module package. Each
package's output prints whole as it finishes, then one line:
`unit: <n> packages, <c> replayed from the cache, <f> failed`. Every
package runs whatever fails; `unit` then fails naming the failed ones.

| Flag | Setting | Meaning |
|---|---|---|
| `--packages` | `unit.packages` | `go list` patterns, space separated; default `./...` |
| `--profile` | `unit.profile` | merged profile, relative to the repository root; default `cover/unit/coverage.out` |
| `--all` | `unit.all` | `-count=1 -shuffle=on`: the cache off and the tests shuffled, as `make test ALL=1` and `make gate` run; never in CI |
| `--parallel` | `unit.parallel` | packages run at once; default `0`, the CPU count |
| `--fips` | `fips` | build and run under the certified FIPS 140-3 module, on a cache of its own, as `FIPS=1` |

### `infraweave-lab run`

`run --hosting-environment <hosting-environment> --capability-profile
<capability-profile>` runs one capability profile and fails unless it
passes. Both flags are required: without `--hosting-environment` it fails
listing the hosting environments, and without `--capability-profile` the
hosting environment's capability profiles. A features capability profile
on `local-testcontainers` runs `TestAccFeatures`. `--parallel-job-partition` narrows
a capability profile placed in `parallel-job-partitions` to one pull
request partition, which is how
`make accept PARALLEL_JOB_PARTITION=<partition>` runs a partition; without
it `local-machine/product-feature-acceptance` runs every partition's
scenarios in one `go test`, and any other capability profile refuses it. A features suite on
any other platform runs `TestE2EFeatures`: the
platform's Preflight, Up and Attach, then the scenarios against the
manifest, then Down on every exit once Up provisioned anything, then
Diagnostics after a failure. The native suite runs every `TestAcc` test
but `TestAccFeatures` on Go's test cache, one `go test` per package as
[`unit`](#infraweave-lab-unit) runs them, with only the flags the cache
accepts, and merges the packages' profiles into
`cover/go-acceptance-packages/coverage.out`, so Go runs only the packages whose inputs
changed. A test that builds a program and runs it, as the harness builds
`infraweave`, stats every main-module file the build compiles or embeds
through `test/buildinputs`, so the cache keys it on the program too.
Under `--fips` the suite then runs `TestAccRuntimeCryptoMode` once more
with the cache off, writing `cover/go-acceptance-packages/runtime-crypto-mode.txt`: a
result the cache replays writes no file, and `fips-gate record` needs this
run's application.

With `--plan`, a suite on `local-testcontainers` runs only the features the plan
selects in its partition, passed as `--features` would pass them. Any
other suite runs only when the plan's `suites` section lists it, over
those features or, when the plan selects none in its partition, whole:
the plan groups features by pull request partition, which a lab suite's
partition never is, and lists a suite for a changed root with no
feature. A suite with nothing selected prints
`<suite>: nothing selected: <reason>` and exits with status 0. A plan
that selects everything runs the whole suite, the native suite always
runs whole on Go's cache, and `--plan` with `--features` is refused.

A features run passes only when at least one scenario ran and every step
passed, so a skipped or undefined step fails it, and with `--features`
only when every scenario came from the list.
`run` prints `result.json` on standard output.

On `hosted-vcs-providers`, `run` runs the whole of [the vcs platform](#the-vcs-platform)'s
run for `--version-control-provider`: the source contract and each feature file on a
deployment of its own. `--tags` narrows every phase beside its
`@version-control-provider:<provider>` tag, and `--features` and `--record-features` are
refused, since the platform runs its three feature files and its coverage
is the suite's entry of `main`'s baseline.

| Flag | Setting | Meaning |
|---|---|---|
| `--hosting-environment` | `run.hosting-environment` | the hosting environment: `local-machine`, `aws`, `azure` or `gcp`; required |
| `--capability-profile` | `run.capability-profile` | the capability profile of the hosting environment; required |
| `--parallel-job-partition` | `run.parallel-job-partition` | the one pull request partition of a capability profile placed in `parallel-job-partitions` to run; refused for any other |
| `--provisioned-test-infrastructure` | `run.provisioned-test-infrastructure` | provisioned test infrastructure to run on instead of the capability profile's; any the Registry provides |
| `--tags` | `run.tags` | tag expression ANDed with the suite's; default `INFRAWEAVE_ACCEPT_TAGS` |
| `--features` | `run.features` | feature files, relative to `test/acceptance`, below the suite's features |
| `--stress` | `run.stress` | `INFRAWEAVE_ACCEPT_STRESS` for the run; `--stress` alone is `refuse=0.2,latency=500ms,cpus=0.5`; give a value as `--stress=<list>` |
| `--directory` | `run.directory` | new or empty run directory; default `test/acceptance/out/lab/<hosting-environment>/<capability-profile>`, emptied |
| `--plan` | `run.plan` | plan file whose selection the suite runs; a suite the plan selects nothing for prints `nothing selected` and exits 0 |
| `--record-features` | `run.record-features` | write `features.json` beside `result.json`: on `local-testcontainers` each feature's coverage from its own GOCOVERDIR, on any other infrastructure the whole run's as the suite's entry; refuses a working tree with uncommitted changes |
| `--all` | `run.all` | the native suite with Go's test cache off and its tests shuffled, `-count=1 -shuffle=on`, as `make accept ALL=1` and `make gate` run it; a features suite, which always runs uncached, refuses it; never in CI |
| `--fips` | `fips` | build with `GOFIPS140=certified` and run with `GODEBUG=fips140=only`, as `FIPS=1` |
| `--root`, `--terraform`, `--docker` | `run.root`, `run.terraform`, `run.docker` | the `local-docker-services` and `local-k3s-cluster` infrastructures' Terraform root, `test/terraform/local-docker-services` by default, and executables |
| `--version-control-provider` | `run.version-control-provider` | the VCS provider a run on `hosted-vcs-providers` reaches, as its `@version-control-provider:` tag names it: `github`, `gitlab`, `bitbucket-cloud`, `azure-devops` or `bitbucket-data-center`; required on `hosted-vcs-providers` |
| `--summary` | `run.summary` | a file, such as `$GITHUB_STEP_SUMMARY`, to append the run's outcome to as one Markdown line: passed, failed with what failed, or skipped with why |

The variables `run` sets for the acceptance suite (`INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT`,
`_TAGS`, `_FEATURES`, `_CUCUMBER`, `_OUT`, `_BINARY`, `INFRAWEAVE_LAB_MANIFEST`
and `GOWORK`) replace the inherited ones; the rest of the environment
passes through.

`--record-features` writes `features.json`, keyed by the checked-out
commit, beside `result.json`; it refuses a working tree that differs from
the commit and names the changed paths. On `local-testcontainers` it records each
feature's covered packages and steps, and each feature's `GOCOVERDIR`
stays below `cover/accept`, where the coverage baseline takes one entry
per feature from it; together they hold what an unrecorded run writes. On
`local-docker-services` and `local-k3s-cluster` the deployment's servers are not the
harness's subprocesses, so it records the suite's entry: every package
that ran in any `GOCOVERDIR` below the run's `coverage` directory, the
deployed server's `coverage/server` among them.

`run --hosting-environment local-machine --capability-profile
deployed-server-journeys` builds the pull request's server image with `-cover`,
deploys it beside the Docker services behind an HTTPS front it serves on
loopback, onboards through Dex, and once the scenarios pass offboards,
stops the server and copies its coverage to `coverage/server`; the
[deployed target](deployed-target.md) has the details.

### `infraweave-lab up`

`up --hosting-environment <hosting-environment> --capability-profile
<capability-profile>` provisions the capability profile's infrastructure, or
`--provisioned-test-infrastructure`'s, into `--directory` and runs no scenario. Both flags are
required, as for `run`. Preflight applies nothing when a
prerequisite is missing: for `local-docker-services`, a Docker CLI that reaches
no daemon, a Terraform other than the pinned release (naming both
versions), a missing services root, or a suite that declares an optional
provider. `local-k3s-cluster`'s Preflight is the same; it checks nothing
more, since k3s runs from the services root. Up writes the journal,
applies the owned resources and waits for each service, and on
`local-k3s-cluster` then for the cluster: its container's owner labels, then
the kubeconfig it exports reaching `/readyz` with one Ready node and the
namespace annotated with the owner. A cluster that does not become ready
fails `up`, and `run`, naming the check that last failed. Attach writes
`acceptance.json`, which `up` also prints. A
failed `up` keeps its diagnostics in `evidence/` and destroys what it
applied. `local-testcontainers`, which provisions nothing, is refused, and so is
`deployed-server-journeys`, whose server's public URL is a front that lives
only as long as the `run` that serves it, and `hosted-vcs-providers`, which deploys the
Docker services once for each feature file as `run` runs it.

Flags: `--hosting-environment` (`run.hosting-environment`, required),
`--capability-profile` (`run.capability-profile`, required), `--directory`
(`run.directory`, required), `--provisioned-test-infrastructure` (`run.provisioned-test-infrastructure`), and `--root`, `--terraform` and `--docker` as for
`run`.
Use `up` to keep a deployment between runs while you work against it, and
`down` when you are done.

### `infraweave-lab verify`

Reads the journal and manifest in `--directory` and checks the
deployment's controls, in order, provisioning and destroying nothing: the
manifest is the journal's, every service passes readiness, the Terraform
state holds resources the journal's owner owns, and Docker lists the
owner-labelled containers, volumes and networks. A deployment with a
cluster adds the cluster control: its containers are running, labelled
with the owner, suite and service and publish their ports on loopback,
the kubeconfig reaches `/readyz` with one Ready node, and the namespace
carries the owner annotation. It writes and prints `verify.json` and fails
naming the first control that fails. The two-owner controls are
`controls kubernetes`'s.

Flags: `--directory` (`run.directory`, required), and `--root`,
`--terraform` and `--docker` as for `run`, naming what `up` used. It reads
the journal of a `local-docker-services`, `local-k3s-cluster` or `hosted-vcs-providers` deployment,
acts through the infrastructure the manifest's `deployedOn` names, and refuses
any other journal.

### `infraweave-lab down`

Destroys what the journal in `--directory` owns once the Terraform state
and variables name the journal's owner, then reads back an empty state and
no container, volume or network with the owner's label, and only then
deletes the private inputs. A `deployed` run's Down first offboards and
copies the server's coverage out when the run's own process still holds
the server, and afterwards removes the image labelled with the owner and
reads its absence back. It writes and prints `cleanup.json`, and fails
when anything the run owned remains, keeping the journal. Run again, it
verifies absence again. On a `hosted-vcs-providers` run directory, whose journal names
it, it resumes the run's own cleanup from `vcs.json`: each
phase's deployment, the hooks, the root, the readback, the tunnel and the
container, recording each in `cleanup.json`'s `phases` and `vcs`.

Flags: `--directory` (`run.directory`, required), and `--root`,
`--terraform` and `--docker` as for `run`, naming what `up` used. It reads
the journal of a `local-docker-services`, `local-k3s-cluster` or `hosted-vcs-providers` deployment,
acts through the infrastructure the manifest's `deployedOn` names, and refuses
any other journal.

### `infraweave-lab controls`

Prints the help of `kubernetes`. `controls` proves a platform's failure
controls that `verify` cannot, since they provision and destroy: two
owners' deployments, each owner's records refused against the other's
resources, and cleanup that removes one owner and leaves the other.

#### `infraweave-lab controls kubernetes`

Provisions two owners' deployments of the `kubernetes` suite on
`local-k3s-cluster` into `--directory` (`run.directory`, new or empty,
required), one in `a` and one in `b`, and requires, in order:

1. both deployments verify;
2. `a`'s manifest rewritten to name `b`'s owner fails attachment, and `a`
   still verifies;
3. `a`'s cleanup journal rewritten to name `b`'s owner is refused before
   anything is destroyed, and both still verify;
4. `a`'s cluster, paused, fails verify, naming the check, and resumed,
   the same container verifies again;
5. destroying `a`, then cleaning it again, each verify absence while `b`
   still verifies.

Whatever happens, it then destroys each owner whose journal is still its
own, writes `controls.json` and prints it, and fails naming the first
control that fails; a failed cleanup keeps that owner's journal for
`down`. `--root`, `--terraform` and `--docker` are as for `run`. CI runs
them before the `kubernetes` suite.

### `infraweave-lab progress`

`progress <directory>` prints the newest record of the first eight
`progress.jsonl` files under the directory as one line, `acceptance
progress` and JSON, at once and every 30 seconds until interrupted, which
ends it with exit 0. `go test` buffers a test's output until the test
ends; the acceptance suite appends to `progress.jsonl` as it goes, so this
shows where a running suite is. Records keep bounded scalar fields only,
never a request body or an error. `--once` prints one snapshot and exits;
it is no setting.

### `infraweave-lab tunnel`

Runs a cloudflared quick tunnel, which needs no account, from a public
`trycloudflare.com` URL to a local origin on the runner. The
`hosted-vcs-providers` infrastructure opens its own tunnel in process, through the same package, as
its webhook path, so GitHub, Bitbucket Cloud and Azure DevOps can reach a
run's ingress; a cloud platform's tunnel exposes the runner's Dex, which
the cloud deployment trusts for onboarding. A session directory, readable by its owner alone, holds one
session's `session.json`, `ready.json`, `stop.json` and `result.json`.

#### `infraweave-lab tunnel install`

Downloads the cloudflared release `test/deps` pins, verifies its checksum
and writes it to `--destination` (`tunnel.destination`), a new file. Linux
only; an existing file is refused.

#### `infraweave-lab tunnel run`

Starts `--binary` (`tunnel.binary`) with an empty private configuration
and none of this process's credentials, tunnelling to `--origin`
(`tunnel.origin`, `http://127.0.0.1:<port>` or `http://localhost:<port>`),
in `--session-directory` (`tunnel.session-directory`). It stops a tunnel
that has not opened within 45 seconds, runs until `tunnel stop` or an
interrupt, and records how the session ended.

#### `infraweave-lab tunnel url`

Waits up to `--wait` (`tunnel.wait`, default 1m0s; 0 checks once) for the
tunnel in `--session-directory` to open and prints its URL. It fails
naming how cloudflared ended when it ended before printing its URL, the
45-second bound when it printed none within it, or the wait.

#### `infraweave-lab tunnel stop`

Asks the tunnel in `--session-directory` to stop, waits up to 15 seconds
for its recorded end, and fails when a tunnel that opened exited on its
own rather than on request.

### `infraweave-lab app`

Manages the GitHub App the `hosted-vcs-providers` infrastructure's github provider receives webhooks
through. Between runs its hook is parked at a fixed URL; a run leases the
hook to its own tunnel after journaling how to restore it. The App's
credentials come from the environment alone, never a flag or a file, and
every error is scrubbed of them.

#### `infraweave-lab app secret`

Derives the App's webhook secret from the App ID in
`INFRAWEAVE_TEST_VCS_USER` and the private key in
`INFRAWEAVE_TEST_VCS_TOKEN`, writes it to `--secret-file`
(`app.secret-file`), a new private file, and prints the key's fingerprint
and the readiness value to record as `LAB_GITHUB_HOOK_READY`. It makes no
API call. An operator runs it once, at setup.

#### `infraweave-lab app check`

Fails, naming the variable at fault, unless `LAB_GITHUB_APP_ID` and
`LAB_GITHUB_APP_PRIVATE_KEY` hold a valid App key,
`LAB_GITHUB_HOOK_READY` is that key's readiness and
`LAB_GITHUB_HOOK_PARKED_URL` is a valid parked URL. No API call, no
file. The `hosted-vcs-providers` infrastructure's github provider runs the same check in its
preflight and then compares the App's live hook with the parked one; `app
check` stays the local check an operator runs after setup.

#### `infraweave-lab app restore`

Restores the App hook of every cleanup journal in `--journal-directory`
(`app.journal-directory`, the manifest's `vcs.hookJournals`) through the
GitHub API, verifying every changed property, and fails naming each hook
it cannot restore. A directory without journals needs no credential. The
`hosted-vcs-providers` Down restores the hooks of its run's journals itself;
run it by hand for a run whose directory is gone.

### `infraweave-lab tls`

Prints the help of `issue`.

#### `infraweave-lab tls issue`

Creates `--directory` (`tls.directory`), new and readable by its owner
alone, and writes `gitea-ca.pem`, `gitea-cert.pem` and `gitea-key.pem`: a
CA and a server certificate it signs for `localhost`, `127.0.0.1` and
`::1`, with FIPS-compatible keys. The `local-docker-services` infrastructure issues its
own during `up`; this is for a deployment made another way.

### `infraweave-lab password`

Prints the help of `hash`.

#### `infraweave-lab password hash`

Reads the password as the first line of standard input, so it never
appears in a process list, and prints its hash in `--scheme`
(`password.scheme`): `pbkdf2`, the break-glass hash
`infraweave auth hash-password` prints, or `bcrypt` at cost 12, a Dex
static password. Spaces are part of the password; an empty one fails.

### `infraweave-lab maps`

`maps` builds the selection maps `plan` reads; it prints its help. `plan`
uses the maps at a pull request's merge-base, or the newest older ones,
and runs everything when none exist. Every pull request's run records
what it ran and joins it with the maps its plan read for what it skipped,
into `selection-maps-<merge commit>`; on a push to `main`, `publish`
rekeys the landed run's maps to the pushed commit with `maps publish`.

### `infraweave-lab maps features`

`maps features -o features.json [--commit <commit>] [--base <directory>]
[<fragment>...]` joins the `features.json` fragments that each
partition's and capability profile's `run --record-features` wrote:
every feature covers the union of the packages and steps its fragments
record, every capability profile under `capabilityProfiles`, keyed by its
ID, the union of its packages, and each entry records the run's commit
as its last pass. It refuses fragments of different commits, or of
another commit than `--commit`, and a feature or capability profile that
covers no package. The map is schema 2. With `--base`, the directory of `main`'s maps the run's plan
read, a feature or capability profile the run did not record keeps
`main`'s entry,
commit included, and a recorded feature keeps the paths confirmed misses
joined to `main`'s. Only the feature files under
`test/acceptance/features` and the capability profile files keep an
entry, so a
deleted one drops out and a nested fixture's recording never joins. A run that recorded no
feature gives no fragment and names its commit with `--commit`.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `maps.output` | file the joined map is written to; required |
| `--commit` | `maps.commit` | the run's commit; by default the fragments', required with none |
| `--base` | `maps.base` | directory of `main`'s maps the run's plan read; none joins nothing |

### `infraweave-lab maps reads`

`maps reads -o reads.json --commit <commit> [--base <directory>]
<recording directory>` merges the JSON lines each test binary appended to
the directory `INFRAWEAVE_TEST_READS` named into the read map
`reads.json`, through `test/repofiles`' merge: each package directory with
the files its tests read outside it and the directories they walked.
Every package with TestUnit or native TestAcc tests that `go list` finds
gets an entry: what its tests recorded; with `--base`, `main`'s entry
when Go's test cache replayed the package, so its tests recorded nothing;
otherwise an empty one, so `maps check` can tell a package the map never
saw from one that reads nothing. A recording of any other package, such
as a nested fixture module's test, and a deleted package drop out. A pull
request's unit runs on three systems and its native run write into
separate directories, which its `maps` job downloads into one, since each
binary's recording has a name of its own. A line that does not decode, or
a path that is not clean and relative, is refused, and so is a commit
that is not a full hash.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `maps.output` | file the read map is written to; required |
| `--commit` | `maps.commit` | the commit the recorded runs tested; required |
| `--base` | `maps.base` | directory of `main`'s maps the run's plan read; none joins nothing |

### `infraweave-lab maps fetch`

`maps fetch -o <directory> <commit>` downloads, with `gh`, the
`selection-maps-<commit>` artifact of the commit or of the newest of its
50 first parents that has one, as `plan` finds the maps of a merge-base,
and writes its `reads.json` and `features.json` into the directory, which
it creates. The `maps` and `misses` jobs fetch the maps of the pull
request's base this way, even when a run-everything path kept the plan
from reading them, so a package Go's cache replayed keeps `main`'s reads.
Finding none, or maps of another schema or commit, fails it.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `maps.output` | directory the maps are written into; required |

### `infraweave-lab maps publish`

`maps publish -o <directory> --commit <commit> [--misses <file>]...
<maps directory>` publishes the maps a landed pull request's run recorded
for the `main` commit whose tree that run tested: both maps' commit, and
each feature's that the run recorded, become `--commit`, while a feature
the run skipped keeps the commit of its last pass. It then joins each
confirmed miss of every `--misses` file, as `misses --output` writes it,
into its feature's entry: the paths changed before the miss. A feature the
maps no longer hold is skipped, and joining a miss the entry already
holds changes nothing, so `publish` passes every unexpired
`selector-misses` artifact on each push.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `maps.output` | directory the published maps are written into; required |
| `--commit` | `maps.commit` | the `main` commit the maps are published for; required |
| `--misses` | `maps.misses` | misses files whose confirmed misses join the map; none rekeys alone |

### `infraweave-lab maps check`

`maps check` checks the maps `main` published; the `publish` job runs it
on every push to `main`, after publishing. It fetches the newest
`selection-maps-<commit>` artifact of `HEAD` or its 50 first parents with
`gh`, or reads `--directory`, and fails when:

- the maps' commit is more than `--max-age` older than `HEAD`, which
  means publishing stopped;
- a package of `HEAD` with TestUnit or native TestAcc tests has no entry
  in `reads.json`;
- `features.json` has no entry for a feature file under
  `test/acceptance/features` with a scenario in a pull request partition,
  or for a capability profile on `local-docker-services` or
  `local-k3s-cluster`. A feature whose
  scenarios all run in labs needs none.

It prints the commits it compared and each problem as Markdown, for the
job summary. With no maps at all it fails too, as a plan without maps
runs everything.

| Flag | Setting | Meaning |
|---|---|---|
| `--directory` | `maps.directory` | directory holding `reads.json` and `features.json`; by default the newest artifact |
| `--max-age` | `maps.max-age` | how much older than `HEAD` the maps may be; `24h` |

### `infraweave-lab misses`

`misses --results <directory> --base-results <directory> --base <commit>`
confirms selection misses. A pull request runs only the features its plan
selects, so a feature an earlier change broke without selecting it passes
unseen until a later plan selects it. When a job of a pull request fails,
the `misses` job runs each failed feature again on the pull request's
base, through `infraweave-lab run --hosting-environment <hosting-environment>
--capability-profile <capability-profile> --features` as the failing run
ran it, with `--parallel-job-partition` when it ran in one, and `misses`
reads both sets of results: a directory per job, whose `cucumber.json`
files give the features with a failed or undefined step and whose
`result.json` the `capabilityProfile`, `parallelJobPartition` and FIPS
mode. Every plan selects
every package, since Go's test cache, not the plan, decides which
packages run, so only a feature can be a miss. A feature that fails on
the base too is a confirmed miss of an earlier change: `main` is red. Each
confirmed miss names the feature and the paths changed between its
recorded commit in `main`'s maps, its last pass, and the base, through
`git diff`; the change that broke it is among them. `--output` writes the
confirmed misses as JSON, which the job uploads as
`selector-misses-<run id>` and `maps publish` joins into the feature's
entry in the next maps `main` publishes, so the plan selects the feature
when those paths change again. A miss of a feature `main`'s maps lack, or
whose recorded commit `git` cannot compare, lists no path and says why.

It prints the report as Markdown, exits 0 whatever failed, and 1 only
when it cannot read the results, the maps or the base; the pull request's
own jobs decide whether it can merge.

| Flag | Setting | Meaning |
|---|---|---|
| `--results` | `misses.results` | directory of the pull request's results, a subdirectory per job; required |
| `--base-results` | `misses.base-results` | directory of the reruns on the base, laid out alike; required |
| `--base` | `misses.base` | the commit the reruns tested; required |
| `--maps` | `misses.maps` | directory of `main`'s maps the plan read; none lists no path |
| `--output` | `misses.output` | file the confirmed misses are written to as JSON |

### `infraweave-lab misses rerun`

`misses rerun --results <directory>` reads the pull request's results as
`misses` does and prints, as JSON, one run per capability profile,
parallel job partition and FIPS mode with its failed features,
`[{"capabilityProfile": "local-machine/product-feature-acceptance",
"parallelJobPartition": "core", "fips": false, "features":
["features/x.feature"]}]`, which the `misses` job runs on the base. A
failure whose job left no `result.json` names no capability profile and is
left out.

| Flag | Setting | Meaning |
|---|---|---|
| `--results` | `misses.results` | directory of the pull request's results; required |

### `infraweave-lab bootstrap`

`bootstrap <root>/<cloud>` applies one of the one-time roots under
`test/terraform/cloud`, such as `landing-zone/aws` or
`objectstore/google`, whose state lives in the state bucket, and
writes the GitHub environment secrets that
`test/terraform/cloud/bootstrap.yaml` maps from its outputs. The
mapping is strict YAML: the bucket, its region, the backend profile and
the operator user, then each root's state key, the roots it requires, its
environment, `secrets` (secret name to output, then a key path into the
output's object) and `manual`, the secrets a maintainer writes by hand.

It refuses to run when `CI` or `GITHUB_ACTIONS` is set. Preflight then
fails naming the check: `inputs` (the root's `terraform.tfvars` sets every
variable without a default), `operator identity` (the `infraweave-lab`
AWS profile signs in as `user/infraweave-lab-operator`), `state bucket`,
`prerequisite <root>` (that root's state is in the bucket) and
`GitHub environment <name>`. It prints the plan's summary, redacted, and
applies that saved plan only after you type the root's name at
`Type <root>/<cloud> to apply this plan:`; anything else, or the end of
the input, applies nothing. There is no `--yes`. An empty plan skips the
prompt. Each mapped output is then sealed to the environment's public key
and written through the GitHub API as your `gh auth token`; no value is
printed, logged or passed as an argument. The runbook is in
[bootstrap.md](bootstrap.md).

`--check [<root>/<cloud>]` applies nothing: it prints, per environment,
the mapped and manual secrets the environment lacks, and fails when any
is missing.

| Flag | Setting | Meaning |
|---|---|---|
| `--check` | none | list the missing secrets instead of applying |
| `--directory` | `bootstrap.directory` | private directory for the stage's provider data, log, saved plan and `bootstrap.json`; default a new temporary one |
| `--repo` | `bootstrap.repo` | the repository whose environments get the secrets; default `weaveplatform/infraweave` |
| `--terraform` | `bootstrap.terraform` | the Terraform executable; default `terraform` on the `PATH` |

The directory keeps the log, scrubbed of every output value, and
`bootstrap.json`: the redacted plan summary, whether it applied, and the
names of the secrets written. The saved plan, which holds the plan's
values, is deleted when the command ends.

### `infraweave-lab fips-gate`

The `fips-only` check: every certified FIPS shard the plan selects must
have passed on the exact source the run tested. Each FIPS job records
its shard's receipt; `fips-only` checks every receipt the run's attempts
uploaded. A shard is `unit`, `native` or a partition of the FIPS matrix
`matrix --fips` prints.

#### `infraweave-lab fips-gate record`

Writes the shard's receipt, `result.json`, and the source it tested,
`revision.json`, into `--directory` (`fips-gate.directory`), which it
creates. The source is `PR_HEAD`, `PR_BASE`, `GITHUB_RUN_ID`,
`GITHUB_RUN_ATTEMPT` and git's commit and tree of the checkout. The
receipt holds `--shard` (`fips-gate.shard`), `--status`
(`fips-gate.status`, the suite step's outcome) and the seconds since the
Unix time in `--started` (`fips-gate.started`). A shard whose step
succeeded must prove it, or `record` fails: a partition by
`cover/accept/cucumber.json` with at least one scenario and step and every
step passed, `native` by `cover/go-acceptance-packages/runtime-crypto-mode.txt` naming
the certified module. The receipt holds counts, never a scenario's name
or text.

#### `infraweave-lab fips-gate check`

Reads every `result.json` below `--directory` and the FIPS jobs' results
from `FIPS_CHILDREN`, the `needs` context as JSON, and fails unless:

- `fips-unit` succeeded when `--unit` (`fips-gate.unit`, default `true`)
  and was skipped otherwise, and `fips-tests` succeeded when `--matrix`
  (`fips-gate.matrix`) lists a shard and was skipped otherwise;
- the matrix lists each shard once, never `unit`, with its own partition
  (none for `native`) and a budget above 60 and at most 90 minutes, and
  holds `native` and the unit shard when `--everything`
  (`fips-gate.everything`, default `true`);
- every receipt names a selected shard and an attempt of this run up to
  the current one, describes the tested source and run, and is the only
  one for its shard and attempt;
- each selected shard's latest attempt succeeded, with the crypto mode
  for `native` and a nonempty census for a partition. A partial rerun
  keeps an earlier attempt's success.

It writes `summary.json` into the directory and prints each shard's
seconds and attempt. Give the booleans as `--unit=<value>`.

### `infraweave-lab mtimes`

Sets every file of `HEAD`'s tree in the repository holding the working
directory to a time derived from its content, then every directory
holding one, the root and every directory directly in it to one fixed
time, 2000-01-01. Go's test cache keys a file a test opens by its size and
modification time, and a directory a test lists by its own stat and its
entries' names and stats; a checkout stamps every file with the time it
wrote it, so without this a test that opens a file runs again in every
checkout. A time taken from content is the same in every checkout that
holds the content, a pull request's run and its squash merge on `main`
alike, where a commit's time would differ and rerun, on every pull request
after a merge, each test that opens a file the merge changed. The fixed directory time keys
a listing on what the directory holds, so a change below it reaches only
the tests that read the changed file. The root's directories are entries
of every listing of the root, and their times move without a tracked file
changing: git moves `.git`'s whenever it takes its index lock, as the `git
status` of `go build`'s version stamping does, and a run's outputs move
`cover`'s and `bin`'s. `unit` restamps them before its tests, and its
tests' and the native suite's git commands run with
`GIT_OPTIONAL_LOCKS=0`, which takes no lock for an optional index
refresh. CI runs `mtimes` after the checkout, which needs no history,
and before `make test`.

It runs `git ls-tree -r -z --full-tree HEAD` and `git diff --no-renames
--name-only -z HEAD`. A file's time is 1980-01-01 plus the first 60 bits
of its object ID, as 100-nanosecond ticks, modulo the ticks before
2000-01-01: in the past, as Go refuses to cache a test that opened a file
modified in its last two seconds, and on a tick NTFS stores exactly. Two
contents of one file that share both a size and a time replay each
other's results; with about 6.3e15 ticks that is a chance of about one in
6e15. A path missing from the working tree, a symbolic link, a file that
differs from `HEAD` and one `HEAD` does not hold keep their times: stamped
with `HEAD`'s content's time, an edit of the same size would replay a
stale cached result. It changes times alone, never content, takes no flag
and prints `mtimes: set <n> files to their content's time and <m>
directories to 2000-01-01`.

### `infraweave-lab changed`

`changed --workflow <file> --job <name>` decides whether a scheduled job
has something to run: nothing reruns unchanged code on a schedule, so the
job runs only when something it covers changed since its last pass. The
last pass is the newest of the workflow's newest 100 completed runs on
`main`, other than the deciding run (`GITHUB_RUN_ID`), in which every job
of that name, or matrix leg of it (the name, a space and more), concluded
success; a run that skipped the job is no pass. `changed` diffs that run's
commit to `HEAD` and reports a change when:

- a changed path matches `--paths`;
- a changed path is an input of the main-module packages `--packages`
  and their tests depend on, as `go list -deps -test` lists them: a
  source, test or embedded file, a Go file added to or deleted from their
  directories, their `testdata`, or `go.mod` and `go.sum`, which pin every
  dependency's version;
- the plan from the last pass's commit selects a feature of one of
  `--parallel-job-partitions`, or everything;
- the `--inputs` file differs from the one file of the `inputs-<job>`
  artifact the last pass uploaded, or that pass kept none.

Whatever it cannot establish counts as a change, so the job runs: no pass,
a commit the checkout lacks, or a `gh`, `git`, `go list` or plan failure.
It prints its decision as one Markdown line for the job summary,
`**<job>** has nothing to run: nothing it covers changed since its last
pass, ...` or `**<job>** runs: <reasons>. ...`, and appends
`run=<true|false>` and `last-pass=<commit>` to `--output`. It exits 0
whatever it decides, and 1 only when the settings name no workflow, no job
or nothing the job covers, or `--output` cannot be written.

A workflow runs it in a `changed` job that the scheduled jobs need, so a
job with nothing to run is skipped and is no pass; a dispatched run skips
the decision and always runs. The decision needs the full history
(`fetch-depth: 0`) and `actions: read`.

| Workflow | Job | What it covers |
|---|---|---|
| `nightly.yml` | `postgres-next` | `--packages` `./internal/.../pg`, `./internal/platform/sql/...` and `./internal/platform/queue/...`, the store packages, and `--paths test/deps/images.go`, the next major's image |
| `nightly.yml` | `stress`, the weekly run | `--parallel-job-partitions` `terraform-plans`, `terraform-vcs`, `terraform`, `run-credentials` and `runs` |
| `vendors-upstream.yml` | `vendors-upstream` | `--inputs`: the release indexes as `tools/vendorsfixtures` trims them, without their fetch dates, and `--packages ./internal/vendors/internal/index/...`, their readers |

| Flag | Setting | Meaning |
|---|---|---|
| `--workflow` | `changed.workflow` | workflow file whose runs hold the job's passes; required |
| `--job` | `changed.job` | the job's name in the runs; required |
| `--packages` | `changed.packages` | `go list` patterns whose main-module dependencies the job covers |
| `--paths` | `changed.paths` | slash-separated path patterns: one ending in `/` matches every path below it, any other is `path.Match`'s |
| `--parallel-job-partitions` | `changed.parallel-job-partitions` | parallel job partitions whose features the job runs |
| `--inputs` | `changed.inputs` | file of the job's inputs from outside the repository, compared with the last pass's `inputs-<job>` artifact |
| `--output` | `changed.output` | file the decision is appended to, `$GITHUB_OUTPUT` in Actions |

### `infraweave-lab baseline`

`main`'s coverage baseline lets a pull request enforce the coverage gate
over the whole tree while running only what its change selects. It holds
one entry per unit system, `unit/<system>`, one for the Go acceptance
packages, `go-acceptance-packages`, one per feature file,
`feature/<path>`, one per capability profile,
`capability-profile/<hosting-environment>/<name>`, and one per parallel
job partition,
`capability-profile/local-machine/product-feature-acceptance/<partition>`.
Unit and `go-acceptance-packages` entries are the text profiles `go test
-coverprofile` writes, which Go's test cache replays, so every run
produces them. The other entries are the counters of the `GOCOVERDIR`s a
recorded parallel job partition and a capability profile write: a
feature's is its directory below `cover/accept/by-feature`; a partition's
is the test binary's own counters and the processes every feature shares;
a capability profile's is every `GOCOVERDIR` below its cover directory. A meta file
describes a whole instrumented binary, about 1.3 MB for `infraweave`, and
every feature that ran the binary would hold a copy, so a baseline keeps
one copy of each in `meta/`, and each covdata entry only its counters,
compacted to one file per binary with `go tool covdata merge`.

A capability profile's or partition's entry holds what its test binary
and the processes every feature shares covered, which a run of some of its
features covers only in part. A run that produces such an entry keeps
`main`'s earlier ones beside it as parts, `<entry>@<commit>`, until the
others cover every block a part alone covers; a block of a file changed since the part's
commit no longer counts.

An entry recorded at an older commit holds the blocks of every file
changed since at the file's old line ranges. A feature the plan skipped
covers nothing in a changed package, so those blocks are uncovered
statements the tree no longer has; counted, they would lower their
package's coverage. The gate leaves out each entry's blocks of the files
changed between its commit and the checked-out tree.

A baseline directory holds `baseline.json`, schema 2, which names the commit whose
run wrote it and each entry's kind (`profile` or `covdata`) and commit,
`entries/<entry>/` and `meta/`. The coverage job uploads it as the
`coverage-baseline-<commit>` artifact; `main` republishes the landed
run's under its own commit beside the selection maps, and the plan reads
maps only from a commit that has both.

#### `infraweave-lab baseline merge`

`baseline merge -o <directory> --commit <commit> [--base <directory>]
[--cover <directory>] <run directory>` reads the `cover-*` artifacts a
run uploaded, downloaded each into a directory of its name below the run
directory. A name is matched exactly against the working tree's capability
profiles and parallel job partitions, with each `/` of an ID written `-`:

| Artifact | Entry |
|---|---|
| `cover-unit-<system>/coverage.out` | `unit/<system>` |
| `cover-local-machine-go-acceptance-packages/coverage.out` | `go-acceptance-packages` |
| each feature directory below `cover-local-machine-product-feature-acceptance-<partition>/by-feature` | `feature/<path>` |
| `cover-local-machine-product-feature-acceptance-<partition>`'s own counters and `by-feature-shared` | `capability-profile/local-machine/product-feature-acceptance/<partition>` |
| every `GOCOVERDIR` below `cover-<hosting-environment>-<capability-profile>` | `capability-profile/<hosting-environment>/<capability-profile>` |

Each entry the run produced replaces `--base`'s, a capability profile's
or parallel job partition's keeping the base's as parts while they cover
what the run's does not, and the base's other entries stay while the
working tree still has their feature file, capability profile or parallel
job partition, so a deleted one drops out. A baseline of another schema
fails the merge. Without `--base` the
baseline holds what the run produced alone, as when the plan selects
everything. Any other artifact, a partition run without per-feature
coverage and a profile artifact without `coverage.out` fail the merge.
`--cover` writes the result as one text profile,
`<cover>/baseline/coverage.out`, which `make cover` merges: each block
once, with the highest count any entry recorded, without each entry's
blocks of the files `git diff` lists between its commit and `HEAD`. The
history back to the oldest entry's commit must be there, or the merge
fails. It prints the counts it ran, kept, dropped and superseded, and
each dropped entry, as Markdown for the job summary.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `baseline.output` | directory to write the baseline to, which must not exist or be empty; required |
| `--commit` | `baseline.commit` | commit the run tested; required |
| `--base` | `baseline.base` | directory of the baseline the run's plan named, as `baseline fetch` writes it |
| `--cover` | `baseline.cover` | directory to write the merged coverage to for `make cover`, as `baseline/coverage.out` |

#### `infraweave-lab baseline check`

`baseline check --commit <commit> <directory>` reads the baseline in the
directory back as a pull request's coverage gate reads it: `baseline.json`
loads and names `--commit`, each `profile` entry holds its `coverage.out`,
and each `covdata` entry's counter files have their meta files in `meta/`.
A merge that fails partway leaves `entries/` and `meta/` without
`baseline.json`; the `publish coverage · local-machine · vcs-provider-integration` job runs `baseline check` before it
uploads the `coverage-baseline-<commit>` artifact, the newest of that name
and so the one every plan reading the commit fetches, so such a directory
fails the job instead of being published.

| Flag | Setting | Meaning |
|---|---|---|
| `--commit` | `baseline.commit` | commit the baseline must name; required |

#### `infraweave-lab baseline fetch`

`baseline fetch -o <directory> <commit>` downloads the newest unexpired
`coverage-baseline-<commit>` artifact with `gh` and checks that its
`baseline.json` names that commit. The coverage job passes the plan's
`maps` commit, whose baseline `main` published with the maps. An archive
name outside the directory, a name the archive repeats and an archive
over 2 GiB are refused. A commit with no unexpired artifact, as a
documentation-only or release-only merge leaves, exits 3 naming the commit;
every other failure exits 1.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `baseline.output` | directory to download the baseline into, which must not exist or be empty; required |

#### `infraweave-lab baseline publish`

`baseline publish -o <directory> --commit <commit> <directory>` copies
the baseline a landed pull request's run left as the baseline of
`--commit`, the commit on `main` the pull request became with the same
tree: the baseline and every entry the run produced name it, and the
entries kept from older runs keep their commits. The `publish` workflow
runs it on every push to `main`.

| Flag | Setting | Meaning |
|---|---|---|
| `--output`, `-o` | `baseline.output` | directory to write the published baseline to, which must not exist or be empty; required |
| `--commit` | `baseline.commit` | `main`'s commit; required |

### `infraweave-lab gocache`

A pull request's Actions cache is scoped to its branch, so `main` cannot
restore it, and `main` runs no test to build a cache of its own. So the
jobs that build and test on the cache restored from `main` (`unit` on each
system, `native`, `fips-unit` and the FIPS shards) carry what they used to
`main`: the `go-cache` action ages every entry after the restore, the
`go-cache-pack` action packs the entries the job used or wrote into the
`go-cache-<kind>-<system>-<arch>-<job>` artifact at its end, and `publish`
unpacks the landed run's artifacts on each system and saves the result as
`go-cache-v1-<kind>-<system>-<arch>-<commit>`, which the next pull
requests restore. Go sets an entry's time to the time of use only when the
time is more than an hour old, and trims an entry unused for five days;
an entry restored minutes after `main` saved it would keep its time
through its use and be left out of the pack, so `age` sets every entry two
hours back.

#### `infraweave-lab gocache age`

`gocache age --directory <cache>` sets the time of every entry of the
cache, every file in its two-hex-digit directories, to two hours ago, and
prints that time in RFC 3339. The `go-cache` action writes it to
`$GITHUB_ENV` as `INFRAWEAVE_LAB_GOCACHE_SINCE`.

| Flag | Setting | Meaning |
|---|---|---|
| `--directory` | `gocache.directory` | Go's build and test cache, `go env GOCACHE`; required |

#### `infraweave-lab gocache pack`

`gocache pack --directory <cache> --since <time> -o <archive>` writes the
entries whose time is after `--since`, those the job used or wrote since
`age`, with the output each such index entry names, to a zstd-compressed
tar, and prints `Go cache: packed <n> of <m> entries, used or written
since <time>, into <size> MB.` for the job summary. Go does not rewrite
an output it puts again with the same content, so its time stays where
`age` set it: a test that reruns and reads the same variables, or writes
the same coverage profile, as an earlier run writes a new index entry
naming such an output. Packed alone, that entry would send the next job
to an output `main`'s cache lacks, and the test would rerun.

| Flag | Setting | Meaning |
|---|---|---|
| `--directory` | `gocache.directory` | Go's build and test cache; required |
| `--since` | `gocache.since` | the time `age` printed; required |
| `--output`, `-o` | `gocache.output` | archive to write; required |

#### `infraweave-lab gocache unpack`

`gocache unpack --directory <cache> <archive>...` writes each archive's
entries into the cache with the current time and prints how many it
wrote. It refuses an entry that is not a regular file directly in a
two-hex-digit directory. An entry two archives hold is the same file, as
Go names an entry by its content's hash.

| Flag | Setting | Meaning |
|---|---|---|
| `--directory` | `gocache.directory` | Go's build and test cache; required |

### `infraweave-lab issue`

Files a failed scheduled run: it comments on the open issue whose title
is `--title` (`issue.title`) exactly, or opens one with that title. The
text names the run's suite and provider, its commit, the Actions run and
each phase that failed with the first line of its error, from the run's
`--result` (`issue.result`); a result it cannot read still files the
issue, naming why. It runs `gh`, which reads `GH_TOKEN` and `GH_REPO`.
`vcs-provider-integration.yml` runs it for a provider whose run failed, with the title
`local-machine · vcs-provider-integration failed on <provider>`.

### Commands that do not exist

- There is no `onboard` or `offboard` command: a platform that deploys
  infraweave calls onboarding and offboarding through its hooks.
- There is no `pki` command: `tls issue` writes the TLS fixture.
- There is no other binary of this name and no Python coordinator:
  `tunnel install` and `password hash` are the only way to install the
  tunnel and hash a password.

## Settings

A setting is a flag, an `INFRAWEAVE_LAB_*` environment variable or a key
of the `--config` YAML file, and the first of those that is set wins:
**flag > environment > file > default**. The variable is
`INFRAWEAVE_LAB_` and the key in upper case with `.` and `-` as `_`.

The file is decoded strictly, with viper's `UnmarshalExact`: a key that
names no setting fails every command, including one that ignores that
setting. A command binds only its own flags, so a file may hold every
command's settings. The file holds `fips` at the top and one section each
for `plan`, `matrix`, `unit`, `run`, `tunnel`, `app`, `tls`, `password`,
`maps`, `misses`, `bootstrap`, `fips-gate`, `changed`, `baseline`, `gocache`
and `issue`, whose keys are their commands' flag names. Flags that are no
setting are never bound: `--config`,
`--help`, `--version`, `plan --explain`, `progress --once` and
`bootstrap --check`. The App's credentials, the GitHub token and
passwords are never settings.

| Key | Flag | Environment | Default | Commands |
|---|---|---|---|---|
| `fips` | `--fips` | `INFRAWEAVE_LAB_FIPS` | `false` | `matrix`, `unit`, `run` |
| `matrix.plan` | `--plan` | `INFRAWEAVE_LAB_MATRIX_PLAN` | none | `matrix` |
| `plan.base` | `--base` | `INFRAWEAVE_LAB_PLAN_BASE` | merge-base of `HEAD` and `origin/main` | `plan` |
| `plan.head` | `--head` | `INFRAWEAVE_LAB_PLAN_HEAD` | the working tree | `plan` |
| `plan.maps` | `--maps` | `INFRAWEAVE_LAB_PLAN_MAPS` | fetch `selection-maps-<commit>` | `plan` |
| `plan.format` | `--format` | `INFRAWEAVE_LAB_PLAN_FORMAT` | `json` | `plan` |
| `unit.packages` | `--packages` | `INFRAWEAVE_LAB_UNIT_PACKAGES` | `./...` | `unit` |
| `unit.profile` | `--profile` | `INFRAWEAVE_LAB_UNIT_PROFILE` | `cover/unit/coverage.out` | `unit` |
| `unit.all` | `--all` | `INFRAWEAVE_LAB_UNIT_ALL` | `false` | `unit` |
| `unit.parallel` | `--parallel` | `INFRAWEAVE_LAB_UNIT_PARALLEL` | `0`, the CPU count | `unit` |
| `run.hosting-environment` | `--hosting-environment` | `INFRAWEAVE_LAB_RUN_HOSTING_ENVIRONMENT` | none; required | `run`, `up`, `capability-profile list`, `capability-profile show` |
| `run.capability-profile` | `--capability-profile` | `INFRAWEAVE_LAB_RUN_CAPABILITY_PROFILE` | none; required | `run`, `up`, `capability-profile show` |
| `run.parallel-job-partition` | `--parallel-job-partition` | `INFRAWEAVE_LAB_RUN_PARALLEL_JOB_PARTITION` | none, every parallel job partition | `run` |
| `run.provisioned-test-infrastructure` | `--provisioned-test-infrastructure` | `INFRAWEAVE_LAB_RUN_PROVISIONED_TEST_INFRASTRUCTURE` | the capability profile's | `run`, `up` |
| `run.tags` | `--tags` | `INFRAWEAVE_LAB_RUN_TAGS` | `INFRAWEAVE_ACCEPT_TAGS`, or none | `run` |
| `run.features` | `--features` | `INFRAWEAVE_LAB_RUN_FEATURES` | the suite's features | `run` |
| `run.stress` | `--stress` | `INFRAWEAVE_LAB_RUN_STRESS` | none | `run` |
| `run.directory` | `--directory` | `INFRAWEAVE_LAB_RUN_DIRECTORY` | `test/acceptance/out/lab/<hosting-environment>/<capability-profile>` for `run`; required for `up`, `verify`, `down`, `controls kubernetes` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `run.plan` | `--plan` | `INFRAWEAVE_LAB_RUN_PLAN` | none | `run` |
| `run.root` | `--root` | `INFRAWEAVE_LAB_RUN_ROOT` | `test/terraform/local-docker-services` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `run.terraform` | `--terraform` | `INFRAWEAVE_LAB_RUN_TERRAFORM` | `terraform` on the `PATH` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `run.docker` | `--docker` | `INFRAWEAVE_LAB_RUN_DOCKER` | `docker` on the `PATH` | `run`, `up`, `verify`, `down`, `controls kubernetes` |
| `run.version-control-provider` | `--version-control-provider` | `INFRAWEAVE_LAB_RUN_VERSION_CONTROL_PROVIDER` | none; required on `hosted-vcs-providers` | `run` |
| `run.summary` | `--summary` | `INFRAWEAVE_LAB_RUN_SUMMARY` | none | `run` |
| `tunnel.destination` | `--destination` | `INFRAWEAVE_LAB_TUNNEL_DESTINATION` | required | `tunnel install` |
| `tunnel.binary` | `--binary` | `INFRAWEAVE_LAB_TUNNEL_BINARY` | required | `tunnel run` |
| `tunnel.origin` | `--origin` | `INFRAWEAVE_LAB_TUNNEL_ORIGIN` | required | `tunnel run` |
| `tunnel.session-directory` | `--session-directory` | `INFRAWEAVE_LAB_TUNNEL_SESSION_DIRECTORY` | required | `tunnel run`, `url`, `stop` |
| `tunnel.wait` | `--wait` | `INFRAWEAVE_LAB_TUNNEL_WAIT` | `1m0s` | `tunnel url` |
| `app.secret-file` | `--secret-file` | `INFRAWEAVE_LAB_APP_SECRET_FILE` | required | `app secret` |
| `app.journal-directory` | `--journal-directory` | `INFRAWEAVE_LAB_APP_JOURNAL_DIRECTORY` | required | `app restore` |
| `tls.directory` | `--directory` | `INFRAWEAVE_LAB_TLS_DIRECTORY` | required | `tls issue` |
| `password.scheme` | `--scheme` | `INFRAWEAVE_LAB_PASSWORD_SCHEME` | required | `password hash` |
| `maps.output` | `--output`, `-o` | `INFRAWEAVE_LAB_MAPS_OUTPUT` | required | `maps features`, `maps reads`, `maps fetch`, `maps publish` |
| `maps.commit` | `--commit` | `INFRAWEAVE_LAB_MAPS_COMMIT` | required; for `maps features` the fragments' | `maps features`, `maps reads`, `maps publish` |
| `maps.base` | `--base` | `INFRAWEAVE_LAB_MAPS_BASE` | none | `maps features`, `maps reads` |
| `maps.misses` | `--misses` | `INFRAWEAVE_LAB_MAPS_MISSES` | none | `maps publish` |
| `maps.directory` | `--directory` | `INFRAWEAVE_LAB_MAPS_DIRECTORY` | the newest artifact | `maps check` |
| `maps.max-age` | `--max-age` | `INFRAWEAVE_LAB_MAPS_MAX_AGE` | `24h0m0s` | `maps check` |
| `misses.results` | `--results` | `INFRAWEAVE_LAB_MISSES_RESULTS` | required | `misses`, `misses rerun` |
| `misses.base-results` | `--base-results` | `INFRAWEAVE_LAB_MISSES_BASE_RESULTS` | required | `misses` |
| `misses.base` | `--base` | `INFRAWEAVE_LAB_MISSES_BASE` | required | `misses` |
| `misses.maps` | `--maps` | `INFRAWEAVE_LAB_MISSES_MAPS` | none | `misses` |
| `misses.output` | `--output` | `INFRAWEAVE_LAB_MISSES_OUTPUT` | none | `misses` |
| `bootstrap.directory` | `--directory` | `INFRAWEAVE_LAB_BOOTSTRAP_DIRECTORY` | a new private temporary directory | `bootstrap` |
| `bootstrap.repo` | `--repo` | `INFRAWEAVE_LAB_BOOTSTRAP_REPO` | `weaveplatform/infraweave` | `bootstrap` |
| `bootstrap.terraform` | `--terraform` | `INFRAWEAVE_LAB_BOOTSTRAP_TERRAFORM` | `terraform` on the `PATH` | `bootstrap` |
| `fips-gate.directory` | `--directory` | `INFRAWEAVE_LAB_FIPS_GATE_DIRECTORY` | required | `fips-gate record`, `check` |
| `fips-gate.shard` | `--shard` | `INFRAWEAVE_LAB_FIPS_GATE_SHARD` | required | `fips-gate record` |
| `fips-gate.status` | `--status` | `INFRAWEAVE_LAB_FIPS_GATE_STATUS` | required | `fips-gate record` |
| `fips-gate.started` | `--started` | `INFRAWEAVE_LAB_FIPS_GATE_STARTED` | required | `fips-gate record` |
| `fips-gate.matrix` | `--matrix` | `INFRAWEAVE_LAB_FIPS_GATE_MATRIX` | required | `fips-gate check` |
| `fips-gate.unit` | `--unit` | `INFRAWEAVE_LAB_FIPS_GATE_UNIT` | `true` | `fips-gate check` |
| `fips-gate.everything` | `--everything` | `INFRAWEAVE_LAB_FIPS_GATE_EVERYTHING` | `true` | `fips-gate check` |
| `changed.workflow` | `--workflow` | `INFRAWEAVE_LAB_CHANGED_WORKFLOW` | required | `changed` |
| `changed.job` | `--job` | `INFRAWEAVE_LAB_CHANGED_JOB` | required | `changed` |
| `changed.packages` | `--packages` | `INFRAWEAVE_LAB_CHANGED_PACKAGES` | none | `changed` |
| `changed.paths` | `--paths` | `INFRAWEAVE_LAB_CHANGED_PATHS` | none | `changed` |
| `changed.parallel-job-partitions` | `--parallel-job-partitions` | `INFRAWEAVE_LAB_CHANGED_PARALLEL_JOB_PARTITIONS` | none | `changed` |
| `changed.inputs` | `--inputs` | `INFRAWEAVE_LAB_CHANGED_INPUTS` | none | `changed` |
| `changed.output` | `--output` | `INFRAWEAVE_LAB_CHANGED_OUTPUT` | none | `changed` |
| `baseline.output` | `--output`, `-o` | `INFRAWEAVE_LAB_BASELINE_OUTPUT` | required | `baseline merge`, `fetch`, `publish` |
| `baseline.commit` | `--commit` | `INFRAWEAVE_LAB_BASELINE_COMMIT` | required | `baseline merge`, `check`, `publish` |
| `baseline.base` | `--base` | `INFRAWEAVE_LAB_BASELINE_BASE` | none | `baseline merge` |
| `baseline.cover` | `--cover` | `INFRAWEAVE_LAB_BASELINE_COVER` | none | `baseline merge` |
| `gocache.directory` | `--directory` | `INFRAWEAVE_LAB_GOCACHE_DIRECTORY` | required | `gocache age`, `pack`, `unpack` |
| `gocache.since` | `--since` | `INFRAWEAVE_LAB_GOCACHE_SINCE` | required | `gocache pack` |
| `gocache.output` | `--output`, `-o` | `INFRAWEAVE_LAB_GOCACHE_OUTPUT` | required | `gocache pack` |
| `issue.title` | `--title` | `INFRAWEAVE_LAB_ISSUE_TITLE` | required | `issue` |
| `issue.result` | `--result` | `INFRAWEAVE_LAB_ISSUE_RESULT` | required | `issue` |

A file that keeps a local deployment's settings:

```yaml
run:
  directory: /tmp/lab-policies
  terraform: /opt/terraform-1.14/terraform
```

```sh
infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows --config lab.yaml
infraweave-lab verify --config lab.yaml
infraweave-lab down --config lab.yaml
```

## When to use what

**Local development.**

- `infraweave-lab plan --format text` before pushing, to see what CI will
  run and why; `--explain <entry>` when something is selected that you do
  not expect.
- `infraweave-lab run --hosting-environment local-machine --capability-profile
  product-feature-acceptance --parallel-job-partition <partition>` to run
  one partition as its CI job
  does, with `--features` and `--tags` to narrow it to what you are
  working on, and `--fips` or `--stress` to reproduce a FIPS or stress
  failure.
- `infraweave-lab up --hosting-environment local-machine --capability-profile
  <capability-profile> --directory <dir>`, `verify` and `down` to
  keep a `local-docker-services` or `local-k3s-cluster` deployment while you work
  against it, and to check its controls without provisioning again.
- `infraweave-lab controls kubernetes --directory <dir>` after changing
  the cluster, the services root or cleanup, to prove two owners never
  reach each other's resources.
- `infraweave-lab progress test/acceptance/out` in a second terminal while
  a long suite runs.

**CI on a pull request.** Go's cache, restored from `main`, decides the
packages: `make test` on three systems and `run` of `go-acceptance-packages` run every package
and Go skips the unchanged. `plan` decides the rest: each selected
partition runs `run` of `product-feature-acceptance` with
`--parallel-job-partition <partition>` and the plan's features, a selected
runner-local capability profile runs `run --hosting-environment local-machine
--capability-profile <capability-profile> --directory "$RUNNER_TEMP/..."`,
and the FIPS shards run with `--fips` when the plan selects FIPS. CI
uploads each run directory's evidence. A job that fails runs `misses`.
This run is the only gating run. See
[README.md](README.md#what-runs-where).

**Push to `main`.** No suite runs. The `publish` job publishes the landed
run's maps, coverage baseline and Go caches, and runs `maps check`.

**Nightly.** Only what pull requests never run, each only when something
it covers changed since its last pass: postgres-next, the newest tool
releases, and the VCS providers, one `run` of `vcs-provider-integration`
with `--version-control-provider <provider>` each, whose coverage then
replaces `local-machine/vcs-provider-integration`'s entry of `main`'s
baseline.

**Weekly, before a release and on dispatch.** `run --stress` on the
stress partitions, weekly and on dispatch with no approval; and,
approved once per run, the cloud suites (`objectstore-cloud`,
`kek-cloud`, `federation-<cloud>` and `workers-<cloud>`). A weekly run is skipped when nothing it covers
changed since its last pass; a pre-release or dispatched run always
runs. A cloud suite's run on `main` posts the commit status
`cloud/<suite>`, which `release-check` reads on release-please's pull
request.

**Once per cloud.** `bootstrap <root>/<cloud>` from a maintainer's
machine, never from CI, when a one-time root changes.

## Decisions

The maintainer's decisions so far, as the tool's rules.

**`--provisioned-test-infrastructure` overrides the capability profile's.** `run` and `up` run or
provision on the named infrastructure instead of the one the capability profile file names;
the suite's scenarios and partition stay the same.

**An empty plan runs nothing and passes.** `run --plan` with nothing
selected for the suite prints `nothing selected` and exits 0.

**One entry point, one path per target.** `infraweave-lab` starts every
acceptance run; `make accept` calls `run`. `TestAccFeatures` serves
`local-testcontainers` alone and refuses `INFRAWEAVE_LAB_MANIFEST`; every run
against a manifest goes through `TestE2EFeatures`.

**Go's cache decides the packages.** The unit and native runs use only
flags Go's test cache accepts and restore the cache from `main`; `plan`
covers features, suites, images and FIPS alone.

**The census is strict on every platform.** A features run passes only
when at least one scenario ran and every step passed, on `local-testcontainers` as
on every other platform, so a skipped or undefined step fails it.

**`verify` is read-only.** It reads the journal and manifest and
provisions and destroys nothing; it checks readiness, Terraform state
ownership and the owner-labelled resources, writes only `verify.json`, and
fails naming the first control that fails. On a cluster deployment it
adds the cluster check: containers running, labelled and publishing their
ports, the kubeconfig reaching `/readyz` with one Ready node, and the
namespace carrying the owner annotation. The two-owner controls, which
provision and destroy, are a command of their own, `controls kubernetes`,
never `verify`; it writes `controls.json` and cleans up both owners on
every exit path.

**Preflight pins Terraform exactly.** Preflight requires the exact
Terraform release `test/deps` pins and, on a mismatch, fails naming both
versions. It returns the version it found, which `result.json`'s
`terraformVersion` records. The cluster platform's preflight is the same
as the Docker services', with no further k3s check.

**The services root is a setting.** `run.root` names the Terraform root
the `local-docker-services` infrastructure applies, by default
`test/terraform/local-docker-services`, and `run.terraform` and `run.docker` the
executables, beside it.

**The manifest names the platform that deployed it.** The optional
envelope key `deployedOn` names it; `platform` is already the cloud
section. When it is present, `test/lab/deployment`'s decoder and writer
require that platform's sections; when it is absent, the suite's platform
decides. `local-k3s-cluster`'s Attach sets it, and `down` and `verify` act
through the platform it names.

**Recorded feature maps go beside `result.json`.** `run --record-features`
writes `features.json` beside `result.json` in the run directory, keyed by
the checked-out commit, and refuses a dirty tree; `maps features` joins
the partitions' and lab suites' fragments into one map, with `main`'s
entries for the features and suites the run skipped. Each entry records the commit whose run
recorded it, so a confirmed miss knows the feature's last pass.

**The tenants.** The deployed platform's tenants are `accountAdmin`,
`noRole`, `otherAccount` and `otherOrg`, the keys of the manifest's
`platform.keyFiles`. The manifest's `platform.runSpace` and
`platform.caFile` are required whenever the `platform` section is
present. Scenarios create everything in the run space, `{space}`, and
authenticate with the key files alone; Dex serves onboarding only. There
is no `onboard` or `offboard` command.

**The deployed server is the release image, covered, behind a front.**
`run` of `deployed-server-journeys` builds the server image from the release Dockerfile around
a `-cover` binary built as a release is, rather than pulling one, so the
pull request's own server runs. The server listens on plain HTTP, as
behind an ingress, and its public URL is an HTTPS front on loopback,
signed by the run's CA, that lives as long as the run; `up` refuses the
suite. Dex's issuer, `https://dex:5556`, is the name the services'
network resolves; onboarding dials Dex's loopback port for it and TLS
verifies the name, so the server and onboarding see one issuer.

**Imports point one way.** `internal/devtools/lab` may import packages
under `test/`, and nothing under `test/` imports `internal/devtools`:
the manifest is `test/lab/deployment`, the GitHub App client
`test/lab/githubapp`, and `test/deps` only starts dependencies.

**A miss widens the maps, never the schedule.** A confirmed miss adds the
paths changed since a feature's last pass, among them those of the change
that broke it, to its entry in the maps; no scheduled run reruns
unchanged code to look for misses, and no bisection narrows the paths, so
a miss may select the feature for more changes than the one that broke
it.

**`TestE2E` fails, never skips.** A missing prerequisite fails an
end-to-end run; only a provider the capability profile lists under `optionalVersionControlProviders`
reports as skipped, and a skip is never a pass.

**A VCS provider is a package.** `--version-control-provider` and a
capability profile's `optionalVersionControlProviders` name a provider as its `@version-control-provider:` tag's suffix (`bitbucket-data-center`),
and the platform maps it to its root's directory
(`test/terraform/hosted-vcs-providers/bitbucket-data-center`). Each provider runs its three feature
files on three deployments, in the order sources, webhooks, feedback.
Bitbucket Data Center is the only optional provider.

**A watch ends cleanly.** An interrupt ends `progress` with exit 0, and
nothing prints after it.

**Repository reads are recorded.** Tests read repository files only
through `test/repofiles`, which records each read for the selection maps;
this file's completeness test reads it that way.

**`bootstrap` applies only what the maintainer confirms.** It takes one
`<root>/<cloud>` and no `--cloud` flag; `state/aws` is no target, and its
first apply and migration stay in the runbook. It refuses under `CI` or
`GITHUB_ACTIONS`, has no `--yes`, applies only after the root's name is
typed, and skips the prompt for an empty plan. There is no destroy
command: the runbook destroys a root by hand.

**Preflight checks the operator through the backend's profile.** STS
`GetCallerIdentity` as the `infraweave-lab` profile must end in
`:user/infraweave-lab-operator`; then `HeadBucket` on the state bucket and
`HeadObject` on each prerequisite's state key. The provider's account
stays Terraform's own check.

**Every mapped value is an environment secret.** The public repository's
logs print variables, and the values name the labs' accounts. `landing-zone`
and `dns` write none; `WORKERS_<CLOUD>_INPUTS` is manual, which `--check`
checks and `bootstrap` never writes; a missing environment is refused,
named. The token is `gh auth token`'s, captured in memory, and the values
are `terraform output -json`'s, sealed to the environment's public key.

## Keeping this file current

A pull request that adds or changes a command, a flag or a setting
updates this file and the command's help in the same change.
`TestUnitHelpDescribesEveryCommandAndFlag` fails on a command without a
description or an example and on a flag whose help does not say what it
does, its values, its default and when to use it;
`TestUnitDesignDocumentDescribesEveryCommand` fails when a command has no
heading here, a heading names no command, or a command's section does not
name one of its flags.
